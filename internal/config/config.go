package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"

	"kumox/internal/model"
)

// Config holds all configuration sections for the Kumox autoscaler.
type Config struct {
	Mode       string           `yaml:"mode" json:"mode"`
	Server     ServerConfig     `yaml:"server" json:"server"`
	Scaler     ScalerConfig     `yaml:"scaler" json:"scaler"`
	Proxmox    ProxmoxConfig    `yaml:"proxmox" json:"proxmox"`
	Kubernetes KubernetesConfig `yaml:"kubernetes" json:"kubernetes"`
	Prometheus PrometheusConfig `yaml:"prometheus" json:"prometheus"`
	Bootstrap  BootstrapConfig  `yaml:"bootstrap" json:"bootstrap"`
}

// ServerConfig configures the HTTP and SSE API server.
type ServerConfig struct {
	ListenAddr string `yaml:"listen_addr" json:"listen_addr"`
	StaticDir  string `yaml:"static_dir" json:"static_dir"`
}

// ScalerConfig configures the core autoscaler decision loop and safety guards.
type ScalerConfig struct {
	Enabled                         bool               `yaml:"enabled" json:"enabled"`
	Strategy                        model.StrategyType `yaml:"strategy" json:"strategy"`
	MinNodes                        int                `yaml:"min_nodes" json:"min_nodes"`
	MaxNodes                        int                `yaml:"max_nodes" json:"max_nodes"`
	ScaleUpCPUThreshold             float64            `yaml:"scale_up_cpu_threshold" json:"scale_up_cpu_threshold"`
	ScaleUpMemoryThreshold          float64            `yaml:"scale_up_memory_threshold" json:"scale_up_memory_threshold"`
	ScaleDownCPUThreshold           float64            `yaml:"scale_down_cpu_threshold" json:"scale_down_cpu_threshold"`
	ScaleDownMemoryThreshold        float64            `yaml:"scale_down_memory_threshold" json:"scale_down_memory_threshold"`
	PollingInterval                 time.Duration      `yaml:"polling_interval" json:"polling_interval"`
	CooldownPeriod                  time.Duration      `yaml:"cooldown_period" json:"cooldown_period"`
	ScaleDownStabilizationWindow    time.Duration      `yaml:"scale_down_stabilization_window" json:"scale_down_stabilization_window"`
	NotReadyTimeout                 time.Duration      `yaml:"not_ready_timeout" json:"not_ready_timeout"`
	JoinReadyTimeout                time.Duration      `yaml:"join_ready_timeout" json:"join_ready_timeout"`
	ConsolidationHostMaxUtilization float64            `yaml:"consolidation_host_max_utilization" json:"consolidation_host_max_utilization"`
	MaxJoinRetries                  int                `yaml:"max_join_retries" json:"max_join_retries"`
}

// ProxmoxConfig configures Proxmox VE cluster access and LXC template defaults.
type ProxmoxConfig struct {
	Endpoints        []string       `yaml:"endpoints" json:"endpoints"`
	TokenID          string         `yaml:"token_id" json:"token_id"`
	TokenSecret      string         `yaml:"token_secret" json:"-"`
	AllowedNodes     []string       `yaml:"allowed_nodes" json:"allowed_nodes"`
	InsecureTLS      bool           `yaml:"insecure_tls" json:"insecure_tls"`
	TemplateVMID     int            `yaml:"template_vmid" json:"template_vmid"`
	TemplateVMIDs    map[string]int `yaml:"template_vmids" json:"template_vmids,omitempty"`
	ManagedTag       string         `yaml:"managed_tag" json:"managed_tag"`
	VMIDRangeStart   int            `yaml:"vmid_range_start" json:"vmid_range_start"`
	VMIDRangeEnd     int            `yaml:"vmid_range_end" json:"vmid_range_end"`
	WorkerNamePrefix string         `yaml:"worker_name_prefix" json:"worker_name_prefix"`
	NetworkBridge    string         `yaml:"network_bridge" json:"network_bridge"`
	Storage          string         `yaml:"storage" json:"storage"`
	Cores            int            `yaml:"cores" json:"cores"`
	MemoryMB         int            `yaml:"memory_mb" json:"memory_mb"`
	DiskGB           int            `yaml:"disk_gb" json:"disk_gb"`
}

// KubernetesConfig configures Kubernetes cluster access and node management labels.
type KubernetesConfig struct {
	KubeconfigPath    string        `yaml:"kubeconfig_path" json:"kubeconfig_path"`
	APIServerEndpoint string        `yaml:"api_server_endpoint" json:"api_server_endpoint"`
	ManagedLabelKey   string        `yaml:"managed_label_key" json:"managed_label_key"`
	ManagedLabelValue string        `yaml:"managed_label_value" json:"managed_label_value"`
	DrainTimeout      time.Duration `yaml:"drain_timeout" json:"drain_timeout"`
}

