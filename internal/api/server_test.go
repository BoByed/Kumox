package api

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"kumox/internal/bootstrap"
	"kumox/internal/config"
	"kumox/internal/k8s"
	"kumox/internal/metrics"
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
