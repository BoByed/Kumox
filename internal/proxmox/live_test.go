package proxmox

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"kumox/internal/config"
)

func TestLiveClientFailoverAndAuthHeader(t *testing.T) {
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}))
	defer badSrv.Close()

	var authHeader string
	goodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		authHeader = r.Header.Get("Authorization")
		switch r.URL.Path + "?" + r.URL.RawQuery {
		case "/cluster/resources?type=node":
			_, _ = w.Write([]byte(`{"data":[
				{"type":"node","node":"pve-k8s-1","status":"online","cpu":0.25,"maxcpu":8,"mem":4294967296,"maxmem":17179869184},
				{"type":"node","node":"pve-k8s-2","status":"online","cpu":0.10,"maxcpu":8,"mem":2147483648,"maxmem":17179869184},
				{"type":"node","node":"pve-other","status":"online","cpu":0.05,"maxcpu":4,"mem":1073741824,"maxmem":8589934592}
			]}`))
		case "/cluster/resources?type=vm":
			_, _ = w.Write([]byte(`{"data":[
				{"type":"lxc","node":"pve-k8s-1","vmid":10001,"template":1,"status":"stopped"},
				{"type":"lxc","node":"pve-k8s-1","vmid":200,"template":0,"status":"running"},
				{"type":"lxc","node":"pve-k8s-2","vmid":201,"template":0,"status":"running"}
			]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer goodSrv.Close()

	client := NewLiveClient(config.ProxmoxConfig{
		Endpoints:    []string{badSrv.URL, goodSrv.URL},
		TokenID:      "Kumox@pam!kumox",
		TokenSecret:  "test-secret-value",
		AllowedNodes: []string{"pve-k8s-1", "pve-k8s-2"},
	})
	client.pollInterval = time.Millisecond

	hosts, err := client.ListHosts(context.Background())
	if err != nil {
		t.Fatalf("ListHosts failed: %v", err)
	}
	if authHeader != "PVEAPIToken=Kumox@pam!kumox=test-secret-value" {
		t.Fatalf("unexpected auth header: %q", authHeader)
	}
	if len(hosts) != 2 {
		t.Fatalf("expected 2 allowed hosts, got %d", len(hosts))
	}
	if hosts[0].Name != "pve-k8s-1" || hosts[0].ActiveLXCCount != 1 {
		t.Fatalf("unexpected host[0]: %+v", hosts[0])
	}

	nextID, err := client.NextAvailableVMID(context.Background(), 200, 205)
	if err != nil {
		t.Fatalf("NextAvailableVMID failed: %v", err)
	}
	if nextID != 202 {
		t.Fatalf("expected next available VMID 202, got %d", nextID)
	}
}

func TestLiveClientCloneMigrateAndDestroy(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	lxcPresent := true
	lxcStatus := "running"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.Path)
		mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/cluster/resources":
			if lxcPresent {
				_, _ = w.Write([]byte(`{"data":[
					{"type":"lxc","node":"pve-k8s-1","vmid":10001,"template":1,"status":"stopped"},
					{"type":"lxc","node":"pve-k8s-2","vmid":202,"template":0,"status":"` + lxcStatus + `"}
				]}`))
			} else {
				_, _ = w.Write([]byte(`{"data":[{"type":"lxc","node":"pve-k8s-1","vmid":10001,"template":1,"status":"stopped"}]}`))
			}
		case r.Method == http.MethodPost && r.URL.Path == "/nodes/pve-k8s-1/lxc/10001/clone":
			_, _ = w.Write([]byte(`{"data":"UPID:pve-k8s-1:clone:1"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/nodes/pve-k8s-1/lxc/202/migrate":
			_, _ = w.Write([]byte(`{"data":"UPID:pve-k8s-1:migrate:2"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/nodes/pve-k8s-2/lxc/202/config":
			_, _ = w.Write([]byte(`{"data":null}`))
		case r.Method == http.MethodPost && r.URL.Path == "/nodes/pve-k8s-2/lxc/202/status/start":
			_, _ = w.Write([]byte(`{"data":"UPID:pve-k8s-2:start:3"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/nodes/pve-k8s-2/lxc/202/status/stop":
			lxcStatus = "stopped"
			_, _ = w.Write([]byte(`{"data":"UPID:pve-k8s-2:stop:4"}`))
		case r.Method == http.MethodDelete && r.URL.Path == "/nodes/pve-k8s-2/lxc/202":
			lxcPresent = false
			_, _ = w.Write([]byte(`{"data":"UPID:pve-k8s-2:delete:5"}`))
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/tasks/") && strings.HasSuffix(r.URL.Path, "/status"):
			_, _ = w.Write([]byte(`{"data":{"status":"stopped","exitstatus":"OK"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewLiveClient(config.ProxmoxConfig{
		Endpoints:   []string{srv.URL},
		TokenID:     "Kumox@pam!kumox",
		TokenSecret: "secret",
		ManagedTag:  "kumox-managed",
	})
	client.pollInterval = time.Millisecond

	err := client.CloneAndStartLXC(context.Background(), CloneOptions{
		Host:         "pve-k8s-2",
		TemplateVMID: 10001,
		NewVMID:      202,
		Hostname:     "k8s-worker-202",
		Bridge:       "vmbr0",
		Storage:      "local-lvm",
		Cores:        2,
		MemoryMB:     2048,
	})
	if err != nil {
		t.Fatalf("CloneAndStartLXC failed: %v", err)
	}

	if err := client.DestroyLXC(context.Background(), "", 202); err != nil {
		t.Fatalf("DestroyLXC failed: %v", err)
	}

	joined := strings.Join(calls, "\n")
	for _, want := range []string{
		"POST /nodes/pve-k8s-1/lxc/10001/clone",
		"POST /nodes/pve-k8s-1/lxc/202/migrate",
		"PUT /nodes/pve-k8s-2/lxc/202/config",
		"POST /nodes/pve-k8s-2/lxc/202/status/start",
		"POST /nodes/pve-k8s-2/lxc/202/status/stop",
		"DELETE /nodes/pve-k8s-2/lxc/202",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("expected call %q in:\n%s", want, joined)
		}
	}
}
