package scaler

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"testing"
	"time"

	"kumox/internal/bootstrap"
	"kumox/internal/config"
	"kumox/internal/k8s"
	"kumox/internal/metrics"
	"kumox/internal/model"
	"kumox/internal/proxmox"
)

type failingDrainK8sClient struct {
	*k8s.MockClient
	drainErr       error
	uncordonCalled bool
}

func (f *failingDrainK8sClient) DrainNode(_ context.Context, _ string) error {
	return f.drainErr
}

func (f *failingDrainK8sClient) UncordonNode(ctx context.Context, nodeName string) error {
	f.uncordonCalled = true
	return f.MockClient.UncordonNode(ctx, nodeName)
}

func TestScaleInAutoUncordonsOnDrainFailure(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Scaler.MinNodes = 1

	baseK8s := k8s.NewMockClient()
	k8sClient := &failingDrainK8sClient{
		MockClient: baseK8s,
		drainErr:   errors.New("timed out draining node"),
	}
	pveClient := proxmox.NewMockClient()
	metricsClient := metrics.NewMockClient()
	reg := bootstrap.NewRegistry(cfg.Bootstrap.SharedSecret, cfg.Bootstrap.PendingTTL)
	hub := NewEventHub()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctrl := NewController(logger, cfg, k8sClient, pveClient, metricsClient, reg, hub)

	err := ctrl.ManualScaleIn(context.Background())
	if err == nil {
		t.Fatal("expected ManualScaleIn to return drain error")
	}
	if !k8sClient.uncordonCalled {
		t.Fatal("expected UncordonNode to be called after DrainNode failure")
	}

	workers, err := baseK8s.ListWorkers(context.Background())
	if err != nil {
		t.Fatalf("ListWorkers failed: %v", err)
	}
	if len(workers) != 2 {
		t.Fatalf("expected all 2 workers to remain intact after failed drain, got %d", len(workers))
	}
	for _, w := range workers {
		if w.Unschedulable {
			t.Fatalf("expected worker %s to be uncordoned after drain rollback", w.Name)
		}
	}

	hosts, err := pveClient.ListHosts(context.Background())
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}
	totalLXC := 0
	for _, h := range hosts {
		totalLXC += h.ActiveLXCCount
	}
	if totalLXC != 2 {
		t.Fatalf("expected both Proxmox LXCs to remain intact, got %d", totalLXC)
	}
}

type orderRecordingK8s struct {
	*k8s.MockClient
	events *[]string
}

func (o *orderRecordingK8s) CordonNode(ctx context.Context, nodeName string) error {
	*o.events = append(*o.events, "cordon")
	return o.MockClient.CordonNode(ctx, nodeName)
}

func (o *orderRecordingK8s) DrainNode(ctx context.Context, nodeName string) error {
	*o.events = append(*o.events, "drain")
	return o.MockClient.DrainNode(ctx, nodeName)
}

func (o *orderRecordingK8s) DeleteNode(ctx context.Context, nodeName string) error {
	*o.events = append(*o.events, "delete_node")
	return o.MockClient.DeleteNode(ctx, nodeName)
}

type orderRecordingProxmox struct {
	*proxmox.MockClient
	events *[]string
}

func (o *orderRecordingProxmox) DestroyLXC(ctx context.Context, host string, vmid int) error {
	*o.events = append(*o.events, "destroy_lxc")
	return o.MockClient.DestroyLXC(ctx, host, vmid)
}

func TestScaleInDestroysLXCBeforeDeletingNode(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Scaler.MinNodes = 1

	var order []string
	k8sClient := &orderRecordingK8s{MockClient: k8s.NewMockClient(), events: &order}
	pveClient := &orderRecordingProxmox{MockClient: proxmox.NewMockClient(), events: &order}
	metricsClient := metrics.NewMockClient()
	reg := bootstrap.NewRegistry(cfg.Bootstrap.SharedSecret, cfg.Bootstrap.PendingTTL)
	hub := NewEventHub()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctrl := NewController(logger, cfg, k8sClient, pveClient, metricsClient, reg, hub)

	if err := ctrl.ManualScaleIn(context.Background()); err != nil {
		t.Fatalf("ManualScaleIn failed: %v", err)
	}

	want := []string{"cordon", "drain", "destroy_lxc", "delete_node"}
	if len(order) != len(want) {
		t.Fatalf("unexpected step count: got %v, want %v", order, want)
	}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("unexpected teardown order: got %v, want %v", order, want)
		}
	}
}

func TestUpdateRuntimeConfigPersistsAndApplies(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "kumox.yaml")
	cfg := config.DefaultConfig()
	cfg.Proxmox.TokenSecret = "kept-token-secret"
	cfg.Bootstrap.SharedSecret = "kept-bootstrap-secret"
	if err := config.Save(cfgPath, cfg); err != nil {
		t.Fatalf("initial Save failed: %v", err)
	}

	ctrl := NewController(
		slog.New(slog.NewTextHandler(io.Discard, nil)),
		cfg,
		k8s.NewMockClient(),
		proxmox.NewMockClient(),
		metrics.NewMockClient(),
		bootstrap.NewRegistry(cfg.Bootstrap.SharedSecret, cfg.Bootstrap.PendingTTL),
		NewEventHub(),
	)
	ctrl.SetConfigPath(cfgPath)

	maxNodes := 7
	pollSec := 15
	cores := 4
	tplVMID := 10001
	if err := ctrl.UpdateRuntimeConfig(model.RuntimeConfigUpdate{
		MaxNodes:           &maxNodes,
		PollingIntervalSec: &pollSec,
		Cores:              &cores,
		TemplateVMID:       &tplVMID,
	}); err != nil {
		t.Fatalf("UpdateRuntimeConfig failed: %v", err)
	}

	// Verify immediate in-memory apply
	if got := ctrl.GetScalerConfig(); got.MaxNodes != 7 || got.PollingInterval != 15*time.Second {
		t.Fatalf("unexpected in-memory scaler config: %+v", got)
	}
	editable := ctrl.GetEditableConfig()
	if !editable.Persisted || editable.Proxmox.Cores != 4 || editable.Proxmox.TemplateVMID != 10001 {
		t.Fatalf("unexpected editable config: %+v", editable)
	}

	// Verify persisted to YAML with secrets intact
	reloaded, err := config.Load(cfgPath)
	if err != nil {
		t.Fatalf("reload saved config failed: %v", err)
	}
	if reloaded.Scaler.MaxNodes != 7 || reloaded.Proxmox.Cores != 4 || reloaded.Proxmox.TemplateVMID != 10001 {
		t.Fatalf("persisted config mismatch: %+v", reloaded)
	}
	if reloaded.Proxmox.TokenSecret != "kept-token-secret" || reloaded.Bootstrap.SharedSecret != "kept-bootstrap-secret" {
		t.Fatalf("expected secrets preserved in YAML")
	}

	// Invalid update must fail and leave existing state untouched
	badDown := 90.0
	if err := ctrl.UpdateRuntimeConfig(model.RuntimeConfigUpdate{ScaleDownCPUThreshold: &badDown}); err == nil {
		t.Fatal("expected invalid threshold update to fail")
	}
	if got := ctrl.GetScalerConfig(); got.ScaleDownCPUThreshold != 30 {
		t.Fatalf("expected invalid update not to mutate memory, got %v", got.ScaleDownCPUThreshold)
	}
}
