package k8s

import (
	"context"
	"time"

	"kumox/internal/model"
)

// Client defines operations against the Kubernetes control plane.
type Client interface {
	ListWorkers(ctx context.Context) ([]model.WorkerNode, error)
	CountPendingPods(ctx context.Context) (int, error)
	CreateBootstrapToken(ctx context.Context, ttl time.Duration) (string, error)
	GetCACertHash(ctx context.Context) (string, error)
	CanSafelyDrainPDB(ctx context.Context, nodeName string) (bool, error)
	CordonNode(ctx context.Context, nodeName string) error
	UncordonNode(ctx context.Context, nodeName string) error
	DrainNode(ctx context.Context, nodeName string) error
	DeleteNode(ctx context.Context, nodeName string) error
	WaitNodeReady(ctx context.Context, nodeName string, timeout time.Duration) error
	LabelManagedNode(ctx context.Context, nodeName string, vmid int, proxmoxHost string) error
}
