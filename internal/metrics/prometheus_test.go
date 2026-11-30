package metrics

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"kumox/internal/config"
)

func TestPrometheusClientClusterAndNodeMetrics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/query":
			q := r.URL.Query().Get("query")
			switch q {
			case "cpu_avg":
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1700000000,"64.5"]}]}}`))
			case "mem_avg":
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
			case "node_cpu":
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"instance":"192.168.31.101:9100","nodename":"k8s-worker-200"},"value":[1700000000,"72.2"]}]}}`))
			case "node_mem":
				_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"instance":"192.168.31.101:9100"},"value":[1700000000,"55.8"]}]}}`))
			default:
				http.Error(w, "unknown query", http.StatusBadRequest)
			}
		case "/api/v1/targets":
			_, _ = w.Write([]byte(`{"status":"success","data":{"activeTargets":[{"labels":{"job":"prometheus","instance":"localhost:9090"},"health":"up","lastError":""}]}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewPrometheusClient(config.PrometheusConfig{
		URL:             srv.URL,
		Timeout:         2 * time.Second,
		CPUQuery:        "cpu_avg",
		MemoryQuery:     "mem_avg",
		NodeCPUQuery:    "node_cpu",
		NodeMemoryQuery: "node_mem",
	})

	cm, err := client.FetchClusterMetrics(context.Background())
	if err != nil {
		t.Fatalf("FetchClusterMetrics failed: %v", err)
	}
	if cm.AvgCPUPercent != 64.5 || cm.AvgMemPercent != 0 {
		t.Fatalf("unexpected cluster metrics (empty vector should default to 0): %+v", cm)
	}

	nm, err := client.FetchNodeMetrics(context.Background())
	if err != nil {
		t.Fatalf("FetchNodeMetrics failed: %v", err)
	}
	if nm["192.168.31.101"].CPUUsagePercent != 72.2 || nm["192.168.31.101"].MemUsagePercent != 55.8 {
		t.Fatalf("expected stripped IP key match, got: %+v", nm["192.168.31.101"])
	}
	if nm["k8s-worker-200"].CPUUsagePercent != 72.2 {
		t.Fatalf("expected nodename key match, got: %+v", nm["k8s-worker-200"])
	}

	targets, err := client.CheckTargets(context.Background())
	if err != nil {
		t.Fatalf("CheckTargets failed: %v", err)
	}
	if len(targets) != 1 || targets[0].Job != "prometheus" || targets[0].Health != "up" {
		t.Fatalf("unexpected targets: %+v", targets)
	}
}

func TestPrometheusClientQueryError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"status":"error","error":"bad_data: parse error"}`))
	}))
	defer srv.Close()

	client := NewPrometheusClient(config.PrometheusConfig{
		URL:      srv.URL,
		CPUQuery: "invalid(",
	})
	_, err := client.FetchClusterMetrics(context.Background())
	if err == nil || !strings.Contains(err.Error(), "parse error") {
		t.Fatalf("expected promql error, got: %v", err)
	}
}