// PrometheusConfig configures the Prometheus endpoint for PromQL queries.
type PrometheusConfig struct {
	URL             string        `yaml:"url" json:"url"`
	Timeout         time.Duration `yaml:"timeout" json:"timeout"`
	CPUQuery        string        `yaml:"cpu_query" json:"cpu_query"`
	MemoryQuery     string        `yaml:"memory_query" json:"memory_query"`
	NodeCPUQuery    string        `yaml:"node_cpu_query" json:"node_cpu_query"`
	NodeMemoryQuery string        `yaml:"node_memory_query" json:"node_memory_query"`
}

// BootstrapConfig configures the pull-based node bootstrap endpoint.
type BootstrapConfig struct {
	SharedSecret string        `yaml:"shared_secret" json:"-"`
	TokenTTL     time.Duration `yaml:"token_ttl" json:"token_ttl"`
	PendingTTL   time.Duration `yaml:"pending_ttl" json:"pending_ttl"`
}

// DefaultConfig returns a Config populated with safe development defaults.
func DefaultConfig() *Config {
	return &Config{
		Mode: "mock",
		Server: ServerConfig{
			ListenAddr: ":8080",
			StaticDir:  "./web/dist",
		},
		Scaler: ScalerConfig{
			Enabled:                         true,
			Strategy:                        model.StrategyBalanced,
			MinNodes:                        1,
			MaxNodes:                        5,
			ScaleUpCPUThreshold:             75,
			ScaleUpMemoryThreshold:          75,
			ScaleDownCPUThreshold:           30,
			ScaleDownMemoryThreshold:        30,
			PollingInterval:                 10 * time.Second,
			CooldownPeriod:                  120 * time.Second,
			ScaleDownStabilizationWindow:    180 * time.Second,
			NotReadyTimeout:                 90 * time.Second,
			JoinReadyTimeout:                180 * time.Second,
			ConsolidationHostMaxUtilization: 80,
			MaxJoinRetries:                  2,
		},
		Proxmox: ProxmoxConfig{
			InsecureTLS:      true,
			TemplateVMID:     9000,
			ManagedTag:       "kumox-managed",
			VMIDRangeStart:   200,
			VMIDRangeEnd:     299,
			WorkerNamePrefix: "k8s-worker",
			NetworkBridge:    "vmbr0",
			Storage:          "local-lvm",
			Cores:            2,
			MemoryMB:         2048,
			DiskGB:           20,
		},
		Kubernetes: KubernetesConfig{
			APIServerEndpoint: "192.168.31.10:6443",
			ManagedLabelKey:   "kumox.io/managed",
			ManagedLabelValue: "true",
			DrainTimeout:      2 * time.Minute,
		},
		Prometheus: PrometheusConfig{
			URL:             "http://192.168.31.10:9090",
			Timeout:         5 * time.Second,
			CPUQuery:        `100 - (avg(rate(node_cpu_seconds_total{mode="idle"}[2m])) * 100)`,
			MemoryQuery:     `(1 - avg(node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100`,
			NodeCPUQuery:    `100 - (avg by (instance, node, nodename) (rate(node_cpu_seconds_total{mode="idle"}[2m])) * 100)`,
			NodeMemoryQuery: `(1 - (node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes)) * 100`,
		},
		Bootstrap: BootstrapConfig{
			SharedSecret: "kumox-dev-bootstrap-secret",
			TokenTTL:     5 * time.Minute,
			PendingTTL:   5 * time.Minute,
		},
	}
}

// Load reads a YAML config file overlaid onto DefaultConfig and validates it.
// If path is empty, DefaultConfig is validated and returned directly.
func Load(path string) (*Config, error) {
	cfg := DefaultConfig()
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config %q: %w", path, err)
		}
		if err := yaml.Unmarshal(data, cfg); err != nil {
			return nil, fmt.Errorf("parse config %q: %w", path, err)
		}
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

// Clone returns a copy of Config with independent slices and maps.
func (c *Config) Clone() *Config {
	if c == nil {
		return DefaultConfig()
	}
	cp := *c
	if c.Proxmox.Endpoints != nil {
		cp.Proxmox.Endpoints = append([]string(nil), c.Proxmox.Endpoints...)
	}
	if c.Proxmox.AllowedNodes != nil {
		cp.Proxmox.AllowedNodes = append([]string(nil), c.Proxmox.AllowedNodes...)
	}
	if c.Proxmox.TemplateVMIDs != nil {
		cp.Proxmox.TemplateVMIDs = make(map[string]int, len(c.Proxmox.TemplateVMIDs))
		for k, v := range c.Proxmox.TemplateVMIDs {
			cp.Proxmox.TemplateVMIDs[k] = v
		}
	}
	return &cp
}

// Save validates cfg and atomically writes it as YAML to path, preserving existing file mode.
func Save(path string, cfg *Config) error {
	if path == "" {
		return errors.New("config path must not be empty")
	}
	if cfg == nil {
		return errors.New("config must not be nil")
	}
	if err := cfg.Validate(); err != nil {
		return err
	}

	data, err := yaml.Marshal(cfg)
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}

	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".kumox-config-*.yaml")
	if err != nil {
		return fmt.Errorf("create temp config file: %w", err)
	}
	tmpPath := tmp.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp config file: %w", err)
	}
	if err := tmp.Chmod(mode); err != nil {
		// Best-effort on platforms where Chmod on temp file may be unsupported.
		_ = err
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp config file: %w", err)
	}

	if err := os.Rename(tmpPath, path); err != nil {
		// Fallback for Windows when replacing an existing target file.
		if writeErr := os.WriteFile(path, data, mode); writeErr != nil {
			return fmt.Errorf("replace config %q: %w", path, err)
		}
		return nil
	}
	cleanupTmp = false
	return nil
}

