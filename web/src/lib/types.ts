export type StrategyType = 'balanced' | 'consolidation';

export type EventType =
  | 'info'
  | 'scale_out'
  | 'scale_in'
  | 'auto_heal'
  | 'bootstrap'
  | 'config_patch'
  | 'error';

export interface ProxmoxHost {
  name: string;
  online: boolean;
  cpu_usage_percent: number;
  mem_usage_percent: number;
  total_cpu_cores: number;
  total_memory_mb: number;
  used_memory_mb: number;
  active_lxc_count: number;
}

export interface WorkerNode {
  name: string;
  vmid: number;
  proxmox_host: string;
  ip: string;
  ready: boolean;
  unschedulable: boolean;
  managed: boolean;
  cpu_usage_percent: number;
  mem_usage_percent: number;
  pod_count: number;
  not_ready_since?: string;
  joined_at: string;
}

export interface ClusterMetrics {
  avg_cpu_percent: number;
  avg_mem_percent: number;
  pending_pods: number;
  collected_at: string;
}

export interface ScalingEvent {
  id: string;
  type: EventType;
  message: string;
  node_name?: string;
  host_name?: string;
  vmid?: number;
  timestamp: string;
}

export interface PendingBootstrap {
  hostname: string;
  vmid: number;
  host: string;
  created_at: string;
  expires_at: string;
}

export interface EditableScalerConfig {
  enabled: boolean;
  strategy: StrategyType;
  min_nodes: number;
  max_nodes: number;
  scale_up_cpu_threshold: number;
  scale_up_memory_threshold: number;
  scale_down_cpu_threshold: number;
  scale_down_memory_threshold: number;
  polling_interval_sec: number;
  cooldown_period_sec: number;
  scale_down_stabilization_window_sec: number;
  not_ready_timeout_sec: number;
  join_ready_timeout_sec: number;
  consolidation_host_max_utilization: number;
  max_join_retries: number;
}

export interface EditableProxmoxConfig {
  template_vmid: number;
  vmid_range_start: number;
  vmid_range_end: number;
  worker_name_prefix: string;
  network_bridge: string;
  storage: string;
  cores: number;
  memory_mb: number;
  disk_gb: number;
}

export interface EditableConfigResponse {
  config_path: string;
  persisted: boolean;
  scaler: EditableScalerConfig;
  proxmox: EditableProxmoxConfig;
}

export interface RuntimeConfigUpdate {
  enabled?: boolean;
  strategy?: StrategyType;
  min_nodes?: number;
  max_nodes?: number;
  scale_up_cpu_threshold?: number;
  scale_up_memory_threshold?: number;
  scale_down_cpu_threshold?: number;
  scale_down_memory_threshold?: number;
  polling_interval_sec?: number;
  cooldown_period_sec?: number;
  scale_down_stabilization_window_sec?: number;
  not_ready_timeout_sec?: number;
  join_ready_timeout_sec?: number;
  consolidation_host_max_utilization?: number;
  max_join_retries?: number;
  template_vmid?: number;
  vmid_range_start?: number;
  vmid_range_end?: number;
  worker_name_prefix?: string;
  network_bridge?: string;
  storage?: string;
  cores?: number;
  memory_mb?: number;
  disk_gb?: number;
}

export interface ControllerStatus {
  mode: string;
  enabled: boolean;
  strategy: StrategyType;
  min_nodes: number;
  max_nodes: number;
  scale_up_cpu_threshold: number;
  scale_up_memory_threshold: number;
  scale_down_cpu_threshold: number;
  scale_down_memory_threshold: number;
  in_cooldown: boolean;
  cooldown_remaining_sec: number;
  low_load_duration_sec: number;
  stabilization_window_sec: number;
  scaling_in_progress: boolean;
  metrics: ClusterMetrics;
  proxmox_hosts: ProxmoxHost[] | null;
  workers: WorkerNode[] | null;
  pending_bootstraps: PendingBootstrap[] | null;
  recent_events: ScalingEvent[] | null;
  last_updated: string;
}
