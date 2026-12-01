package logging

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestPrettyHandlerPlainAndComponentExtraction(t *testing.T) {
	var buf bytes.Buffer
	h := NewPrettyHandler(&buf, slog.LevelInfo, false)
	logger := slog.New(h).With("component", "scaler")

	logger.Info("Scale-out started", "hostname", "k8s-worker-200", "reason", "manual trigger")
	logger.Debug("ignored debug line")

	out := buf.String()
	if strings.Contains(out, "ignored debug line") {
		t.Fatal("expected debug line to be filtered at info level")
	}
	if !strings.Contains(out, "INF  [scaler   ]  Scale-out started  hostname=k8s-worker-200  reason=\"manual trigger\"") {
		t.Fatalf("unexpected formatted output:\n%s", out)
	}
	if strings.Contains(out, "component=scaler") {
		t.Fatalf("expected component attr not to be duplicated in key=value pairs:\n%s", out)
	}
}

func TestPrettyHandlerColorAndGroup(t *testing.T) {
	var buf bytes.Buffer
	h := NewPrettyHandler(&buf, slog.LevelDebug, true)
	logger := slog.New(h).WithGroup("k8s")

	logger.Error("Drain failed", "err", "timeout")

	out := buf.String()
	if !strings.Contains(out, "\x1b[") {
		t.Fatalf("expected ANSI escape sequences when color=true:\n%s", out)
	}
	if !strings.Contains(out, "k8s.err=") {
		t.Fatalf("expected grouped key k8s.err= in output:\n%s", out)
	}
}

func TestNewLoggerFormatsAndValidation(t *testing.T) {
	var buf bytes.Buffer
	l, err := NewLogger(&buf, "json", "warn")
	if err != nil {
		t.Fatalf("NewLogger json/warn failed: %v", err)
	}
	l.Info("skip")
	l.Warn("keep", "k", 1)
	if strings.Contains(buf.String(), "skip") || !strings.Contains(buf.String(), `"msg":"keep"`) {
		t.Fatalf("unexpected json output: %s", buf.String())
	}

	if _, err := NewLogger(&buf, "xml", "info"); err == nil {
		t.Fatal("expected invalid format error")
	}
	if _, err := NewLogger(&buf, "pretty", "trace"); err == nil {
		t.Fatal("expected invalid level error")
	}
}
