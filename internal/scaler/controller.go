package scaler

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"sync"
	"time"

	"kumox/internal/bootstrap"
	"kumox/internal/config"
	"kumox/internal/k8s"
	"kumox/internal/metrics"
	"kumox/internal/model"
	"kumox/internal/proxmox"
)

type mockNodeRegistrar interface {
	RegisterMockNode(hostname string, vmid int, host string)
}

// Controller implements the Core Autoscaler Control Loop (Flowchart 3.2).
type Controller struct {
	logger    *slog.Logger
	k8s       k8s.Client
	proxmox   proxmox.Client
	metrics   metrics.Client
	bootstrap *bootstrap.Registry
	events    *EventHub
	stability *StabilityTracker

	cfgMu          sync.RWMutex
	mode           string
	fullCfg        *config.Config
	configPath     string
	scaler         config.ScalerConfig
	pveCfg         config.ProxmoxConfig
	pollIntervalCh chan time.Duration

	scaleMu         sync.Mutex
	scalingInFlight bool

	stateMu sync.RWMutex
	state   model.ControllerStatus
}

// NewController constructs a new autoscaler Controller.
func NewController(
	logger *slog.Logger,
	cfg *config.Config,
	k8sClient k8s.Client,
	pveClient proxmox.Client,
	metricsClient metrics.Client,
	bootstrapReg *bootstrap.Registry,
	events *EventHub,
) *Controller {
	if logger == nil {
		logger = slog.Default()
	}
	if events == nil {
		events = NewEventHub()
	}

	c := &Controller{
		logger:         logger,
		k8s:            k8sClient,
		proxmox:        pveClient,
		metrics:        metricsClient,
		bootstrap:      bootstrapReg,
		events:         events,
		stability:      NewStabilityTracker(),
		mode:           cfg.Mode,
		fullCfg:        cfg.Clone(),
		scaler:         cfg.Scaler,
		pveCfg:         cfg.Proxmox,
		pollIntervalCh: make(chan time.Duration, 1),
	}
	c.events.Publish(model.ScalingEvent{
		Type:    model.EventInfo,
		Message: fmt.Sprintf("Kumox controller initialized (mode=%s, strategy=%s)", cfg.Mode, cfg.Scaler.Strategy),
	})
	return c
}

// Run executes the control loop on the configured polling interval until ctx is canceled.
func (c *Controller) Run(ctx context.Context) {
	if err := c.Step(ctx); err != nil {
		c.logger.Warn("initial controller step failed", "err", err)
	}

	interval := c.GetScalerConfig().PollingInterval
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			c.logger.Info("autoscaler control loop stopped")
			return
		case newInterval := <-c.pollIntervalCh:
			if newInterval > 0 {
				ticker.Reset(newInterval)
				c.logger.Info("updated controller polling interval", "interval", newInterval)
			}
		case <-ticker.C:
			if err := c.Step(ctx); err != nil {
				c.logger.Warn("controller step failed", "err", err)
			}
		}
	}
}

