package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"kumox/internal/api"
	"kumox/internal/bootstrap"
	"kumox/internal/config"
	"kumox/internal/k8s"
	"kumox/internal/logging"
	"kumox/internal/metrics"
	"kumox/internal/proxmox"
	"kumox/internal/scaler"
	"kumox/web"
)

func main() {
	configFlag := flag.String("config", "", "Path to YAML configuration file")
	checkFlag := flag.Bool("check", false, "Run read-only preflight connectivity check and exit")
	logFormatFlag := flag.String("log-format", "pretty", "Log output format: pretty, text, or json")
	logLevelFlag := flag.String("log-level", "info", "Minimum log level: debug, info, warn, or error")
	flag.Parse()

	logger, err := logging.NewLogger(os.Stdout, *logFormatFlag, *logLevelFlag)
	if err != nil {
		fmt.Fprintf(os.Stderr, "invalid logging configuration: %v\n", err)
		os.Exit(1)
	}
	serverLog := logger.With("component", "server")

	cfgPath := resolveConfigPath(*configFlag)
	cfg, err := config.Load(cfgPath)
	if err != nil {
		serverLog.Error("Failed to load configuration", "err", err)
		os.Exit(1)
	}

	k8sClient, pveClient, metricsClient, err := buildClients(cfg)
	if err != nil {
		serverLog.Error("Failed to initialize integration clients", "err", err)
		os.Exit(1)
	}

	if *checkFlag {
		checkCtx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := runPreflightCheck(checkCtx, cfg, k8sClient, pveClient, metricsClient); err != nil {
			serverLog.Error("Preflight check failed", "err", err)
			os.Exit(1)
		}
		return
	}

	bootstrapReg := bootstrap.NewRegistry(cfg.Bootstrap.SharedSecret, cfg.Bootstrap.PendingTTL)
	eventHub := scaler.NewEventHub()
	controller := scaler.NewController(logger, cfg, k8sClient, pveClient, metricsClient, bootstrapReg, eventHub)
	controller.SetConfigPath(cfgPath)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	server := api.NewServer(ctx, logger, cfg, controller, eventHub, bootstrapReg, k8sClient)
	if distFS, err := web.DistFS(); err == nil {
		server.SetEmbeddedWeb(distFS)
	} else {
		serverLog.Warn("Embedded web UI unavailable", "err", err)
	}

	if strings.EqualFold(*logFormatFlag, "pretty") {
		printStartupBanner(cfg, cfgPath)
	}

	go controller.Run(ctx)

	go func() {
		serverLog.Info("HTTP server listening", "addr", cfg.Server.ListenAddr, "mode", cfg.Mode)
		if err := server.HTTPServer().ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverLog.Error("HTTP server error", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	serverLog.Info("Shutting down Kumox...")

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.HTTPServer().Shutdown(shutdownCtx); err != nil {
		serverLog.Warn("HTTP server shutdown error", "err", err)
	}
	serverLog.Info("Kumox stopped cleanly")
}

func printStartupBanner(cfg *config.Config, cfgPath string) {
	color := logging.SupportsColor(os.Stdout)
	cfgLabel := cfgPath
	if cfgLabel == "" {
		cfgLabel = "(built-in defaults)"
	}
	autoscalerState := "PAUSED"
	if cfg.Scaler.Enabled {
		autoscalerState = "ON"
	}

	fmt.Println()
	fmt.Println(logging.Style(color, logging.AnsiBold+logging.AnsiCyan, "  Kumox Control Plane"))
	fmt.Println(logging.Style(color, logging.AnsiGray, "  ────────────────────────────────────────────────"))
	fmt.Printf("  %-12s %s   %-10s %s\n",
		logging.Style(color, logging.AnsiGray, "Mode:"), cfg.Mode,
		logging.Style(color, logging.AnsiGray, "Listen:"), cfg.Server.ListenAddr,
	)
	fmt.Printf("  %-12s %s (%s, %d–%d nodes)\n",
		logging.Style(color, logging.AnsiGray, "Autoscaler:"), autoscalerState, cfg.Scaler.Strategy, cfg.Scaler.MinNodes, cfg.Scaler.MaxNodes,
	)
	fmt.Printf("  %-12s %s\n",
		logging.Style(color, logging.AnsiGray, "Config:"), cfgLabel,
	)
	fmt.Println(logging.Style(color, logging.AnsiGray, "  ────────────────────────────────────────────────"))
	fmt.Println()
}

func resolveConfigPath(explicit string) string {
	if explicit != "" {
		return explicit
	}
	const defaultLocal = "configs/kumox.yaml"
	if _, err := os.Stat(defaultLocal); err == nil {
		return defaultLocal
	}
	return ""
}

func buildClients(cfg *config.Config) (k8s.Client, proxmox.Client, metrics.Client, error) {
	switch cfg.Mode {
	case "mock":
		return k8s.NewMockClient(), proxmox.NewMockClient(), metrics.NewMockClient(), nil
	case "live":
		k8sClient, err := k8s.NewLiveClient(cfg.Kubernetes)
		if err != nil {
			return nil, nil, nil, fmt.Errorf("kubernetes client: %w", err)
		}
		pveClient := proxmox.NewLiveClient(cfg.Proxmox)
		metricsClient := metrics.NewPrometheusClient(cfg.Prometheus)
		return k8sClient, pveClient, metricsClient, nil
	default:
		return nil, nil, nil, fmt.Errorf("unsupported mode %q", cfg.Mode)
	}
}

func runPreflightCheck(
	ctx context.Context,
	cfg *config.Config,
	k8sClient k8s.Client,
	pveClient proxmox.Client,
	metricsClient metrics.Client,
) error {
	color := logging.SupportsColor(os.Stdout)
	okBadge := logging.BadgeOK(color)
	warnBadge := logging.BadgeWarn(color)
	failBadge := logging.BadgeFail(color)

	fmt.Println()
	fmt.Printf("  %s %s\n",
		logging.Style(color, logging.AnsiBold+logging.AnsiCyan, "Kumox Preflight Check"),
		logging.Style(color, logging.AnsiGray, fmt.Sprintf("(mode=%s)", cfg.Mode)),
	)
	fmt.Println(logging.Style(color, logging.AnsiGray, "  ────────────────────────────────────────────────"))
	var failed bool

	// 1. Proxmox VE
	hosts, err := pveClient.ListHosts(ctx)
	if err != nil {
		fmt.Printf("  %s Proxmox ListHosts: %v\n", failBadge, err)
		failed = true
	} else {
		fmt.Printf("  %s Proxmox Hosts (%d)\n", okBadge, len(hosts))
		for _, h := range hosts {
			fmt.Printf("         · %-14s online=%-5v cpu=%5.1f%%  mem=%5.1f%%  lxc=%d\n",
				h.Name, h.Online, h.CPUUsagePercent, h.MemUsagePercent, h.ActiveLXCCount)
		}
	}
	if livePVE, ok := pveClient.(*proxmox.LiveClient); ok {
		loc, err := livePVE.FindTemplate(ctx, cfg.Proxmox.TemplateVMID)
		if err != nil {
			fmt.Printf("  %s Proxmox Template %d: %v\n", failBadge, cfg.Proxmox.TemplateVMID, err)
			failed = true
		} else {
			fmt.Printf("  %s Proxmox Template %d on %q (template=%v, status=%s)\n",
				okBadge, loc.VMID, loc.Node, loc.IsTemplate, loc.Status)
		}
	}

	// 2. Kubernetes
	workers, err := k8sClient.ListWorkers(ctx)
	if err != nil {
		fmt.Printf("  %s Kubernetes ListWorkers: %v\n", failBadge, err)
		failed = true
	} else {
		fmt.Printf("  %s Kubernetes Workers (%d)\n", okBadge, len(workers))
		for _, w := range workers {
			fmt.Printf("         · %-14s ip=%-15s ready=%-5v managed=%-5v pods=%d\n",
				w.Name, w.IP, w.Ready, w.Managed, w.PodCount)
		}
	}
	pending, err := k8sClient.CountPendingPods(ctx)
	if err != nil {
		fmt.Printf("  %s Kubernetes Pending Pods: %v\n", failBadge, err)
		failed = true
	} else {
		fmt.Printf("  %s Kubernetes Unschedulable Pending Pods: %d\n", okBadge, pending)
	}
	caHash, err := k8sClient.GetCACertHash(ctx)
	if err != nil {
		fmt.Printf("  %s Kubernetes CA Cert Hash: %v\n", failBadge, err)
		failed = true
	} else {
		fmt.Printf("  %s Kubernetes CA Cert Hash: %s\n", okBadge, caHash)
	}

	// 3. Prometheus
	if promClient, ok := metricsClient.(*metrics.PrometheusClient); ok {
		targets, err := promClient.CheckTargets(ctx)
		if err != nil {
			fmt.Printf("  %s Prometheus Targets: %v\n", failBadge, err)
			failed = true
		} else {
			fmt.Printf("  %s Prometheus Active Targets (%d)\n", okBadge, len(targets))
			hasNodeExporter := false
			for _, t := range targets {
				if t.Job == "node_exporter" || t.Job == "node" {
					hasNodeExporter = true
				}
				fmt.Printf("         · job=%-12s instance=%-18s health=%s\n", t.Job, t.Instance, t.Health)
			}
			if !hasNodeExporter {
				fmt.Printf("  %s No node_exporter scrape target detected yet; avg CPU/Mem will report 0%%\n", warnBadge)
			}
		}
	}
	cm, err := metricsClient.FetchClusterMetrics(ctx)
	if err != nil {
		fmt.Printf("  %s Prometheus Cluster Metrics: %v\n", failBadge, err)
		failed = true
	} else {
		fmt.Printf("  %s Prometheus Cluster Metrics: avg_cpu=%.1f%% avg_mem=%.1f%%\n",
			okBadge, cm.AvgCPUPercent, cm.AvgMemPercent)
	}

	fmt.Println(logging.Style(color, logging.AnsiGray, "  ────────────────────────────────────────────────"))
	if failed {
		fmt.Printf("  %s One or more preflight checks failed\n\n", failBadge)
		return errors.New("one or more preflight checks failed")
	}
	fmt.Printf("  %s All preflight checks passed\n\n", okBadge)
	return nil
}
