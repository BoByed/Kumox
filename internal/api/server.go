package api

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"kumox/internal/bootstrap"
	"kumox/internal/config"
	"kumox/internal/k8s"
	"kumox/internal/model"
	"kumox/internal/scaler"
)

// Server exposes REST, SSE, and pull-based bootstrap HTTP endpoints for Kumox.
type Server struct {
	appCtx      context.Context
	logger      *slog.Logger
	cfg         *config.Config
	controller  *scaler.Controller
	events      *scaler.EventHub
	bootstrap   *bootstrap.Registry
	k8s         k8s.Client
	embeddedWeb fs.FS
	httpServer  *http.Server
}

// BootstrapRequest is sent by newly booted LXC nodes requesting join credentials.
type BootstrapRequest struct {
	Hostname string `json:"hostname"`
}

// BootstrapResponse provides kubeadm join parameters for an authorized LXC node.
type BootstrapResponse struct {
	APIServer  string `json:"apiserver"`
	Token      string `json:"token"`
	CACertHash string `json:"ca_cert_hash"`
}

// NewServer builds the HTTP router and server instance.
func NewServer(
	appCtx context.Context,
	logger *slog.Logger,
	cfg *config.Config,
	controller *scaler.Controller,
	events *scaler.EventHub,
	bootstrapReg *bootstrap.Registry,
	k8sClient k8s.Client,
) *Server {
	if appCtx == nil {
		appCtx = context.Background()
	}
	if logger == nil {
		logger = slog.Default()
	}

	s := &Server{
		appCtx:     appCtx,
		logger:     logger.With("component", "api"),
		cfg:        cfg,
		controller: controller,
		events:     events,
		bootstrap:  bootstrapReg,
		k8s:        k8sClient,
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/state", s.handleGetState)
	mux.HandleFunc("GET /api/events", s.handleGetEvents)
	mux.HandleFunc("GET /api/events/stream", s.handleEventStream)
	mux.HandleFunc("GET /api/config", s.handleGetConfig)
	mux.HandleFunc("PATCH /api/config", s.handlePatchConfig)
	mux.HandleFunc("POST /api/scale/out", s.handleManualScaleOut)
	mux.HandleFunc("POST /api/scale/in", s.handleManualScaleIn)
	mux.HandleFunc("POST /api/internal/bootstrap", s.handleBootstrap)
	mux.Handle("/", s.handleStaticOrFallback())

	s.httpServer = &http.Server{
		Addr:              cfg.Server.ListenAddr,
		Handler:           corsMiddleware(mux),
		ReadHeaderTimeout: 10 * time.Second,
	}
	return s
}

// Handler returns the configured HTTP handler (useful for tests).
func (s *Server) Handler() http.Handler {
	return s.httpServer.Handler
}

// HTTPServer returns the underlying *http.Server for lifecycle management.
func (s *Server) HTTPServer() *http.Server {
	return s.httpServer
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"mode":   s.cfg.Mode,
		"time":   time.Now().UTC(),
	})
}

func (s *Server) handleGetState(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.controller.Snapshot())
}

func (s *Server) handleGetEvents(w http.ResponseWriter, _ *http.Request) {
	events := s.events.Recent(100)
	if events == nil {
		events = []model.ScalingEvent{}
	}
	writeJSON(w, http.StatusOK, events)
}

func (s *Server) handleEventStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	sub := s.events.Subscribe()
	defer s.events.Unsubscribe(sub)

	if err := writeSSE(w, "state", s.controller.Snapshot()); err != nil {
		return
	}
	flusher.Flush()

	tickInterval := s.controller.GetScalerConfig().PollingInterval
	if tickInterval > 5*time.Second {
		tickInterval = 5 * time.Second
	}
	ticker := time.NewTicker(tickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, open := <-sub:
			if !open {
				return
			}
			if err := writeSSE(w, "event", ev); err != nil {
				return
			}
			if err := writeSSE(w, "state", s.controller.Snapshot()); err != nil {
				return
			}
			flusher.Flush()
		case <-ticker.C:
			if err := writeSSE(w, "state", s.controller.Snapshot()); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func (s *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.controller.GetEditableConfig())
}

func (s *Server) handlePatchConfig(w http.ResponseWriter, r *http.Request) {
	var req model.RuntimeConfigUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	if err := s.controller.UpdateRuntimeConfig(req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, s.controller.Snapshot())
}

func (s *Server) handleManualScaleOut(w http.ResponseWriter, _ *http.Request) {
	if err := s.controller.StartManualScaleOut(s.appCtx); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, s.controller.Snapshot())
}

func (s *Server) handleManualScaleIn(w http.ResponseWriter, _ *http.Request) {
	if err := s.controller.StartManualScaleIn(s.appCtx); err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	writeJSON(w, http.StatusAccepted, s.controller.Snapshot())
}