// Step performs one full cycle of telemetry collection, auto-healing, cooldown check,
// and scale-out/scale-in evaluation.
func (c *Controller) Step(ctx context.Context) error {
	m, err := c.metrics.FetchClusterMetrics(ctx)
	if err != nil {
		c.emitError("Failed to fetch Prometheus metrics", err)
		return err
	}

	workers, err := c.k8s.ListWorkers(ctx)
	if err != nil {
		c.emitError("Failed to list Kubernetes workers", err)
		return err
	}
	sort.Slice(workers, func(i, j int) bool {
		return workers[i].Name < workers[j].Name
	})

	pendingPods, err := c.k8s.CountPendingPods(ctx)
	if err != nil {
		c.emitError("Failed to count pending pods", err)
		return err
	}
	if pendingPods > m.PendingPods {
		m.PendingPods = pendingPods
	}

	hosts, err := c.proxmox.ListHosts(ctx)
	if err != nil {
		c.emitError("Failed to list Proxmox hosts", err)
		return err
	}
	sort.Slice(hosts, func(i, j int) bool {
		return hosts[i].Name < hosts[j].Name
	})

	c.enrichWorkerMetrics(ctx, workers)

	sc := c.GetScalerConfig()
	c.updateSnapshot(sc, m, hosts, workers)

	if !sc.Enabled {
		c.stability.ResetLowLoad()
		return nil
	}

	// 1. Auto-Healing: detect NotReady managed worker exceeding NotReadyTimeout
	if healed, healErr := c.checkAndHealUnhealthy(ctx, sc, workers, hosts); healErr != nil {
		return healErr
	} else if healed {
		c.refreshSnapshot(ctx)
		return nil
	}

	// 2. Cooldown guard
	if c.stability.IsInCooldown(sc.CooldownPeriod) {
		c.refreshSnapshot(ctx)
		return nil
	}

	// 3. Scale-Out decision
	highLoad := m.AvgCPUPercent > sc.ScaleUpCPUThreshold ||
		m.AvgMemPercent > sc.ScaleUpMemoryThreshold ||
		m.PendingPods > 0
	if highLoad && len(workers) < sc.MaxNodes {
		c.stability.ResetLowLoad()
		reason := fmt.Sprintf("CPU=%.1f%% Mem=%.1f%% PendingPods=%d", m.AvgCPUPercent, m.AvgMemPercent, m.PendingPods)
		if err := c.scaleOut(ctx, sc, hosts, reason); err != nil {
			return err
		}
		c.refreshSnapshot(ctx)
		return nil
	}

	// 4. Scale-In decision with Stabilization Window
	lowLoad := m.AvgCPUPercent < sc.ScaleDownCPUThreshold &&
		m.AvgMemPercent < sc.ScaleDownMemoryThreshold &&
		m.PendingPods == 0
	if lowLoad && len(workers) > sc.MinNodes {
		c.stability.RecordLowLoad()
		if c.stability.IsScaleDownStable(sc.ScaleDownStabilizationWindow) {
			if err := c.scaleIn(ctx, workers, "sustained low utilization"); err != nil {
				return err
			}
			c.refreshSnapshot(ctx)
			return nil
		}
	} else {
		c.stability.ResetLowLoad()
	}

	c.refreshSnapshot(ctx)
	return nil
}

// ManualScaleOut triggers a synchronous scale-out respecting MaxNodes.
func (c *Controller) ManualScaleOut(ctx context.Context) error {
	if !c.tryBeginScale() {
		return errors.New("another scaling operation is already in progress")
	}
	defer c.endScale()

	sc := c.GetScalerConfig()
	workers, err := c.k8s.ListWorkers(ctx)
	if err != nil {
		return err
	}
	if len(workers) >= sc.MaxNodes {
		return fmt.Errorf("cannot scale out: worker count (%d) already at max_nodes (%d)", len(workers), sc.MaxNodes)
	}
	hosts, err := c.proxmox.ListHosts(ctx)
	if err != nil {
		return err
	}
	if err := c.scaleOutLocked(ctx, sc, hosts, "manual trigger"); err != nil {
		return err
	}
	c.refreshSnapshot(ctx)
	return nil
}

// StartManualScaleOut validates preconditions synchronously and executes scale-out asynchronously on bgCtx.
func (c *Controller) StartManualScaleOut(bgCtx context.Context) error {
	if bgCtx == nil {
		bgCtx = context.Background()
	}
	if !c.tryBeginScale() {
		return errors.New("another scaling operation is already in progress")
	}

	checkCtx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
	defer cancel()

	sc := c.GetScalerConfig()
	workers, err := c.k8s.ListWorkers(checkCtx)
	if err != nil {
		c.endScale()
		return err
	}
	if len(workers) >= sc.MaxNodes {
		c.endScale()
		return fmt.Errorf("cannot scale out: worker count (%d) already at max_nodes (%d)", len(workers), sc.MaxNodes)
	}
	hosts, err := c.proxmox.ListHosts(checkCtx)
	if err != nil {
		c.endScale()
		return err
	}

	go func() {
		defer c.endScale()
		if err := c.scaleOutLocked(bgCtx, sc, hosts, "manual trigger"); err != nil {
			c.logger.Error("async manual scale-out failed", "err", err)
		}
		c.refreshSnapshot(bgCtx)
	}()
	return nil
}

