package model

import "time"

// StrategyType defines the Proxmox host selection strategy during scale-out.
type StrategyType string

const (
	StrategyBalanced      StrategyType = "balanced"
	StrategyConsolidation StrategyType = "consolidation"
)

// ProxmoxHost represents the current resource state of a Proxmox VE node.
type ProxmoxHost struct {
	Name            string  `json:"name"`
	Online          bool    `json:"online"`
	CPUUsagePercent float64 `json:"cpu_usage_percent"`
	MemUsagePercent float64 `json:"mem_usage_percent"`
	TotalCPUCores   int     `json:"total_cpu_cores"`
	TotalMemoryMB   int64   `json:"total_memory_mb"`
	UsedMemoryMB    int64   `json:"used_memory_mb"`
	ActiveLXCCount  int     `json:"active_lxc_count"`
}

// WorkerNode represents a Kubernetes worker node backed by a Proxmox LXC container.
type WorkerNode struct {
	Name            string    `json:"name"`
	VMID            int       `json:"vmid"`
	ProxmoxHost     string    `json:"proxmox_host"`
	IP              string    `json:"ip"`
	Ready           bool      `json:"ready"`
	Unschedulable   bool      `json:"unschedulable"`
	Managed         bool      `json:"managed"`
	CPUUsagePercent float64   `json:"cpu_usage_percent"`
	MemUsagePercent float64   `json:"mem_usage_percent"`
	PodCount        int       `json:"pod_count"`
	NotReadySince   time.Time `json:"not_ready_since,omitempty"`
	JoinedAt        time.Time `json:"joined_at"`
}

// ClusterMetrics represents aggregated metrics queried from Prometheus.
type ClusterMetrics struct {
	AvgCPUPercent float64   `json:"avg_cpu_percent"`
	AvgMemPercent float64   `json:"avg_mem_percent"`
	PendingPods   int       `json:"pending_pods"`
	CollectedAt   time.Time `json:"collected_at"`
}

// NodeMetrics holds per-node CPU and memory utilization percentages.
type NodeMetrics struct {
	CPUUsagePercent float64 `json:"cpu_usage_percent"`
	MemUsagePercent float64 `json:"mem_usage_percent"`
}

// EventType categorizes controller actions and telemetry updates.
type EventType string

const (
	EventInfo        EventType = "info"
	EventScaleOut    EventType = "scale_out"
	EventScaleIn     EventType = "scale_in"
	EventAutoHeal    EventType = "auto_heal"
	EventBootstrap   EventType = "bootstrap"
	EventConfigPatch EventType = "config_patch"
	EventError       EventType = "error"
)

