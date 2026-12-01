package k8s

import (
	"context"
	"crypto/rand"
	"fmt"
	"sync"
	"time"

	"kumox/internal/model"
)

// MockClient simulates Kubernetes API operations in memory for development and tests.
type MockClient struct {
	mu          sync.RWMutex
	workers     map[string]model.WorkerNode
	pendingPods int
	caCertHash  string
}

// NewMockClient initializes a MockClient seeded with 2 healthy worker nodes.
func NewMockClient() *MockClient {
	now := time.Now()
	return &MockClient{
		workers: map[string]model.WorkerNode{
			"k8s-worker-201": {
				Name:            "k8s-worker-201",
				VMID:            201,
				ProxmoxHost:     "pve-1",
				IP:              "192.168.31.101",
				Ready:           true,
				Managed:         true,
				CPUUsagePercent: 42.5,
				MemUsagePercent: 48.0,
				PodCount:        6,
				JoinedAt:        now.Add(-2 * time.Hour),
			},
			"k8s-worker-202": {
				Name:            "k8s-worker-202",
				VMID:            202,
				ProxmoxHost:     "pve-2",
				IP:              "192.168.31.102",
				Ready:           true,
				Managed:         true,
				CPUUsagePercent: 35.0,
				MemUsagePercent: 41.0,
				PodCount:        4,
				JoinedAt:        now.Add(-90 * time.Minute),
			},
		},
		pendingPods: 0,
		caCertHash:  "sha256:mock0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
	}
}

func (m *MockClient) ListWorkers(_ context.Context) ([]model.WorkerNode, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	out := make([]model.WorkerNode, 0, len(m.workers))
	for _, w := range m.workers {
		out = append(out, w)
	}
	return out, nil
}

func (m *MockClient) CountPendingPods(_ context.Context) (int, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.pendingPods, nil
}

// SetPendingPods allows tests or simulation harnesses to inject pending pods.
func (m *MockClient) SetPendingPods(n int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pendingPods = n
}

func (m *MockClient) CreateBootstrapToken(_ context.Context, _ time.Duration) (string, error) {
	return fmt.Sprintf("%s.%s", randomTokenPart(6), randomTokenPart(16)), nil
}

func (m *MockClient) GetCACertHash(_ context.Context) (string, error) {
	return m.caCertHash, nil
}

func (m *MockClient) CanSafelyDrainPDB(_ context.Context, nodeName string) (bool, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if _, ok := m.workers[nodeName]; !ok {
		return false, fmt.Errorf("node %q not found", nodeName)
	}
	return true, nil
}

func (m *MockClient) CordonNode(_ context.Context, nodeName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.workers[nodeName]
	if !ok {
		return fmt.Errorf("node %q not found", nodeName)
	}
	w.Unschedulable = true
	m.workers[nodeName] = w
	return nil
}

func (m *MockClient) UncordonNode(_ context.Context, nodeName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.workers[nodeName]
	if !ok {
		return fmt.Errorf("node %q not found", nodeName)
	}
	w.Unschedulable = false
	m.workers[nodeName] = w
	return nil
}

func (m *MockClient) DrainNode(_ context.Context, nodeName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.workers[nodeName]
	if !ok {
		return fmt.Errorf("node %q not found", nodeName)
	}
	w.PodCount = 0
	m.workers[nodeName] = w
	return nil
}

func (m *MockClient) DeleteNode(_ context.Context, nodeName string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.workers, nodeName)
	return nil
}

func (m *MockClient) LabelManagedNode(_ context.Context, nodeName string, vmid int, proxmoxHost string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	w, ok := m.workers[nodeName]
	if !ok {
		return fmt.Errorf("node %q not found", nodeName)
	}
	w.Managed = true
	w.VMID = vmid
	w.ProxmoxHost = proxmoxHost
	m.workers[nodeName] = w
	return nil
}

func (m *MockClient) WaitNodeReady(ctx context.Context, nodeName string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		m.mu.RLock()
		w, ok := m.workers[nodeName]
		m.mu.RUnlock()
		if ok && w.Ready {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out waiting for node %q to become Ready", nodeName)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

// RegisterMockNode inserts or updates a simulated worker node after bootstrap completion.
func (m *MockClient) RegisterMockNode(hostname string, vmid int, host string) {
	m.mu.Lock()
	defer m.mu.Unlock()

	ipOctet := 100 + (vmid % 100)
	m.workers[hostname] = model.WorkerNode{
		Name:            hostname,
		VMID:            vmid,
		ProxmoxHost:     host,
		IP:              fmt.Sprintf("192.168.31.%d", ipOctet),
		Ready:           true,
		Managed:         true,
		CPUUsagePercent: 18.0,
		MemUsagePercent: 24.0,
		PodCount:        1,
		JoinedAt:        time.Now(),
	}
}

func randomTokenPart(n int) string {
	const alphabet = "abcdefghijklmnopqrstuvwxyz0123456789"
	b := make([]byte, n)
	_, _ = rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return string(b)
}