// ManualScaleIn triggers a synchronous safe scale-in respecting MinNodes.
func (c *Controller) ManualScaleIn(ctx context.Context) error {
	if !c.tryBeginScale() {
		return errors.New("another scaling operation is already in progress")
	}
	defer c.endScale()

	sc := c.GetScalerConfig()
	workers, err := c.k8s.ListWorkers(ctx)
	if err != nil {
		return err
	}
	if len(workers) <= sc.MinNodes {
		return fmt.Errorf("cannot scale in: worker count (%d) already at min_nodes (%d)", len(workers), sc.MinNodes)
	}
	if err := c.scaleInLocked(ctx, workers, "manual trigger"); err != nil {
		return err
	}
	c.refreshSnapshot(ctx)
	return nil
}

// StartManualScaleIn validates preconditions synchronously and executes safe scale-in asynchronously on bgCtx.
func (c *Controller) StartManualScaleIn(bgCtx context.Context) error {
	if bgCtx == nil {
		bgCtx = context.Background()
	}
	if !c.tryBeginScale() {
		return errors.New("another scaling operation is already in progress")
	}

	checkCtx, cancel := context.WithTimeout(bgCtx, 10*time.Second)
	defer cancel()

	sc := c.GetScalerConfig()
	workers, err := c.k8s.ListWorkers(checkCtx)
	if err != nil {
		c.endScale()
		return err
	}
	if len(workers) <= sc.MinNodes {
		c.endScale()
		return fmt.Errorf("cannot scale in: worker count (%d) already at min_nodes (%d)", len(workers), sc.MinNodes)
	}
	if pickLowestLoadManagedWorker(workers) == nil {
		c.endScale()
		return errors.New("no managed worker eligible for scale-in")
	}

	go func() {
		defer c.endScale()
		if err := c.scaleInLocked(bgCtx, workers, "manual trigger"); err != nil {
			c.logger.Error("async manual scale-in failed", "err", err)
		}
		c.refreshSnapshot(bgCtx)
	}()
	return nil
}

// Snapshot returns the latest controller state snapshot for HTTP/SSE consumers.
func (c *Controller) Snapshot() model.ControllerStatus {
	c.stateMu.RLock()
	st := c.state
	c.stateMu.RUnlock()

	sc := c.GetScalerConfig()
	rem := c.stability.CooldownRemaining(sc.CooldownPeriod)
	st.Mode = c.mode
	st.Enabled = sc.Enabled
	st.Strategy = sc.Strategy
	st.MinNodes = sc.MinNodes
	st.MaxNodes = sc.MaxNodes
	st.ScaleUpCPUThreshold = sc.ScaleUpCPUThreshold
	st.ScaleUpMemoryThreshold = sc.ScaleUpMemoryThreshold
	st.ScaleDownCPUThreshold = sc.ScaleDownCPUThreshold
	st.ScaleDownMemoryThreshold = sc.ScaleDownMemoryThreshold
	st.InCooldown = rem > 0
	st.CooldownRemainingSec = int(rem.Seconds())
	st.LowLoadDurationSec = int(c.stability.LowLoadDuration().Seconds())
	st.StabilizationWindowSec = int(sc.ScaleDownStabilizationWindow.Seconds())
	st.PendingBootstraps = c.bootstrap.ListPending()
	st.RecentEvents = c.events.Recent(50)

	c.scaleMu.Lock()
	st.ScalingInProgress = c.scalingInFlight
	c.scaleMu.Unlock()

	return st
}

// SetConfigPath sets the YAML file path used to persist runtime configuration updates.
func (c *Controller) SetConfigPath(path string) {
	c.cfgMu.Lock()
	defer c.cfgMu.Unlock()
	c.configPath = path
}

