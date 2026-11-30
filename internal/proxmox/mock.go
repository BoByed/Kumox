package proxmox

import (
	"context"
	"fmt"
	"sync"

	"kumox/internal/model"
)

type mockLXC struct {
	VMID     int
	Host     string
	Hostname string
	MemoryMB int
}

// MockClient simulates Proxmox VE hosts and LXC lifecycle in memory.
type MockClient struct {
	mu    sync.RWMutex
	hosts map[string]model.ProxmoxHost
	lxcs  map[int]mockLXC
}

// NewMockClient initializes a MockClient with two Proxmox VE hosts and baseline LXCs.
func NewMockClient() *MockClient {
	return &MockClient{
		hosts: map[string]model.ProxmoxHost{
			"pve-1": {
				Name:            "pve-1",
				Online:          true,
				CPUUsagePercent: 34.0,
				MemUsagePercent: 46.0,
				TotalCPUCores:   8,
				TotalMemoryMB:   16384,
				UsedMemoryMB:    7536,
				ActiveLXCCount:  1,
			},
			"pve-2": {
				Name:            "pve-2",
				Online:          true,
				CPUUsagePercent: 28.0,
				MemUsagePercent: 39.0,
				TotalCPUCores:   8,
				TotalMemoryMB:   16384,
				UsedMemoryMB:    6390,
				ActiveLXCCount:  1,
			},
		},
		lxcs: map[int]mockLXC{
			201: {VMID: 201, Host: "pve-1", Hostname: "k8s-worker-201", MemoryMB: 2048},
			202: {VMID: 202, Host: "pve-2", Hostname: "k8s-worker-202", MemoryMB: 2048},
		},
	}
}

func (m *MockClient) ListHosts(_ context.Context) ([]model.ProxmoxHost, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]model.ProxmoxHost, 0, len(m.hosts))
	for _, h := range m.hosts {
		out = append(out, h)
	}
	return out, nil
}

func (m *MockClient) NextAvailableVMID(_ context.Context, start, end int) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	for id := start; id <= end; id++ {
		if _, exists := m.lxcs[id]; !exists {
			return id, nil
		}
	}
	return 0, fmt.Errorf("no available VMID in range %d-%d", start, end)
}

func (m *MockClient) CloneAndStartLXC(_ context.Context, opts CloneOptions) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	host, ok := m.hosts[opts.Host]
	if !ok {
		return fmt.Errorf("proxmox host %q not found", opts.Host)
	}
	if !host.Online {
		return fmt.Errorf("proxmox host %q is offline", opts.Host)
	}
	if _, exists := m.lxcs[opts.NewVMID]; exists {
		return fmt.Errorf("vmid %d already exists", opts.NewVMID)
	}

	memMB := opts.MemoryMB
	if memMB <= 0 {
		memMB = 2048
	}
	m.lxcs[opts.NewVMID] = mockLXC{
		VMID:     opts.NewVMID,
		Host:     opts.Host,
		Hostname: opts.Hostname,
		MemoryMB: memMB,
	}

	host.ActiveLXCCount++
	host.UsedMemoryMB += int64(memMB)
	if host.TotalMemoryMB > 0 {
		host.MemUsagePercent = float64(host.UsedMemoryMB) * 100 / float64(host.TotalMemoryMB)
	}
	host.CPUUsagePercent = minFloat(95, host.CPUUsagePercent+8.0)
	m.hosts[opts.Host] = host
	return nil
}

func (m *MockClient) DestroyLXC(_ context.Context, hostName string, vmid int) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	lxc, exists := m.lxcs[vmid]
	if !exists {
		return nil
	}
	targetHost := hostName
	if targetHost == "" {
		targetHost = lxc.Host
	}
	delete(m.lxcs, vmid)

	if host, ok := m.hosts[targetHost]; ok {
		if host.ActiveLXCCount > 0 {
			host.ActiveLXCCount--
		}
		host.UsedMemoryMB = maxInt64(0, host.UsedMemoryMB-int64(lxc.MemoryMB))
		if host.TotalMemoryMB > 0 {
			host.MemUsagePercent = float64(host.UsedMemoryMB) * 100 / float64(host.TotalMemoryMB)
		}
		host.CPUUsagePercent = maxFloat(5, host.CPUUsagePercent-8.0)
		m.hosts[targetHost] = host
	}
	return nil
}

func minFloat(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}

func maxFloat(a, b float64) float64 {
	if a > b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
