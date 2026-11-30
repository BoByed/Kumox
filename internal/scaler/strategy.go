package scaler

import (
	"errors"

	"kumox/internal/model"
)

// HostSelector selects the target Proxmox host for provisioning a new worker LXC.
type HostSelector interface {
	Name() model.StrategyType
	SelectHost(hosts []model.ProxmoxHost) (*model.ProxmoxHost, error)
}

// BalancedStrategy distributes new workers across the least-loaded online Proxmox host.
type BalancedStrategy struct{}

func (s *BalancedStrategy) Name() model.StrategyType {
	return model.StrategyBalanced
}

func (s *BalancedStrategy) SelectHost(hosts []model.ProxmoxHost) (*model.ProxmoxHost, error) {
	var best *model.ProxmoxHost
	bestScore := 0.0

	for i := range hosts {
		h := &hosts[i]
		if !h.Online {
			continue
		}
		score := combinedLoadScore(*h)
		if best == nil || score < bestScore {
			best = h
			bestScore = score
		}
	}
	if best == nil {
		return nil, errors.New("no online Proxmox hosts available")
	}
	chosen := *best
	return &chosen, nil
}

// ConsolidationStrategy packs workers onto the highest-loaded online host under MaxUtilization
// before spilling over to additional hosts.
type ConsolidationStrategy struct {
	MaxUtilization float64
}

func (s *ConsolidationStrategy) Name() model.StrategyType {
	return model.StrategyConsolidation
}

func (s *ConsolidationStrategy) SelectHost(hosts []model.ProxmoxHost) (*model.ProxmoxHost, error) {
	var bestUnderCap *model.ProxmoxHost
	bestUnderScore := -1.0

	var leastLoaded *model.ProxmoxHost
	leastScore := 0.0

	for i := range hosts {
		h := &hosts[i]
		if !h.Online {
			continue
		}
		score := combinedLoadScore(*h)
		if leastLoaded == nil || score < leastScore {
			leastLoaded = h
			leastScore = score
		}
		if h.CPUUsagePercent < s.MaxUtilization && h.MemUsagePercent < s.MaxUtilization {
			if bestUnderCap == nil || score > bestUnderScore {
				bestUnderCap = h
				bestUnderScore = score
			}
		}
	}

	if bestUnderCap != nil {
		chosen := *bestUnderCap
		return &chosen, nil
	}
	if leastLoaded != nil {
		chosen := *leastLoaded
		return &chosen, nil
	}
	return nil, errors.New("no online Proxmox hosts available")
}

// NewHostSelector instantiates the HostSelector matching the configured strategy.
func NewHostSelector(strategy model.StrategyType, maxUtil float64) HostSelector {
	if strategy == model.StrategyConsolidation {
		return &ConsolidationStrategy{MaxUtilization: maxUtil}
	}
	return &BalancedStrategy{}
}

func combinedLoadScore(h model.ProxmoxHost) float64 {
	return (h.CPUUsagePercent + h.MemUsagePercent) / 2.0
}
