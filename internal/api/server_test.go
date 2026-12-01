package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"kumox/internal/bootstrap"
	"kumox/internal/config"
	"kumox/internal/k8s"
	"kumox/internal/metrics"
	"kumox/internal/model"
	"kumox/internal/proxmox"
	"kumox/internal/scaler"
)

func newTestServer(t *testing.T, appCtx context.Context) (*Server, *bootstrap.Registry, *scaler.Controller) {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Bootstrap.SharedSecret = "test-bootstrap-secret"
	cfg.Kubernetes.APIServerEndpoint = "192.168.31.187:6443"

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	k8sClient := k8s.NewMockClient()
	pveClient := proxmox.NewMockClient()
	metricsClient := metrics.NewMockClient()
	reg := bootstrap.NewRegistry(cfg.Bootstrap.SharedSecret, cfg.Bootstrap.PendingTTL)
	hub := scaler.NewEventHub()
	ctrl := scaler.NewController(logger, cfg, k8sClient, pveClient, metricsClient, reg, hub)
	srv := NewServer(appCtx, logger, cfg, ctrl, hub, reg, k8sClient)
	return srv, reg, ctrl
}

func TestManualScaleOutReturnsAcceptedAndCompletesAsync(t *testing.T) {
	appCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv, _, ctrl := newTestServer(t, appCtx)

	reqCtx, reqCancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodPost, "/api/scale/out", nil).WithContext(reqCtx)
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)

	// Cancel the HTTP request context immediately after response to verify async goroutine is decoupled.
	reqCancel()

	if rec.Code != http.StatusAccepted {
		t.Fatalf("expected 202 Accepted, got %d: %s", rec.Code, rec.Body.String())
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := ctrl.Snapshot()
		if !snap.ScalingInProgress && len(snap.Workers) == 3 {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	snap := ctrl.Snapshot()
	t.Fatalf("expected async scale-out to add 3rd worker; got workers=%d scaling_in_progress=%v", len(snap.Workers), snap.ScalingInProgress)
}

func TestBootstrapEndpointAuthPendingAndSuccess(t *testing.T) {
	srv, reg, _ := newTestServer(t, context.Background())

	// 1. Invalid secret -> 401
	req1 := httptest.NewRequest(http.MethodPost, "/api/internal/bootstrap", bytes.NewBufferString(`{"hostname":"k8s-worker-203"}`))
	req1.Header.Set("X-Bootstrap-Secret", "wrong")
	rec1 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for bad secret, got %d", rec1.Code)
	}

	// 2. Unregistered hostname -> 403
	req2 := httptest.NewRequest(http.MethodPost, "/api/internal/bootstrap", bytes.NewBufferString(`{"hostname":"k8s-worker-999"}`))
	req2.Header.Set("X-Bootstrap-Secret", "test-bootstrap-secret")
	rec2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unregistered hostname, got %d", rec2.Code)
	}

	// 3. Valid pending hostname -> 200 (one-time)
	reg.RegisterPending("k8s-worker-203", 203, "pve-k8s-1")
	req3 := httptest.NewRequest(http.MethodPost, "/api/internal/bootstrap", bytes.NewBufferString(`{"hostname":"k8s-worker-203"}`))
	req3.Header.Set("X-Bootstrap-Secret", "test-bootstrap-secret")
	rec3 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 for valid pending node, got %d: %s", rec3.Code, rec3.Body.String())
	}

	var resp BootstrapResponse
	if err := json.Unmarshal(rec3.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode bootstrap response: %v", err)
	}
	if resp.APIServer != "192.168.31.187:6443" || resp.Token == "" || resp.CACertHash == "" {
		t.Fatalf("unexpected bootstrap response: %+v", resp)
	}
}

