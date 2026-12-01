package config

import (
	"path/filepath"
	"testing"
	"time"
)

func TestSaveAndLoadPreservesSecrets(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "kumox.yaml")

	cfg := DefaultConfig()
	cfg.Mode = "live"
	cfg.Scaler.MaxNodes = 8
	cfg.Scaler.PollingInterval = 15 * time.Second
	cfg.Proxmox.Endpoints = []string{"https://192.168.31.2:8006/api2/json"}
	cfg.Proxmox.TokenID = "Kumox@pam!kumox"
	cfg.Proxmox.TokenSecret = "super-secret-proxmox-token"
	cfg.Proxmox.TemplateVMID = 10001
	cfg.Proxmox.Cores = 4
	cfg.Proxmox.MemoryMB = 4096
	cfg.Bootstrap.SharedSecret = "super-secret-bootstrap-key"

	if err := Save(cfgPath, cfg); err != nil {
		t.Fatalf("Save failed: %v", err)
	}

	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if loaded.Proxmox.TokenSecret != cfg.Proxmox.TokenSecret {
		t.Fatalf("expected TokenSecret preserved, got %q", loaded.Proxmox.TokenSecret)
	}
	if loaded.Bootstrap.SharedSecret != cfg.Bootstrap.SharedSecret {
		t.Fatalf("expected SharedSecret preserved, got %q", loaded.Bootstrap.SharedSecret)
	}
	if loaded.Scaler.MaxNodes != 8 || loaded.Scaler.PollingInterval != 15*time.Second {
		t.Fatalf("unexpected scaler fields after reload: %+v", loaded.Scaler)
	}
	if loaded.Proxmox.TemplateVMID != 10001 || loaded.Proxmox.Cores != 4 || loaded.Proxmox.MemoryMB != 4096 {
		t.Fatalf("unexpected proxmox fields after reload: %+v", loaded.Proxmox)
	}
}