// Validate verifies that configuration values are consistent and within bounds.
func (c *Config) Validate() error {
	if c.Mode != "mock" && c.Mode != "live" {
		return fmt.Errorf("invalid mode %q: must be \"mock\" or \"live\"", c.Mode)
	}
	if c.Server.ListenAddr == "" {
		return errors.New("server.listen_addr must not be empty")
	}
	if err := c.Scaler.Validate(); err != nil {
		return err
	}
	if c.Proxmox.TemplateVMID <= 0 {
		return errors.New("proxmox.template_vmid must be > 0")
	}
	if c.Proxmox.VMIDRangeStart <= 0 || c.Proxmox.VMIDRangeEnd < c.Proxmox.VMIDRangeStart {
		return errors.New("proxmox vmid range is invalid")
	}
	if c.Proxmox.WorkerNamePrefix == "" {
		return errors.New("proxmox.worker_name_prefix must not be empty")
	}
	if c.Proxmox.NetworkBridge == "" {
		return errors.New("proxmox.network_bridge must not be empty")
	}
	if c.Proxmox.Storage == "" {
		return errors.New("proxmox.storage must not be empty")
	}
	if c.Proxmox.Cores <= 0 {
		return errors.New("proxmox.cores must be > 0")
	}
	if c.Proxmox.MemoryMB < 256 {
		return errors.New("proxmox.memory_mb must be >= 256")
	}
	if c.Proxmox.DiskGB <= 0 {
		return errors.New("proxmox.disk_gb must be > 0")
	}
	if c.Mode == "live" {
		if len(c.Proxmox.Endpoints) == 0 {
			return errors.New("proxmox.endpoints must not be empty in live mode")
		}
		if c.Proxmox.TokenID == "" || c.Proxmox.TokenSecret == "" {
			return errors.New("proxmox.token_id and proxmox.token_secret must not be empty in live mode")
		}
		if c.Kubernetes.APIServerEndpoint == "" {
			return errors.New("kubernetes.api_server_endpoint must not be empty in live mode")
		}
		if c.Kubernetes.DrainTimeout <= 0 {
			return errors.New("kubernetes.drain_timeout must be positive in live mode")
		}
		if c.Prometheus.URL == "" {
			return errors.New("prometheus.url must not be empty in live mode")
		}
	}
	if c.Bootstrap.TokenTTL <= 0 || c.Bootstrap.PendingTTL <= 0 {
		return errors.New("bootstrap TTL durations must be positive")
	}
	return nil
}

// Validate checks ScalerConfig bounds and invariants.
func (s ScalerConfig) Validate() error {
	if s.Strategy != model.StrategyBalanced && s.Strategy != model.StrategyConsolidation {
		return fmt.Errorf("invalid scaler.strategy %q", s.Strategy)
	}
	if s.MinNodes < 0 {
		return errors.New("scaler.min_nodes must be >= 0")
	}
	if s.MaxNodes < s.MinNodes {
		return errors.New("scaler.max_nodes must be >= scaler.min_nodes")
	}
	if err := validatePercent("scale_up_cpu_threshold", s.ScaleUpCPUThreshold); err != nil {
		return err
	}
	if err := validatePercent("scale_up_memory_threshold", s.ScaleUpMemoryThreshold); err != nil {
		return err
	}
	if err := validatePercent("scale_down_cpu_threshold", s.ScaleDownCPUThreshold); err != nil {
		return err
	}
	if err := validatePercent("scale_down_memory_threshold", s.ScaleDownMemoryThreshold); err != nil {
		return err
	}
	if err := validatePercent("consolidation_host_max_utilization", s.ConsolidationHostMaxUtilization); err != nil {
		return err
	}
	if s.ScaleDownCPUThreshold >= s.ScaleUpCPUThreshold {
		return errors.New("scale_down_cpu_threshold must be < scale_up_cpu_threshold")
	}
	if s.ScaleDownMemoryThreshold >= s.ScaleUpMemoryThreshold {
		return errors.New("scale_down_memory_threshold must be < scale_up_memory_threshold")
	}
	if s.PollingInterval <= 0 || s.CooldownPeriod <= 0 || s.ScaleDownStabilizationWindow <= 0 ||
		s.NotReadyTimeout <= 0 || s.JoinReadyTimeout <= 0 {
		return errors.New("scaler durations must be positive")
	}
	if s.MaxJoinRetries < 0 {
		return errors.New("scaler.max_join_retries must be >= 0")
	}
	return nil
}

func validatePercent(name string, v float64) error {
	if v < 0 || v > 100 {
		return fmt.Errorf("scaler.%s (%v) must be between 0 and 100", name, v)
	}
	return nil
}