func TestEmbeddedStaticServing(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Server.StaticDir = t.TempDir() // Empty dir so embedded UI must be used

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	k8sClient := k8s.NewMockClient()
	pveClient := proxmox.NewMockClient()
	metricsClient := metrics.NewMockClient()
	reg := bootstrap.NewRegistry(cfg.Bootstrap.SharedSecret, cfg.Bootstrap.PendingTTL)
	hub := scaler.NewEventHub()
	ctrl := scaler.NewController(logger, cfg, k8sClient, pveClient, metricsClient, reg, hub)
	srv := NewServer(context.Background(), logger, cfg, ctrl, hub, reg, k8sClient)

	srv.SetEmbeddedWeb(fstest.MapFS{
		"index.html":    {Data: []byte("<html><body>Kumox Embedded UI</body></html>")},
		"assets/app.js": {Data: []byte("console.log('kumox');")},
	})

	// 1. Root serves index.html
	recRoot := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recRoot, httptest.NewRequest(http.MethodGet, "/", nil))
	if recRoot.Code != http.StatusOK || !strings.Contains(recRoot.Body.String(), "Kumox Embedded UI") {
		t.Fatalf("expected embedded index.html on /, got %d: %s", recRoot.Code, recRoot.Body.String())
	}

	// 2. Asset serves exact file
	recAsset := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAsset, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if recAsset.Code != http.StatusOK || !strings.Contains(recAsset.Body.String(), "console.log('kumox')") {
		t.Fatalf("expected embedded asset on /assets/app.js, got %d: %s", recAsset.Code, recAsset.Body.String())
	}

	// 3. Unknown non-API route falls back to index.html (SPA routing)
	recSPA := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recSPA, httptest.NewRequest(http.MethodGet, "/some/spa/route", nil))
	if recSPA.Code != http.StatusOK || !strings.Contains(recSPA.Body.String(), "Kumox Embedded UI") {
		t.Fatalf("expected SPA fallback index.html, got %d: %s", recSPA.Code, recSPA.Body.String())
	}

	// 4. Unknown /api/ route returns 404
	recAPI := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recAPI, httptest.NewRequest(http.MethodGet, "/api/nonexistent", nil))
	if recAPI.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown /api/ route, got %d", recAPI.Code)
	}
}

func TestGetAndPatchConfigEndpoint(t *testing.T) {
	srv, _, _ := newTestServer(t, context.Background())

	recGet := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGet, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	if recGet.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /api/config, got %d", recGet.Code)
	}
	if strings.Contains(recGet.Body.String(), "test-bootstrap-secret") {
		t.Fatal("GET /api/config must never expose secrets")
	}

	var cfgResp model.EditableConfigResponse
	if err := json.Unmarshal(recGet.Body.Bytes(), &cfgResp); err != nil {
		t.Fatalf("decode GET /api/config: %v", err)
	}
	if cfgResp.Persisted || cfgResp.Scaler.PollingIntervalSec != 10 || cfgResp.Proxmox.TemplateVMID != 9000 {
		t.Fatalf("unexpected GET /api/config payload: %+v", cfgResp)
	}

	// Valid PATCH updates both scaler & proxmox worker fields
	patchBody := `{"max_nodes":6,"polling_interval_sec":20,"cores":4,"memory_mb":4096}`
	reqPatch := httptest.NewRequest(http.MethodPatch, "/api/config", bytes.NewBufferString(patchBody))
	recPatch := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recPatch, reqPatch)
	if recPatch.Code != http.StatusOK {
		t.Fatalf("expected 200 on valid PATCH /api/config, got %d: %s", recPatch.Code, recPatch.Body.String())
	}

	recGet2 := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recGet2, httptest.NewRequest(http.MethodGet, "/api/config", nil))
	var updated model.EditableConfigResponse
	if err := json.Unmarshal(recGet2.Body.Bytes(), &updated); err != nil {
		t.Fatalf("decode updated GET /api/config: %v", err)
	}
	if updated.Scaler.MaxNodes != 6 || updated.Scaler.PollingIntervalSec != 20 || updated.Proxmox.Cores != 4 || updated.Proxmox.MemoryMB != 4096 {
		t.Fatalf("expected updated config values, got %+v", updated)
	}

	// Invalid PATCH returns 400
	reqBad := httptest.NewRequest(http.MethodPatch, "/api/config", bytes.NewBufferString(`{"scale_down_cpu_threshold":95}`))
	recBad := httptest.NewRecorder()
	srv.Handler().ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on invalid PATCH /api/config, got %d", recBad.Code)
	}
}