// ScalingEvent records an action or state transition emitted to the UI and logs.
type ScalingEvent struct {
	ID        string    `json:"id"`
	Type      EventType `json:"type"`
	Message   string    `json:"message"`
	NodeName  string    `json:"node_name,omitempty"`
	HostName  string    `json:"host_name,omitempty"`
	VMID      int       `json:"vmid,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

// PendingBootstrap tracks an LXC instance awaiting its pull-based kubeadm join request.
type PendingBootstrap struct {
	Hostname  string    `json:"hostname"`
	VMID      int       `json:"vmid"`
	Host      string    `json:"host"`
	CreatedAt time.Time `json:"created_at"`
	ExpiresAt time.Time `json:"expires_at"`
}

// EditableScalerConfig represents scaler settings exposed to the Web UI in seconds.
type EditableScalerConfig struct {
	Enabled                         bool         `json:"enabled"`
	Strategy                        StrategyType `json:"strategy"`
	MinNodes                        int          `json:"min_nodes"`
	MaxNodes                        int          `json:"max_nodes"`
	ScaleUpCPUThreshold             float64      `json:"scale_up_cpu_threshold"`
	ScaleUpMemoryThreshold          float64      `json:"scale_up_memory_threshold"`
	ScaleDownCPUThreshold           float64      `json:"scale_down_cpu_threshold"`
	ScaleDownMemoryThreshold        float64      `json:"scale_down_memory_threshold"`
	PollingIntervalSec              int          `json:"polling_interval_sec"`
	CooldownPeriodSec               int          `json:"cooldown_period_sec"`
	ScaleDownStabilizationWindowSec int          `json:"scale_down_stabilization_window_sec"`
	NotReadyTimeoutSec              int          `json:"not_ready_timeout_sec"`
	JoinReadyTimeoutSec             int          `json:"join_ready_timeout_sec"`
	ConsolidationHostMaxUtilization float64      `json:"consolidation_host_max_utilization"`
	MaxJoinRetries                  int          `json:"max_join_retries"`
}

// EditableProxmoxConfig represents non-secret worker provisioning settings editable in the Web UI.
type EditableProxmoxConfig struct {
	TemplateVMID     int    `json:"template_vmid"`
	VMIDRangeStart   int    `json:"vmid_range_start"`
	VMIDRangeEnd     int    `json:"vmid_range_end"`
	WorkerNamePrefix string `json:"worker_name_prefix"`
	NetworkBridge    string `json:"network_bridge"`
	Storage          string `json:"storage"`
	Cores            int    `json:"cores"`
	MemoryMB         int    `json:"memory_mb"`
	DiskGB           int    `json:"disk_gb"`
}

// EditableConfigResponse is returned by GET /api/config without exposing secrets.
type EditableConfigResponse struct {
	ConfigPath string                `json:"config_path"`
	Persisted  bool                  `json:"persisted"`
	Scaler     EditableScalerConfig  `json:"scaler"`
	Proxmox    EditableProxmoxConfig `json:"proxmox"`
}

// RuntimeConfigUpdate represents partial runtime updates allowed via PATCH /api/config.
type RuntimeConfigUpdate struct {
	Enabled                         *bool         `json:"enabled,omitempty"`
	Strategy                        *StrategyType `json:"strategy,omitempty"`
	MinNodes                        *int          `json:"min_nodes,omitempty"`
	MaxNodes                        *int          `json:"max_nodes,omitempty"`
	ScaleUpCPUThreshold             *float64      `json:"scale_up_cpu_threshold,omitempty"`
	ScaleUpMemoryThreshold          *float64      `json:"scale_up_memory_threshold,omitempty"`
	ScaleDownCPUThreshold           *float64      `json:"scale_down_cpu_threshold,omitempty"`
	ScaleDownMemoryThreshold        *float64      `json:"scale_down_memory_threshold,omitempty"`
	PollingIntervalSec              *int          `json:"polling_interval_sec,omitempty"`
	CooldownPeriodSec               *int          `json:"cooldown_period_sec,omitempty"`
	ScaleDownStabilizationWindowSec *int          `json:"scale_down_stabilization_window_sec,omitempty"`
	NotReadyTimeoutSec              *int          `json:"not_ready_timeout_sec,omitempty"`
	JoinReadyTimeoutSec             *int          `json:"join_ready_timeout_sec,omitempty"`
	ConsolidationHostMaxUtilization *float64      `json:"consolidation_host_max_utilization,omitempty"`
	MaxJoinRetries                  *int          `json:"max_join_retries,omitempty"`
	TemplateVMID                    *int          `json:"template_vmid,omitempty"`
	VMIDRangeStart                  *int          `json:"vmid_range_start,omitempty"`
	VMIDRangeEnd                    *int          `json:"vmid_range_end,omitempty"`
	WorkerNamePrefix                *string       `json:"worker_name_prefix,omitempty"`
	NetworkBridge                   *string       `json:"network_bridge,omitempty"`
	Storage                         *string       `json:"storage,omitempty"`
	Cores                           *int          `json:"cores,omitempty"`
	MemoryMB                        *int          `json:"memory_mb,omitempty"`
	DiskGB                          *int          `json:"disk_gb,omitempty"`
}

// ControllerStatus is the unified state snapshot returned to the dashboard and SSE stream.
type ControllerStatus struct {
	Mode                      string             `json:"mode"`
	Enabled                   bool               `json:"enabled"`
	Strategy                  StrategyType       `json:"strategy"`
	MinNodes                  int                `json:"min_nodes"`
	MaxNodes                  int                `json:"max_nodes"`
	ScaleUpCPUThreshold       float64            `json:"scale_up_cpu_threshold"`
	ScaleUpMemoryThreshold    float64            `json:"scale_up_memory_threshold"`
	ScaleDownCPUThreshold     float64            `json:"scale_down_cpu_threshold"`
	ScaleDownMemoryThreshold  float64            `json:"scale_down_memory_threshold"`
	InCooldown                bool               `json:"in_cooldown"`
	CooldownRemainingSec      int                `json:"cooldown_remaining_sec"`
	LowLoadDurationSec        int                `json:"low_load_duration_sec"`
	StabilizationWindowSec    int                `json:"stabilization_window_sec"`
	ScalingInProgress         bool               `json:"scaling_in_progress"`
	Metrics                   ClusterMetrics     `json:"metrics"`
	ProxmoxHosts              []ProxmoxHost      `json:"proxmox_hosts"`
	Workers                   []WorkerNode       `json:"workers"`
	PendingBootstraps         []PendingBootstrap `json:"pending_bootstraps"`
	RecentEvents              []ScalingEvent     `json:"recent_events"`
	LastUpdated               time.Time          `json:"last_updated"`
}
