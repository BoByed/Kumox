package scaler

import (
	"testing"

	"kumox/internal/model"
)

func TestBalancedStrategySelectHost(t *testing.T) {
	hosts := []model.ProxmoxHost{
		{Name: "pve-1", Online: true, CPUUsagePercent: 60, MemUsagePercent: 50},
		{Name: "pve-2", Online: true, CPUUsagePercent: 20, MemUsagePercent: 30},
		{Name: "pve-3", Online: false, CPUUsagePercent: 5, MemUsagePercent: 5},
	}

	sel := NewHostSelector(model.StrategyBalanced, 80)
	got, err := sel.SelectHost(hosts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Name != "pve-2" {
		t.Fatalf("expected pve-2 (lowest load online), got %s", got.Name)
	}
}

func TestConsolidationStrategySelectHost(t *testing.T) {
	hosts := []model.ProxmoxHost{
		{Name: "pve-1", Online: true, CPUUsagePercent: 65, MemUsagePercent: 70},
		{Name: "pve-2", Online: true, CPUUsagePercent: 25, MemUsagePercent: 30},
		{Name: "pve-3", Online: true, CPUUsagePercent: 85, MemUsagePercent: 60}, // exceeds 80% cap
		{Name: "pve-4", Online: false, CPUUsagePercent: 75, MemUsagePercent: 75},
	}

	sel := NewHostSelector(model.StrategyConsolidation, 80)
	got, err := sel.SelectHost(hosts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Name != "pve-1" {
		t.Fatalf("expected pve-1 (highest load under cap), got %s", got.Name)
	}
}

func TestConsolidationFallbackWhenAllExceedCap(t *testing.T) {
	hosts := []model.ProxmoxHost{
		{Name: "pve-1", Online: true, CPUUsagePercent: 90, MemUsagePercent: 88},
		{Name: "pve-2", Online: true, CPUUsagePercent: 82, MemUsagePercent: 84},
	}

	sel := NewHostSelector(model.StrategyConsolidation, 80)
	got, err := sel.SelectHost(hosts)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Name != "pve-2" {
		t.Fatalf("expected fallback to least-loaded online host pve-2, got %s", got.Name)
	}
}

func TestStrategyErrorWhenAllOffline(t *testing.T) {
	hosts := []model.ProxmoxHost{
		{Name: "pve-1", Online: false, CPUUsagePercent: 10, MemUsagePercent: 10},
	}

	for _, st := range []model.StrategyType{model.StrategyBalanced, model.StrategyConsolidation} {
		sel := NewHostSelector(st, 80)
		if _, err := sel.SelectHost(hosts); err == nil {
			t.Fatalf("expected error for %s when all hosts are offline", st)
		}
	}
}
