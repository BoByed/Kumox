package metrics

import (
	"context"
	"sync"
	"time"

	"kumox/internal/model"
)

// MockClient returns simulated cluster resource metrics for development and tests.
type MockClient struct {
	mu          sync.RWMutex
	avgCPU      float64
	avgMem      float64
	pendingPods int
}

// NewMockClient initializes a MockClient with steady-state baseline utilization.
func NewMockClient() *MockClient {
	return &MockClient{
		avgCPU: 42.0,
		avgMem: 46.5,
	}
}

func (m *MockClient) FetchClusterMetrics(_ context.Context) (model.ClusterMetrics, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return model.ClusterMetrics{
		AvgCPUPercent: m.avgCPU,
		AvgMemPercent: m.avgMem,
		PendingPods:   m.pendingPods,
		CollectedAt:   time.Now(),
	}, nil
}

func (m *MockClient) FetchNodeMetrics(_ context.Context) (map[string]model.NodeMetrics, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return map[string]model.NodeMetrics{
		"k8s-worker-201": {CPUUsagePercent: m.avgCPU, MemUsagePercent: m.avgMem},
		"k8s-worker-202": {CPUUsagePercent: m.avgCPU * 0.85, MemUsagePercent: m.avgMem * 0.9},
	}, nil
}

// SetMetrics updates simulated CPU, memory, and pending pod metrics.
func (m *MockClient) SetMetrics(cpu, mem float64, pending int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.avgCPU = cpu
	m.avgMem = mem
	m.pendingPods = pending
}
