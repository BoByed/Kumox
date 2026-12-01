# Kumox — Kubernetes + Proxmox LXC Custom Autoscaler

Custom node autoscaler controller for a `kubeadm`-based Kubernetes cluster running on Proxmox VE LXC containers, integrated with OPNsense DHCP networking, Prometheus telemetry, and pull-based node bootstrapping.

---

## 1. Project Structure

```text
Kumox/
├── cmd/kumox/                # Main entrypoint (Controller Loop + HTTP/SSE Server + -check)
├── configs/
│   └── kumox.example.yaml    # Example configuration (copy to kumox.yaml for live use)
├── internal/
│   ├── api/                  # REST API, SSE stream, and pull-based bootstrap endpoint
│   ├── bootstrap/            # Single-use, short-lived pending node bootstrap registry
│   ├── config/               # Config structs, DefaultConfig, and validation
│   ├── k8s/                  # Kubernetes client (client-go v0.31.14 live & mock)
│   ├── metrics/              # Prometheus PromQL client (live & mock)
│   ├── model/                # Shared domain models and API DTOs
│   ├── proxmox/              # Proxmox VE REST API client (failover live & mock)
│   └── scaler/               # Core control loop, Balanced/Consolidation strategies, stability & EventHub
├── scripts/lxc-template/     # Pull-based bootstrap script, systemd unit, and LXC template guide
└── web/                      # Web dashboard (Svelte 5 + Vite + TypeScript + Tailwind CSS)
```

---

## 2. CLI Options

Defined in [cmd/kumox/main.go](cmd/kumox/main.go):

| Flag | Default | Description |
| :--- | :--- | :--- |
| **`-config <path>`** | `""` *(auto-detect)* | Path to the YAML configuration file |
| **`-check`** | `false` | Run a **read-only preflight connectivity check** against Proxmox, Kubernetes, and Prometheus, then exit |
| **`-log-format <fmt>`** | `pretty` | Terminal log format: `pretty` (clean aligned + auto ANSI colors), `text` (logfmt), or `json` |
| **`-log-level <lvl>`** | `info` | Minimum log level: `debug`, `info`, `warn`, or `error` |

### Usage Examples

**Windows (`bin\kumox.exe`):**
```powershell
# Run using auto-detected configs\kumox.yaml (or DefaultConfig if absent)
.\bin\kumox.exe

# Run with an explicit config file
.\bin\kumox.exe -config .\configs\kumox.yaml

# Run read-only preflight connectivity check
.\bin\kumox.exe -config .\configs\kumox.yaml -check

# Run directly with Go without building a binary
go run .\cmd\kumox -config .\configs\kumox.yaml
```

**Linux (`kumox-linux`, e.g., inside an Ubuntu/Debian CT):**
```bash
./kumox-linux -config ./configs/kumox.yaml -check
./kumox-linux -config ./configs/kumox.yaml
```

---

## 3. Configuration & Path Resolution

### Config File Lookup Order (`kumox.yaml`)
1. If `-config <path>` is provided, Kumox loads that exact file.
2. Otherwise, Kumox checks for `configs/kumox.yaml` relative to the current working directory.
3. If no file is found, Kumox falls back to `DefaultConfig()` in [internal/config/config.go](internal/config/config.go) (`mode: mock`).

> Template config: [configs/kumox.example.yaml](configs/kumox.example.yaml) (copy to `configs/kumox.yaml` for local/live settings).

### Kubernetes `kubeconfig` Lookup Order
In `mode: live` ([internal/k8s/live.go](internal/k8s/live.go)), credentials are resolved in this order:
1. `kubernetes.kubeconfig_path` in `kumox.yaml`
2. `KUBECONFIG` environment variable
3. In-cluster `ServiceAccount` (`rest.InClusterConfig()`)
4. `~/.kube/config`

### Recommended Linux CT Deployment Layout (`/opt/kumox`)
```text
/opt/kumox/
├── kumox-linux      # Single binary with embedded Svelte UI (web/dist)
└── configs/
    ├── kumox.yaml
    └── kubernetes-admin.conf
```

> **Note on static UI & relative paths:** The compiled binary (`kumox.exe` / `kumox-linux`) embeds `web/dist/` automatically via `embed.FS`, so copying `web/dist/` is optional (if `server.static_dir/index.html` exists on disk, it overrides the embedded UI). Relative paths such as `kubernetes.kubeconfig_path` are resolved against the process working directory: either `cd /opt/kumox` before launching `./kumox-linux -config ./configs/kumox.yaml`, or use absolute paths in `kumox.yaml` (e.g., `/opt/kumox/configs/kubernetes-admin.conf`), especially when running under `systemd`.

---

## 4. Default Configuration Reference

Values from `DefaultConfig()` in [internal/config/config.go](internal/config/config.go) (fields in YAML override only the specified keys):