func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	blog := s.logger.With("component", "bootstrap")
	secret := r.Header.Get("X-Bootstrap-Secret")
	if !s.bootstrap.VerifySecret(secret) {
		blog.Warn("Bootstrap request rejected: invalid secret", "remote", r.RemoteAddr)
		s.events.Publish(model.ScalingEvent{
			Type:    model.EventError,
			Message: fmt.Sprintf("Bootstrap request from %s rejected: invalid secret", r.RemoteAddr),
		})
		writeError(w, http.StatusUnauthorized, "invalid bootstrap secret")
		return
	}

	var req BootstrapRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		blog.Warn("Bootstrap request rejected: invalid JSON", "remote", r.RemoteAddr, "err", err)
		writeError(w, http.StatusBadRequest, "invalid JSON payload")
		return
	}
	hostname := strings.TrimSpace(req.Hostname)
	if hostname == "" {
		blog.Warn("Bootstrap request rejected: missing hostname", "remote", r.RemoteAddr)
		writeError(w, http.StatusBadRequest, "hostname is required")
		return
	}

	entry, ok := s.bootstrap.ConsumePending(hostname)
	if !ok {
		blog.Warn("Bootstrap request rejected: unauthorized or expired", "node", hostname, "remote", r.RemoteAddr)
		s.events.Publish(model.ScalingEvent{
			Type:     model.EventError,
			NodeName: hostname,
			Message:  fmt.Sprintf("Bootstrap request for %s from %s rejected: not authorized or expired", hostname, r.RemoteAddr),
		})
		writeError(w, http.StatusForbidden, "hostname is not authorized or pending registration expired")
		return
	}

	token, err := s.k8s.CreateBootstrapToken(r.Context(), s.cfg.Bootstrap.TokenTTL)
	if err != nil {
		blog.Error("Bootstrap token creation failed", "node", hostname, "err", err)
		s.events.Publish(model.ScalingEvent{
			Type:     model.EventError,
			NodeName: entry.Hostname,
			HostName: entry.Host,
			VMID:     entry.VMID,
			Message:  fmt.Sprintf("Failed to create bootstrap token for %s: %v", entry.Hostname, err),
		})
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to create bootstrap token: %v", err))
		return
	}
	caHash, err := s.k8s.GetCACertHash(r.Context())
	if err != nil {
		blog.Error("Bootstrap CA cert hash resolution failed", "node", hostname, "err", err)
		s.events.Publish(model.ScalingEvent{
			Type:     model.EventError,
			NodeName: entry.Hostname,
			HostName: entry.Host,
			VMID:     entry.VMID,
			Message:  fmt.Sprintf("Failed to resolve CA cert hash for %s: %v", entry.Hostname, err),
		})
		writeError(w, http.StatusInternalServerError, fmt.Sprintf("failed to resolve CA cert hash: %v", err))
		return
	}

	blog.Info("Issued one-time bootstrap token", "node", entry.Hostname, "vmid", entry.VMID, "host", entry.Host, "remote", r.RemoteAddr)
	s.events.Publish(model.ScalingEvent{
		Type:     model.EventBootstrap,
		NodeName: entry.Hostname,
		HostName: entry.Host,
		VMID:     entry.VMID,
		Message:  fmt.Sprintf("Issued one-time kubeadm bootstrap token for %s (VMID %d)", entry.Hostname, entry.VMID),
	})

	writeJSON(w, http.StatusOK, BootstrapResponse{
		APIServer:  s.cfg.Kubernetes.APIServerEndpoint,
		Token:      token,
		CACertHash: caHash,
	})
}

// SetEmbeddedWeb attaches an embedded frontend filesystem (e.g., web.DistFS())
// used when no static_dir build exists on disk.
func (s *Server) SetEmbeddedWeb(fsys fs.FS) {
	s.embeddedWeb = fsys
}

func (s *Server) handleStaticOrFallback() http.Handler {
	staticDir := s.cfg.Server.StaticDir
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeError(w, http.StatusNotFound, "API endpoint not found")
			return
		}

		// 1. Disk override when static_dir/index.html is present
		indexPath := filepath.Join(staticDir, "index.html")
		if info, err := os.Stat(indexPath); err == nil && !info.IsDir() {
			cleanRel := filepath.Clean(strings.TrimPrefix(r.URL.Path, "/"))
			target := filepath.Join(staticDir, cleanRel)
			if relInfo, err := os.Stat(target); err == nil && !relInfo.IsDir() {
				http.ServeFile(w, r, target)
				return
			}
			http.ServeFile(w, r, indexPath)
			return
		}

		// 2. Embedded frontend fallback
		if s.embeddedWeb != nil {
			if _, err := fs.Stat(s.embeddedWeb, "index.html"); err == nil {
				relPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
				if relPath != "" && relPath != "index.html" {
					if info, err := fs.Stat(s.embeddedWeb, relPath); err == nil && !info.IsDir() {
						http.FileServer(http.FS(s.embeddedWeb)).ServeHTTP(w, r)
						return
					}
				}
				indexData, err := fs.ReadFile(s.embeddedWeb, "index.html")
				if err == nil {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write(indexData)
					return
				}
			}
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"service": "kumox-controller",
			"mode":    s.cfg.Mode,
			"message": "Frontend static build not found; run Svelte Vite dev server on http://localhost:5173 or build web/dist.",
		})
	})
}

func corsMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "http://localhost:5173" || origin == "http://127.0.0.1:5173" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PATCH, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, X-Bootstrap-Secret")
		}
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func writeSSE(w http.ResponseWriter, eventName string, payload any) error {
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, data)
	return err
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}