// GetScalerConfig returns a thread-safe copy of the active ScalerConfig.
func (c *Controller) GetScalerConfig() config.ScalerConfig {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	return c.scaler
}

// GetProxmoxConfig returns a thread-safe copy of the active ProxmoxConfig.
func (c *Controller) GetProxmoxConfig() config.ProxmoxConfig {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()
	return c.pveCfg
}

// GetEditableConfig returns the editable subset of configuration without exposing secrets.
func (c *Controller) GetEditableConfig() model.EditableConfigResponse {
	c.cfgMu.RLock()
	defer c.cfgMu.RUnlock()

	return model.EditableConfigResponse{
		ConfigPath: c.configPath,
		Persisted:  c.configPath != "",
		Scaler: model.EditableScalerConfig{
			Enabled:                         c.scaler.Enabled,
			Strategy:                        c.scaler.Strategy,
			MinNodes:                        c.scaler.MinNodes,
			MaxNodes:                        c.scaler.MaxNodes,
			ScaleUpCPUThreshold:             c.scaler.ScaleUpCPUThreshold,
			ScaleUpMemoryThreshold:          c.scaler.ScaleUpMemoryThreshold,
			ScaleDownCPUThreshold:           c.scaler.ScaleDownCPUThreshold,
			ScaleDownMemoryThreshold:        c.scaler.ScaleDownMemoryThreshold,
			PollingIntervalSec:              int(c.scaler.PollingInterval.Seconds()),
			CooldownPeriodSec:               int(c.scaler.CooldownPeriod.Seconds()),
			ScaleDownStabilizationWindowSec: int(c.scaler.ScaleDownStabilizationWindow.Seconds()),
			NotReadyTimeoutSec:              int(c.scaler.NotReadyTimeout.Seconds()),
			JoinReadyTimeoutSec:             int(c.scaler.JoinReadyTimeout.Seconds()),
			ConsolidationHostMaxUtilization: c.scaler.ConsolidationHostMaxUtilization,
			MaxJoinRetries:                  c.scaler.MaxJoinRetries,
		},
		Proxmox: model.EditableProxmoxConfig{
			TemplateVMID:     c.pveCfg.TemplateVMID,
			VMIDRangeStart:   c.pveCfg.VMIDRangeStart,
			VMIDRangeEnd:     c.pveCfg.VMIDRangeEnd,
			WorkerNamePrefix: c.pveCfg.WorkerNamePrefix,
			NetworkBridge:    c.pveCfg.NetworkBridge,
			Storage:          c.pveCfg.Storage,
			Cores:            c.pveCfg.Cores,
			MemoryMB:         c.pveCfg.MemoryMB,
			DiskGB:           c.pveCfg.DiskGB,
		},
	}
}