| Section | Key | Default | Notes |
| :--- | :--- | :--- | :--- |
| **Top-level** | `mode` | `mock` | `mock` (in-memory simulation) or `live` (real cluster) |
| **server** | `listen_addr` | `:8080` | HTTP / Dashboard / SSE / Bootstrap API listen address |
| | `static_dir` | `./web/dist` | Directory containing built Svelte static assets |
| **scaler** | `enabled` | `true` | Enable/pause automatic scaling (`false` recommended for read-only testing) |
| | `strategy` | `balanced` | `balanced` or `consolidation` |
| | `min_nodes` / `max_nodes` | `1` / `5` | Worker node bounds (`0 <= min <= max`) |
| | `scale_up_cpu_threshold` / `memory` | `75` / `75` (%) | Scale-out triggers (must be `>` scale-down thresholds) |
| | `scale_down_cpu_threshold` / `memory` | `30` / `30` (%) | Scale-in triggers |
| | `polling_interval` | `10s` | Telemetry polling and evaluation interval |
| | `cooldown_period` | `120s` | Minimum wait after each scaling action |
| | `scale_down_stabilization_window` | `180s` | Continuous low-load duration required before scale-in |
| | `not_ready_timeout` | `90s` | `NotReady` duration before auto-healing a managed worker |
| | `join_ready_timeout` | `180s` | Max wait for a newly cloned LXC worker to become `Ready` |
| | `consolidation_host_max_utilization` | `80` (%) | Per-host utilization cap for `consolidation` strategy |
| | `max_join_retries` | `2` | Retries on clone/bootstrap failure before aborting |
| **proxmox** | `endpoints` | `[]` | **Required in `live` mode** (ordered list for API failover) |
| | `token_id` / `token_secret` | `""` | **Required in `live` mode** (`user@realm!tokenid`) |
| | `allowed_nodes` | `[]` | Empty allows all online Proxmox cluster nodes |
| | `insecure_tls` | `true` | Skip TLS verification for self-signed Proxmox certs |
| | `template_vmid` | `9000` | Default LXC template VMID |
| | `template_vmids` | `{}` | Optional per-host template VMID override (e.g., `pve-1: 9000`) |
| | `managed_tag` | `kumox-managed` | Proxmox tag applied to Kumox-managed LXCs |
| | `vmid_range_start` / `end` | `200` / `299` | Inclusive VMID allocation range |
| | `worker_name_prefix` | `k8s-worker` | Hostname prefix (`<prefix>-<vmid>`) |
| | `network_bridge` | `vmbr0` | Network bridge for OPNsense DHCP |
| | `storage` | `local-lvm` | Target Proxmox storage for cloned LXCs |
| | `cores` / `memory_mb` / `disk_gb` | `2` / `2048` / `20` | Worker LXC compute/storage sizing |
| **kubernetes** | `kubeconfig_path` | `""` | Path to kubeconfig (empty uses env / in-cluster / `~/.kube/config`) |
| | `api_server_endpoint` | `192.168.31.10:6443` | Control-plane `host:port` returned to joining nodes |
| | `managed_label_key` / `value` | `kumox.io/managed` / `true` | Node label identifying Kumox-managed workers |
| | `drain_timeout` | `2m` | Max wait for pod eviction during safe drain |
| **prometheus** | `url` | `http://192.168.31.10:9090` | Prometheus HTTP API base URL |
| | `timeout` | `5s` | HTTP timeout per PromQL query |
| | `cpu_query` / `memory_query` | `node_exporter` PromQL | Customizable cluster average PromQL queries |
| | `node_cpu_query` / `node_memory_query` | `node_exporter` per-node PromQL | Customizable per-node PromQL queries |
| **bootstrap** | `shared_secret` | `kumox-dev-bootstrap-secret` | Must match `BOOTSTRAP_SECRET` inside the LXC template |
| | `token_ttl` / `pending_ttl` | `5m` / `5m` | Lifetime of issued `kubeadm` tokens and pending authorizations |

---

## 5. Building, Testing, and Development

### Full Build (`go generate` + `go build`)
> On a fresh checkout, run `npm install` inside `web/` once before running `go generate ./...`.

**Linux / macOS:**
```bash
# Builds web/dist via //go:generate and compiles the binary
go generate ./... && go build -o bin/kumox ./cmd/kumox
```

**Windows (PowerShell):**
```powershell
cd e:\Wok\Y4T1\Project\Kumox

# Run all unit tests
go test -v ./...

# Build web/dist + Windows binary (.exe)
go generate ./...; go build -o bin\kumox.exe .\cmd\kumox

# Build web/dist + cross-compile Linux (amd64) binary for Ubuntu/Debian CT
go generate ./...
$env:GOOS="linux"; $env:GOARCH="amd64"
go build -o bin\kumox-linux .\cmd\kumox
Remove-Item Env:GOOS, Env:GOARCH
```

### Svelte 5 Frontend
```powershell
cd e:\Wok\Y4T1\Project\Kumox\web
npm install
npm run check
npm run build
```

### Development Mode (Mock Mode + Vite HMR)
```powershell
# Terminal 1: Backend API & Controller (http://localhost:8080)
cd e:\Wok\Y4T1\Project\Kumox
go run ./cmd/kumox

# Terminal 2: Svelte Vite Dev Server (http://localhost:5173, proxies /api -> :8080)
cd e:\Wok\Y4T1\Project\Kumox\web
npm run dev
```

---

## 6. Related Documentation

- Proxmox LXC Template & Pull-based Bootstrap Setup: [scripts/lxc-template/README.md](scripts/lxc-template/README.md)
- Example Configuration File: [configs/kumox.example.yaml](configs/kumox.example.yaml)
