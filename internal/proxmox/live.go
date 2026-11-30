package proxmox

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"kumox/internal/config"
	"kumox/internal/model"
)

// TemplateLocation describes where an LXC template or source container resides in the cluster.
type TemplateLocation struct {
	Node       string
	VMID       int
	IsTemplate bool
	Status     string
}

// LiveClient interacts with a Proxmox VE cluster over its REST API with endpoint failover.
type LiveClient struct {
	cfg          config.ProxmoxConfig
	httpClient   *http.Client
	pollInterval time.Duration

	mu        sync.Mutex
	endpoints []string
	activeIdx int
}

// NewLiveClient creates a Proxmox VE REST API client from configuration.
func NewLiveClient(cfg config.ProxmoxConfig) *LiveClient {
	endpoints := make([]string, 0, len(cfg.Endpoints))
	for _, ep := range cfg.Endpoints {
		trimmed := strings.TrimRight(strings.TrimSpace(ep), "/")
		if trimmed != "" {
			endpoints = append(endpoints, trimmed)
		}
	}

	tr := &http.Transport{
		TLSClientConfig: &tls.Config{
			InsecureSkipVerify: cfg.InsecureTLS, //nolint:gosec // Proxmox self-signed certs are common in private clusters
		},
	}

	return &LiveClient{
		cfg:          cfg,
		endpoints:    endpoints,
		pollInterval: time.Second,
		httpClient: &http.Client{
			Transport: tr,
			Timeout:   30 * time.Second,
		},
	}
}

type pveEnvelope struct {
	Data json.RawMessage `json:"data"`
}

type clusterResource struct {
	ID       string  `json:"id"`
	Type     string  `json:"type"`
	Node     string  `json:"node"`
	Status   string  `json:"status"`
	VMID     int     `json:"vmid"`
	Name     string  `json:"name"`
	Template int     `json:"template"`
	CPU      float64 `json:"cpu"`
	MaxCPU   int     `json:"maxcpu"`
	Mem      int64   `json:"mem"`
	MaxMem   int64   `json:"maxmem"`
}

type taskStatus struct {
	Status     string `json:"status"`
	ExitStatus string `json:"exitstatus"`
}

// ListHosts queries cluster node and VM resources, filtering by AllowedNodes if configured.
func (c *LiveClient) ListHosts(ctx context.Context) ([]model.ProxmoxHost, error) {
	var nodes []clusterResource
	if err := c.doJSON(ctx, http.MethodGet, "/cluster/resources?type=node", nil, &nodes); err != nil {
		return nil, fmt.Errorf("list proxmox nodes: %w", err)
	}

	var vms []clusterResource
	if err := c.doJSON(ctx, http.MethodGet, "/cluster/resources?type=vm", nil, &vms); err != nil {
		return nil, fmt.Errorf("list proxmox vms: %w", err)
	}

	lxcCountByNode := make(map[string]int)
	for _, vm := range vms {
		if vm.Type == "lxc" && vm.Template == 0 {
			lxcCountByNode[vm.Node]++
		}
	}

	allowed := make(map[string]struct{}, len(c.cfg.AllowedNodes))
	for _, n := range c.cfg.AllowedNodes {
		if trimmed := strings.TrimSpace(n); trimmed != "" {
			allowed[trimmed] = struct{}{}
		}
	}

	out := make([]model.ProxmoxHost, 0, len(nodes))
	for _, n := range nodes {
		if len(allowed) > 0 {
			if _, ok := allowed[n.Node]; !ok {
				continue
			}
		}
		var memPercent float64
		if n.MaxMem > 0 {
			memPercent = float64(n.Mem) * 100.0 / float64(n.MaxMem)
		}
		out = append(out, model.ProxmoxHost{
			Name:            n.Node,
			Online:          n.Status == "online",
			CPUUsagePercent: n.CPU * 100.0,
			MemUsagePercent: memPercent,
			TotalCPUCores:   n.MaxCPU,
			TotalMemoryMB:   n.MaxMem / (1024 * 1024),
			UsedMemoryMB:    n.Mem / (1024 * 1024),
			ActiveLXCCount:  lxcCountByNode[n.Node],
		})
	}
	return out, nil
}

// NextAvailableVMID returns the lowest unused VMID within [start, end] across the cluster.
func (c *LiveClient) NextAvailableVMID(ctx context.Context, start, end int) (int, error) {
	var vms []clusterResource
	if err := c.doJSON(ctx, http.MethodGet, "/cluster/resources?type=vm", nil, &vms); err != nil {
		return 0, fmt.Errorf("query cluster vmids: %w", err)
	}

	used := make(map[int]struct{}, len(vms))
	for _, vm := range vms {
		if vm.VMID > 0 {
			used[vm.VMID] = struct{}{}
		}
	}
	for id := start; id <= end; id++ {
		if _, exists := used[id]; !exists {
			return id, nil
		}
	}
	return 0, fmt.Errorf("no available VMID in range %d-%d", start, end)
}