// UpdateRuntimeConfig validates, persists (if configPath is set), and applies runtime updates.
func (c *Controller) UpdateRuntimeConfig(update model.RuntimeConfigUpdate) error {
	c.cfgMu.Lock()
	nextFull := c.fullCfg.Clone()
	prevInterval := c.scaler.PollingInterval

	if update.Enabled != nil {
		nextFull.Scaler.Enabled = *update.Enabled
	}
	if update.Strategy != nil {
		nextFull.Scaler.Strategy = *update.Strategy
	}
	if update.MinNodes != nil {
		nextFull.Scaler.MinNodes = *update.MinNodes
	}
	if update.MaxNodes != nil {
		nextFull.Scaler.MaxNodes = *update.MaxNodes
	}
	if update.ScaleUpCPUThreshold != nil {
		nextFull.Scaler.ScaleUpCPUThreshold = *update.ScaleUpCPUThreshold
	}
	if update.ScaleUpMemoryThreshold != nil {
		nextFull.Scaler.ScaleUpMemoryThreshold = *update.ScaleUpMemoryThreshold
	}
	if update.ScaleDownCPUThreshold != nil {
		nextFull.Scaler.ScaleDownCPUThreshold = *update.ScaleDownCPUThreshold
	}
	if update.ScaleDownMemoryThreshold != nil {
		nextFull.Scaler.ScaleDownMemoryThreshold = *update.ScaleDownMemoryThreshold
	}
	if update.PollingIntervalSec != nil {
		nextFull.Scaler.PollingInterval = time.Duration(*update.PollingIntervalSec) * time.Second
	}
	if update.CooldownPeriodSec != nil {
		nextFull.Scaler.CooldownPeriod = time.Duration(*update.CooldownPeriodSec) * time.Second
	}
	if update.ScaleDownStabilizationWindowSec != nil {
		nextFull.Scaler.ScaleDownStabilizationWindow = time.Duration(*update.ScaleDownStabilizationWindowSec) * time.Second
	}
	if update.NotReadyTimeoutSec != nil {
		nextFull.Scaler.NotReadyTimeout = time.Duration(*update.NotReadyTimeoutSec) * time.Second
	}
	if update.JoinReadyTimeoutSec != nil {
		nextFull.Scaler.JoinReadyTimeout = time.Duration(*update.JoinReadyTimeoutSec) * time.Second
	}
	if update.ConsolidationHostMaxUtilization != nil {
		nextFull.Scaler.ConsolidationHostMaxUtilization = *update.ConsolidationHostMaxUtilization
	}
	if update.MaxJoinRetries != nil {
		nextFull.Scaler.MaxJoinRetries = *update.MaxJoinRetries
	}

	if update.TemplateVMID != nil {
		nextFull.Proxmox.TemplateVMID = *update.TemplateVMID
	}
	if update.VMIDRangeStart != nil {
		nextFull.Proxmox.VMIDRangeStart = *update.VMIDRangeStart
	}
	if update.VMIDRangeEnd != nil {
		nextFull.Proxmox.VMIDRangeEnd = *update.VMIDRangeEnd
	}
	if update.WorkerNamePrefix != nil {
		nextFull.Proxmox.WorkerNamePrefix = *update.WorkerNamePrefix
	}
	if update.NetworkBridge != nil {
		nextFull.Proxmox.NetworkBridge = *update.NetworkBridge
	}
	if update.Storage != nil {
		nextFull.Proxmox.Storage = *update.Storage
	}
	if update.Cores != nil {
		nextFull.Proxmox.Cores = *update.Cores
	}
	if update.MemoryMB != nil {
		nextFull.Proxmox.MemoryMB = *update.MemoryMB
	}
	if update.DiskGB != nil {
		nextFull.Proxmox.DiskGB = *update.DiskGB
	}

	if err := nextFull.Validate(); err != nil {
		c.cfgMu.Unlock()
		return err
	}
	if c.configPath != "" {
		if err := config.Save(c.configPath, nextFull); err != nil {
			c.cfgMu.Unlock()
			return fmt.Errorf("save config %q: %w", c.configPath, err)
		}
	}

	c.fullCfg = nextFull
	c.scaler = nextFull.Scaler
	c.pveCfg = nextFull.Proxmox
	savedPath := c.configPath
	newInterval := nextFull.Scaler.PollingInterval
	c.cfgMu.Unlock()

	if newInterval != prevInterval && c.pollIntervalCh != nil {
		select {
		case <-c.pollIntervalCh:
		default:
		}
		select {
		case c.pollIntervalCh <- newInterval:
		default:
		}
	}

	scope := "in-memory"
	if savedPath != "" {
		scope = fmt.Sprintf("saved to %s", savedPath)
	}
	c.events.Publish(model.ScalingEvent{
		Type:    model.EventConfigPatch,
		Message: fmt.Sprintf("Updated runtime config (%s): enabled=%v strategy=%s min=%d max=%d", scope, nextFull.Scaler.Enabled, nextFull.Scaler.Strategy, nextFull.Scaler.MinNodes, nextFull.Scaler.MaxNodes),
	})
	return nil
}

