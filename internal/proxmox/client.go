package proxmox

import (
	"context"

	"kumox/internal/model"
)

// CloneOptions specifies parameters for cloning and starting a worker LXC container.
type CloneOptions struct {
	Host         string
	TemplateVMID int
	NewVMID      int
	Hostname     string
	Bridge       string
	Storage      string
	Cores        int
	MemoryMB     int
	DiskGB       int
}

// Client defines operations against the Proxmox VE API.
type Client interface {
	ListHosts(ctx context.Context) ([]model.ProxmoxHost, error)
	NextAvailableVMID(ctx context.Context, start, end int) (int, error)
	CloneAndStartLXC(ctx context.Context, opts CloneOptions) error
	DestroyLXC(ctx context.Context, host string, vmid int) error
}