// FindTemplate locates an LXC template (or container) by VMID across the cluster.
func (c *LiveClient) FindTemplate(ctx context.Context, vmid int) (TemplateLocation, error) {
	var vms []clusterResource
	if err := c.doJSON(ctx, http.MethodGet, "/cluster/resources?type=vm", nil, &vms); err != nil {
		return TemplateLocation{}, fmt.Errorf("find template %d: %w", vmid, err)
	}

	for _, vm := range vms {
		if vm.Type == "lxc" && vm.VMID == vmid {
			return TemplateLocation{
				Node:       vm.Node,
				VMID:       vm.VMID,
				IsTemplate: vm.Template == 1,
				Status:     vm.Status,
			}, nil
		}
	}
	return TemplateLocation{}, fmt.Errorf("LXC template/container %d not found in Proxmox cluster", vmid)
}

// CloneAndStartLXC clones the template, migrates if on another node, applies worker config, and starts it.
func (c *LiveClient) CloneAndStartLXC(ctx context.Context, opts CloneOptions) error {
	srcNode := opts.Host
	srcVMID := opts.TemplateVMID

	if mappedID, ok := c.cfg.TemplateVMIDs[opts.Host]; ok && mappedID > 0 {
		srcVMID = mappedID
	} else {
		loc, err := c.FindTemplate(ctx, srcVMID)
		if err != nil {
			return err
		}
		srcNode = loc.Node
	}

	cloneForm := url.Values{}
	cloneForm.Set("newid", strconv.Itoa(opts.NewVMID))
	cloneForm.Set("hostname", opts.Hostname)
	cloneForm.Set("full", "1")
	if opts.Storage != "" {
		cloneForm.Set("storage", opts.Storage)
	}

	var cloneUPID string
	if err := c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/nodes/%s/lxc/%d/clone", url.PathEscape(srcNode), srcVMID), cloneForm, &cloneUPID); err != nil {
		return fmt.Errorf("clone LXC %d on %s: %w", srcVMID, srcNode, err)
	}
	if err := c.waitTask(ctx, srcNode, cloneUPID); err != nil {
		return fmt.Errorf("wait clone task for VMID %d: %w", opts.NewVMID, err)
	}

	if srcNode != opts.Host {
		migForm := url.Values{}
		migForm.Set("target", opts.Host)
		var migUPID string
		if err := c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/nodes/%s/lxc/%d/migrate", url.PathEscape(srcNode), opts.NewVMID), migForm, &migUPID); err != nil {
			return fmt.Errorf("migrate LXC %d from %s to %s: %w", opts.NewVMID, srcNode, opts.Host, err)
		}
		if err := c.waitTask(ctx, srcNode, migUPID); err != nil {
			return fmt.Errorf("wait migrate task for VMID %d: %w", opts.NewVMID, err)
		}
	}

	cfgForm := url.Values{}
	cfgForm.Set("hostname", opts.Hostname)
	if opts.Cores > 0 {
		cfgForm.Set("cores", strconv.Itoa(opts.Cores))
	}
	if opts.MemoryMB > 0 {
		cfgForm.Set("memory", strconv.Itoa(opts.MemoryMB))
	}
	cfgForm.Set("swap", "0")
	bridge := opts.Bridge
	if bridge == "" {
		bridge = "vmbr0"
	}
	cfgForm.Set("net0", fmt.Sprintf("name=eth0,bridge=%s,ip=dhcp", bridge))
	cfgForm.Set("onboot", "1")
	if c.cfg.ManagedTag != "" {
		cfgForm.Set("tags", c.cfg.ManagedTag)
	}

	if err := c.doJSON(ctx, http.MethodPut, fmt.Sprintf("/nodes/%s/lxc/%d/config", url.PathEscape(opts.Host), opts.NewVMID), cfgForm, nil); err != nil {
		return fmt.Errorf("configure LXC %d on %s: %w", opts.NewVMID, opts.Host, err)
	}

	var startUPID string
	if err := c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/nodes/%s/lxc/%d/status/start", url.PathEscape(opts.Host), opts.NewVMID), nil, &startUPID); err != nil {
		return fmt.Errorf("start LXC %d on %s: %w", opts.NewVMID, opts.Host, err)
	}
	if err := c.waitTask(ctx, opts.Host, startUPID); err != nil {
		return fmt.Errorf("wait start task for VMID %d: %w", opts.NewVMID, err)
	}
	return nil
}