func (c *Controller) checkAndHealUnhealthy(
	ctx context.Context,
	sc config.ScalerConfig,
	workers []model.WorkerNode,
	hosts []model.ProxmoxHost,
) (bool, error) {
	now := time.Now()
	for _, w := range workers {
		if !w.Managed || w.Ready || w.NotReadySince.IsZero() {
			continue
		}
		if now.Sub(w.NotReadySince) < sc.NotReadyTimeout {
			continue
		}

		c.events.Publish(model.ScalingEvent{
			Type:     model.EventAutoHeal,
			NodeName: w.Name,
			HostName: w.ProxmoxHost,
			VMID:     w.VMID,
			Message:  fmt.Sprintf("Auto-healing NotReady node %s (VMID %d on %s)", w.Name, w.VMID, w.ProxmoxHost),
		})

		if w.VMID > 0 {
			if err := c.proxmox.DestroyLXC(ctx, w.ProxmoxHost, w.VMID); err != nil {
				c.emitError("Auto-heal failed to destroy LXC", err)
				return true, err
			}
		}
		_ = c.k8s.DeleteNode(ctx, w.Name)
		// Trigger replacement node if below MaxNodes
		if len(workers)-1 < sc.MaxNodes {
			if err := c.scaleOut(ctx, sc, hosts, fmt.Sprintf("auto-heal replacement for %s", w.Name)); err != nil {
				return true, err
			}
		}
		return true, nil
	}
	return false, nil
}

func (c *Controller) scaleOut(ctx context.Context, sc config.ScalerConfig, hosts []model.ProxmoxHost, reason string) error {
	if !c.tryBeginScale() {
		return errors.New("another scaling operation is already in progress")
	}
	defer c.endScale()
	return c.scaleOutLocked(ctx, sc, hosts, reason)
}

func (c *Controller) scaleOutLocked(ctx context.Context, sc config.ScalerConfig, hosts []model.ProxmoxHost, reason string) error {
	selector := NewHostSelector(sc.Strategy, sc.ConsolidationHostMaxUtilization)
	maxAttempts := sc.MaxJoinRetries + 1
	var lastErr error

	for attempt := 1; attempt <= maxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}

		targetHost, err := selector.SelectHost(hosts)
		if err != nil {
			c.emitError("Host selection failed", err)
			return err
		}

		pve := c.GetProxmoxConfig()
		vmid, err := c.proxmox.NextAvailableVMID(ctx, pve.VMIDRangeStart, pve.VMIDRangeEnd)
		if err != nil {
			c.emitError("Failed to allocate VMID", err)
			return err
		}

		hostname := fmt.Sprintf("%s-%d", pve.WorkerNamePrefix, vmid)
		c.bootstrap.RegisterPending(hostname, vmid, targetHost.Name)

		c.logger.Info("starting scale-out LXC provisioning",
			"attempt", attempt,
			"max_attempts", maxAttempts,
			"hostname", hostname,
			"vmid", vmid,
			"target_host", targetHost.Name,
			"reason", reason,
		)
		c.events.Publish(model.ScalingEvent{
			Type:     model.EventScaleOut,
			NodeName: hostname,
			HostName: targetHost.Name,
			VMID:     vmid,
			Message:  fmt.Sprintf("Scale-out attempt %d/%d: cloning %s (VMID %d) on %s (%s)", attempt, maxAttempts, hostname, vmid, targetHost.Name, reason),
		})

		err = c.proxmox.CloneAndStartLXC(ctx, proxmox.CloneOptions{
			Host:         targetHost.Name,
			TemplateVMID: pve.TemplateVMID,
			NewVMID:      vmid,
			Hostname:     hostname,
			Bridge:       pve.NetworkBridge,
			Storage:      pve.Storage,
			Cores:        pve.Cores,
			MemoryMB:     pve.MemoryMB,
			DiskGB:       pve.DiskGB,
		})
		if err != nil {
			c.bootstrap.RemovePending(hostname)
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_ = c.proxmox.DestroyLXC(cleanupCtx, "", vmid)
			cancel()
			lastErr = err
			c.emitError(fmt.Sprintf("CloneAndStartLXC failed for %s", hostname), err)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}

		c.logger.Info("LXC provisioned and started; waiting for Kubernetes node Ready",
			"hostname", hostname,
			"vmid", vmid,
			"target_host", targetHost.Name,
		)

		// In mock mode, simulate the LXC pulling bootstrap config and joining K8s.
		if c.mode == "mock" {
			if _, ok := c.bootstrap.ConsumePending(hostname); ok {
				if reg, isMock := c.k8s.(mockNodeRegistrar); isMock {
					reg.RegisterMockNode(hostname, vmid, targetHost.Name)
				}
			}
		}

		if err := c.k8s.WaitNodeReady(ctx, hostname, sc.JoinReadyTimeout); err != nil {
			c.bootstrap.RemovePending(hostname)
			cleanupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			_ = c.proxmox.DestroyLXC(cleanupCtx, "", vmid)
			cancel()
			lastErr = err
			c.emitError(fmt.Sprintf("Node %s failed to become Ready; rolled back LXC %d", hostname, vmid), err)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			continue
		}

		if err := c.k8s.LabelManagedNode(ctx, hostname, vmid, targetHost.Name); err != nil {
			c.logger.Warn("failed to label managed worker node", "node", hostname, "err", err)
		}

		c.stability.RecordScaleAction()
		c.logger.Info("worker node joined Kubernetes cluster and is Ready",
			"hostname", hostname,
			"vmid", vmid,
			"host", targetHost.Name,
		)
		c.events.Publish(model.ScalingEvent{
			Type:     model.EventBootstrap,
			NodeName: hostname,
			HostName: targetHost.Name,
			VMID:     vmid,
			Message:  fmt.Sprintf("Node %s (VMID %d) joined cluster and is Ready", hostname, vmid),
		})
		return nil
	}

	return lastErr
}

