package metrics

import (
	"context"

	"kumox/internal/model"
)

// Client defines PromQL metric collection operations.
type Client interface {
	FetchClusterMetrics(ctx context.Context) (model.ClusterMetrics, error)
	FetchNodeMetrics(ctx context.Context) (map[string]model.NodeMetrics, error)
}
