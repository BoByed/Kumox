package metrics

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"kumox/internal/config"
	"kumox/internal/model"
)

// TargetStatus summarizes an active Prometheus scrape target for diagnostics.
type TargetStatus struct {
	Job       string `json:"job"`
	Instance  string `json:"instance"`
	Health    string `json:"health"`
	LastError string `json:"last_error,omitempty"`
}

// PrometheusClient queries a Prometheus HTTP API using PromQL.
type PrometheusClient struct {
	cfg        config.PrometheusConfig
	baseURL    string
	httpClient *http.Client
}

// NewPrometheusClient initializes a Prometheus HTTP client from configuration.
func NewPrometheusClient(cfg config.PrometheusConfig) *PrometheusClient {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	return &PrometheusClient{
		cfg:     cfg,
		baseURL: strings.TrimRight(strings.TrimSpace(cfg.URL), "/"),
		httpClient: &http.Client{
			Timeout: timeout,
		},
	}
}

type promQueryResponse struct {
	Status string        `json:"status"`
	Error  string        `json:"error"`
	Data   promQueryData `json:"data"`
}

type promQueryData struct {
	ResultType string            `json:"resultType"`
	Result     json.RawMessage   `json:"result"`
}

type promVectorSample struct {
	Metric map[string]string `json:"metric"`
	Value  [2]any            `json:"value"`
}

type promTargetsResponse struct {
	Status string `json:"status"`
	Error  string `json:"error"`
	Data   struct {
		ActiveTargets []struct {
			Labels    map[string]string `json:"labels"`
			Health    string            `json:"health"`
			LastError string            `json:"lastError"`
		} `json:"activeTargets"`
	} `json:"data"`
}

// FetchClusterMetrics queries cluster-wide average CPU and memory utilization.
func (p *PrometheusClient) FetchClusterMetrics(ctx context.Context) (model.ClusterMetrics, error) {
	cpuVal, err := p.queryScalar(ctx, p.cfg.CPUQuery)
	if err != nil {
		return model.ClusterMetrics{}, fmt.Errorf("query cluster CPU: %w", err)
	}
	memVal, err := p.queryScalar(ctx, p.cfg.MemoryQuery)
	if err != nil {
		return model.ClusterMetrics{}, fmt.Errorf("query cluster memory: %w", err)
	}

	return model.ClusterMetrics{
		AvgCPUPercent: clampPercent(cpuVal),
		AvgMemPercent: clampPercent(memVal),
		CollectedAt:   time.Now(),
	}, nil
}

// FetchNodeMetrics queries per-node CPU and memory utilization keyed by node name and IP.
func (p *PrometheusClient) FetchNodeMetrics(ctx context.Context) (map[string]model.NodeMetrics, error) {
	cpuSamples, err := p.queryVector(ctx, p.cfg.NodeCPUQuery)
	if err != nil {
		return nil, fmt.Errorf("query node CPU: %w", err)
	}
	memSamples, err := p.queryVector(ctx, p.cfg.NodeMemoryQuery)
	if err != nil {
		return nil, fmt.Errorf("query node memory: %w", err)
	}

	out := make(map[string]model.NodeMetrics)
	for _, s := range cpuSamples {
		val, ok := parseSampleValue(s.Value)
		if !ok {
			continue
		}
		val = clampPercent(val)
		for _, key := range extractNodeKeys(s.Metric) {
			m := out[key]
			m.CPUUsagePercent = val
			out[key] = m
		}
	}
	for _, s := range memSamples {
		val, ok := parseSampleValue(s.Value)
		if !ok {
			continue
		}
		val = clampPercent(val)
		for _, key := range extractNodeKeys(s.Metric) {
			m := out[key]
			m.MemUsagePercent = val
			out[key] = m
		}
	}
	return out, nil
}

// CheckTargets lists Prometheus active scrape targets for preflight diagnostics.
func (p *PrometheusClient) CheckTargets(ctx context.Context) ([]TargetStatus, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/api/v1/targets", nil)
	if err != nil {
		return nil, err
	}
	resp, err := p.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("prometheus targets returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var parsed promTargetsResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, err
	}
	if parsed.Status != "success" {
		return nil, fmt.Errorf("prometheus targets error: %s", parsed.Error)
	}

	out := make([]TargetStatus, 0, len(parsed.Data.ActiveTargets))
	for _, t := range parsed.Data.ActiveTargets {
		out = append(out, TargetStatus{
			Job:       t.Labels["job"],
			Instance:  t.Labels["instance"],
			Health:    t.Health,
			LastError: t.LastError,
		})
	}
	return out, nil
}

func (p *PrometheusClient) queryScalar(ctx context.Context, promQL string) (float64, error) {
	if strings.TrimSpace(promQL) == "" {
		return 0, nil
	}
	data, err := p.execInstantQuery(ctx, promQL)
	if err != nil {
		return 0, err
	}

	if data.ResultType == "scalar" {
		var scalar [2]any
		if err := json.Unmarshal(data.Result, &scalar); err != nil {
			return 0, err
		}
		v, _ := parseSampleValue(scalar)
		return v, nil
	}

	var samples []promVectorSample
	if err := json.Unmarshal(data.Result, &samples); err != nil {
		return 0, err
	}
	if len(samples) == 0 {
		return 0, nil
	}
	v, _ := parseSampleValue(samples[0].Value)
	return v, nil
}

func (p *PrometheusClient) queryVector(ctx context.Context, promQL string) ([]promVectorSample, error) {
	if strings.TrimSpace(promQL) == "" {
		return nil, nil
	}
	data, err := p.execInstantQuery(ctx, promQL)
	if err != nil {
		return nil, err
	}
	var samples []promVectorSample
	if err := json.Unmarshal(data.Result, &samples); err != nil {
		return nil, err
	}
	return samples, nil
}

func (p *PrometheusClient) execInstantQuery(ctx context.Context, promQL string) (promQueryData, error) {
	endpoint := fmt.Sprintf("%s/api/v1/query?query=%s", p.baseURL, url.QueryEscape(promQL))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return promQueryData{}, err
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return promQueryData{}, err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return promQueryData{}, err
	}
	if resp.StatusCode >= 400 {
		return promQueryData{}, fmt.Errorf("prometheus HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(raw)))
	}

	var parsed promQueryResponse
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return promQueryData{}, err
	}
	if parsed.Status != "success" {
		return promQueryData{}, fmt.Errorf("prometheus query failed: %s", parsed.Error)
	}
	return parsed.Data, nil
}

func parseSampleValue(pair [2]any) (float64, bool) {
	strVal, ok := pair[1].(string)
	if !ok {
		return 0, false
	}
	v, err := strconv.ParseFloat(strVal, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func extractNodeKeys(labels map[string]string) []string {
	var keys []string
	seen := make(map[string]struct{})
	add := func(k string) {
		k = strings.TrimSpace(k)
		if k == "" {
			return
		}
		if _, ok := seen[k]; !ok {
			seen[k] = struct{}{}
			keys = append(keys, k)
		}
	}

	add(labels["node"])
	add(labels["nodename"])
	if inst := labels["instance"]; inst != "" {
		add(inst)
		if host, _, err := net.SplitHostPort(inst); err == nil {
			add(host)
		}
	}
	return keys
}

func clampPercent(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}