func (c *Controller) scaleIn(ctx context.Context, workers []model.WorkerNode, reason string) error {
	if !c.tryBeginScale() {
		return errors.New("another scaling operation is already in progress")
	}
	defer c.endScale()
	return c.scaleInLocked(ctx, workers, reason)
}

func (c *Controller) scaleInLocked(ctx context.Context, workers []model.WorkerNode, reason string) error {
	target := pickLowestLoadManagedWorker(workers)
	if target == nil {
		return errors.New("no managed worker eligible for scale-in")
	}

	safe, err := c.k8s.CanSafelyDrainPDB(ctx, target.Name)
	if err != nil {
		c.emitError(fmt.Sprintf("PDB check failed for %s", target.Name), err)
		return err
	}
	if !safe {
		c.events.Publish(model.ScalingEvent{
			Type:     model.EventInfo,
			NodeName: target.Name,
			Message:  fmt.Sprintf("Scale-in skipped: PodDisruptionBudget blocks draining %s", target.Name),
		})
		return nil
	}

	c.logger.Info("starting safe scale-in",
		"node", target.Name,
		"vmid", target.VMID,
		"host", target.ProxmoxHost,
		"reason", reason,
	)
	c.events.Publish(model.ScalingEvent{
		Type:     model.EventScaleIn,
		NodeName: target.Name,
		HostName: target.ProxmoxHost,
		VMID:     target.VMID,
		Message:  fmt.Sprintf("Scale-in: draining and removing %s (VMID %d on %s, %s)", target.Name, target.VMID, target.ProxmoxHost, reason),
	})

	if err := c.k8s.CordonNode(ctx, target.Name); err != nil {
		c.emitError(fmt.Sprintf("Failed to cordon %s", target.Name), err)
		return err
	}
	if err := c.k8s.DrainNode(ctx, target.Name); err != nil {
		c.emitError(fmt.Sprintf("Failed to drain %s", target.Name), err)
		uncordonCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if uErr := c.k8s.UncordonNode(uncordonCtx, target.Name); uErr != nil {
			c.emitError(fmt.Sprintf("Failed to uncordon %s after drain failure", target.Name), uErr)
		} else {
			c.logger.Info("auto-uncordoned worker node after drain failure", "node", target.Name)
			c.events.Publish(model.ScalingEvent{
				Type:     model.EventInfo,
				NodeName: target.Name,
				HostName: target.ProxmoxHost,
				VMID:     target.VMID,
				Message:  fmt.Sprintf("Rolled back cordon on %s after drain failure", target.Name),
			})
		}
		cancel()
		return err
	}
	if target.VMID > 0 {
		if err := c.proxmox.DestroyLXC(ctx, target.ProxmoxHost, target.VMID); err != nil {
			c.emitError(fmt.Sprintf("Failed to destroy LXC %d on %s", target.VMID, target.ProxmoxHost), err)
			return err
		}
	}
	if err := c.k8s.DeleteNode(ctx, target.Name); err != nil {
		c.emitError(fmt.Sprintf("Failed to delete node %s from Kubernetes", target.Name), err)
		return err
	}

	c.stability.RecordScaleAction()
	c.logger.Info("scale-in completed", "node", target.Name, "vmid", target.VMID)
	return nil
}