// DestroyLXC stops (if running) and purges the specified LXC container from the cluster.
func (c *LiveClient) DestroyLXC(ctx context.Context, host string, vmid int) error {
	var vms []clusterResource
	if err := c.doJSON(ctx, http.MethodGet, "/cluster/resources?type=vm", nil, &vms); err != nil {
		return fmt.Errorf("lookup LXC %d before destroy: %w", vmid, err)
	}

	var found *clusterResource
	for i := range vms {
		if vms[i].Type == "lxc" && vms[i].VMID == vmid {
			found = &vms[i]
			break
		}
	}
	if found == nil {
		// Already absent from cluster.
		return nil
	}

	targetNode := found.Node
	if targetNode == "" {
		targetNode = host
	}

	if found.Status != "stopped" {
		var stopUPID string
		if err := c.doJSON(ctx, http.MethodPost, fmt.Sprintf("/nodes/%s/lxc/%d/status/stop", url.PathEscape(targetNode), vmid), nil, &stopUPID); err != nil {
			return fmt.Errorf("stop LXC %d on %s: %w", vmid, targetNode, err)
		}
		if err := c.waitTask(ctx, targetNode, stopUPID); err != nil {
			return fmt.Errorf("wait stop task for VMID %d: %w", vmid, err)
		}
	}

	var delUPID string
	if err := c.doJSON(ctx, http.MethodDelete, fmt.Sprintf("/nodes/%s/lxc/%d?purge=1&force=1", url.PathEscape(targetNode), vmid), nil, &delUPID); err != nil {
		return fmt.Errorf("delete LXC %d on %s: %w", vmid, targetNode, err)
	}
	if err := c.waitTask(ctx, targetNode, delUPID); err != nil {
		return fmt.Errorf("wait delete task for VMID %d: %w", vmid, err)
	}
	return nil
}

func (c *LiveClient) waitTask(ctx context.Context, node, upid string) error {
	if strings.TrimSpace(upid) == "" {
		return nil
	}
	path := fmt.Sprintf("/nodes/%s/tasks/%s/status", url.PathEscape(node), url.PathEscape(upid))

	for {
		var st taskStatus
		if err := c.doJSON(ctx, http.MethodGet, path, nil, &st); err != nil {
			return err
		}
		if st.Status == "stopped" {
			if st.ExitStatus != "OK" {
				return fmt.Errorf("proxmox task %s failed with status %q", upid, st.ExitStatus)
			}
			return nil
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(c.pollInterval):
		}
	}
}

func (c *LiveClient) doJSON(ctx context.Context, method, path string, form url.Values, out any) error {
	endpoints, startIdx := c.orderedEndpoints()
	if len(endpoints) == 0 {
		return errors.New("no Proxmox API endpoints configured")
	}

	var encodedBody string
	if form != nil {
		encodedBody = form.Encode()
	}

	var lastErr error
	for offset := 0; offset < len(endpoints); offset++ {
		idx := (startIdx + offset) % len(endpoints)
		base := endpoints[idx]

		var bodyReader io.Reader
		if encodedBody != "" {
			bodyReader = strings.NewReader(encodedBody)
		}

		req, err := http.NewRequestWithContext(ctx, method, base+path, bodyReader)
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", fmt.Sprintf("PVEAPIToken=%s=%s", c.cfg.TokenID, c.cfg.TokenSecret))
		if encodedBody != "" {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}

		resp, err := c.httpClient.Do(req)
		if err != nil {
			lastErr = fmt.Errorf("endpoint %s request failed: %w", base, err)
			continue
		}

		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		resp.Body.Close()
		if readErr != nil {
			lastErr = fmt.Errorf("endpoint %s read body failed: %w", base, readErr)
			continue
		}

		if resp.StatusCode >= 500 {
			lastErr = fmt.Errorf("endpoint %s returned HTTP %d: %s", base, resp.StatusCode, strings.TrimSpace(string(raw)))
			continue
		}
		if resp.StatusCode >= 400 {
			return fmt.Errorf("proxmox API %s %s returned HTTP %d: %s", method, path, resp.StatusCode, strings.TrimSpace(string(raw)))
		}

		c.setActiveIndex(idx)

		if out == nil {
			return nil
		}
		var env pveEnvelope
		if err := json.Unmarshal(raw, &env); err != nil {
			return fmt.Errorf("decode proxmox envelope from %s: %w", path, err)
		}
		if len(env.Data) == 0 || string(env.Data) == "null" {
			return nil
		}
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("decode proxmox data from %s: %w", path, err)
		}
		return nil
	}

	if lastErr != nil {
		return lastErr
	}
	return errors.New("all Proxmox API endpoints failed")
}

func (c *LiveClient) orderedEndpoints() ([]string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.endpoints, c.activeIdx
}

func (c *LiveClient) setActiveIndex(idx int) {
	c.mu.Lock()
	c.activeIdx = idx
	c.mu.Unlock()
}