func pickLowestLoadManagedWorker(workers []model.WorkerNode) *model.WorkerNode {
	var best *model.WorkerNode
	bestScore := 0.0
	for i := range workers {
		w := &workers[i]
		if !w.Managed {
			continue
		}
		score := (w.CPUUsagePercent + w.MemUsagePercent) / 2.0
		if best == nil || score < bestScore {
			best = w
			bestScore = score
		}
	}
	return best
}

func (c *Controller) tryBeginScale() bool {
	c.scaleMu.Lock()
	defer c.scaleMu.Unlock()
	if c.scalingInFlight {
		return false
	}
	c.scalingInFlight = true
	return true
}

func (c *Controller) endScale() {
	c.scaleMu.Lock()
	c.scalingInFlight = false
	c.scaleMu.Unlock()
}

func (c *Controller) updateSnapshot(
	sc config.ScalerConfig,
	m model.ClusterMetrics,
	hosts []model.ProxmoxHost,
	workers []model.WorkerNode,
) {
	c.stateMu.Lock()
	defer c.stateMu.Unlock()

	c.state.Metrics = m
	c.state.ProxmoxHosts = hosts
	c.state.Workers = workers
	c.state.LastUpdated = time.Now()
	_ = sc
}

func (c *Controller) refreshSnapshot(ctx context.Context) {
	m, errM := c.metrics.FetchClusterMetrics(ctx)
	workers, errW := c.k8s.ListWorkers(ctx)
	hosts, errH := c.proxmox.ListHosts(ctx)
	if errM != nil || errW != nil || errH != nil {
		return
	}
	sort.Slice(workers, func(i, j int) bool { return workers[i].Name < workers[j].Name })
	sort.Slice(hosts, func(i, j int) bool { return hosts[i].Name < hosts[j].Name })
	c.enrichWorkerMetrics(ctx, workers)
	c.updateSnapshot(c.GetScalerConfig(), m, hosts, workers)
}

func (c *Controller) enrichWorkerMetrics(ctx context.Context, workers []model.WorkerNode) {
	if len(workers) == 0 {
		return
	}
	nodeMetrics, err := c.metrics.FetchNodeMetrics(ctx)
	if err != nil {
		c.logger.Warn("failed to fetch per-node metrics", "err", err)
		return
	}
	for i := range workers {
		if nm, ok := nodeMetrics[workers[i].Name]; ok {
			workers[i].CPUUsagePercent = nm.CPUUsagePercent
			workers[i].MemUsagePercent = nm.MemUsagePercent
			continue
		}
		if workers[i].IP != "" {
			if nm, ok := nodeMetrics[workers[i].IP]; ok {
				workers[i].CPUUsagePercent = nm.CPUUsagePercent
				workers[i].MemUsagePercent = nm.MemUsagePercent
			}
		}
	}
}

func (c *Controller) emitError(prefix string, err error) {
	msg := fmt.Sprintf("%s: %v", prefix, err)
	c.logger.Error(prefix, "err", err)
	c.events.Publish(model.ScalingEvent{
		Type:    model.EventError,
		Message: msg,
	})
}
