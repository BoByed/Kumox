package logging

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"strings"
	"sync"
)

const (
	AnsiReset  = "\x1b[0m"
	AnsiBold   = "\x1b[1m"
	AnsiDim    = "\x1b[2m"
	AnsiRed    = "\x1b[31m"
	AnsiGreen  = "\x1b[32m"
	AnsiYellow = "\x1b[33m"
	AnsiCyan   = "\x1b[36m"
	AnsiGray   = "\x1b[90m"
)

// PrettyHandler formats slog records as clean, human-readable terminal lines:
// HH:MM:SS  LVL  [component]  Message  key=value ...
type PrettyHandler struct {
	out    io.Writer
	mu     *sync.Mutex
	level  slog.Leveler
	color  bool
	attrs  []slog.Attr
	groups []string
}

// NewPrettyHandler creates a PrettyHandler writing to out.
func NewPrettyHandler(out io.Writer, level slog.Leveler, color bool) *PrettyHandler {
	if level == nil {
		level = slog.LevelInfo
	}
	return &PrettyHandler{
		out:   out,
		mu:    &sync.Mutex{},
		level: level,
		color: color,
	}
}

func (h *PrettyHandler) Enabled(_ context.Context, lvl slog.Level) bool {
	return lvl >= h.level.Level()
}

func (h *PrettyHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder

	ts := r.Time.Local().Format("15:04:05")
	if h.color {
		b.WriteString(AnsiGray)
		b.WriteString(ts)
		b.WriteString(AnsiReset)
	} else {
		b.WriteString(ts)
	}
	b.WriteString("  ")
	b.WriteString(h.formatLevel(r.Level))
	b.WriteString("  ")

	component := ""
	var kvs []slog.Attr

	collect := func(a slog.Attr, groupPrefix string) {
		if a.Equal(slog.Attr{}) {
			return
		}
		resolved := a.Value.Resolve()
		if resolved.Kind() == slog.KindGroup {
			subPrefix := a.Key
			if groupPrefix != "" && a.Key != "" {
				subPrefix = groupPrefix + "." + a.Key
			} else if groupPrefix != "" {
				subPrefix = groupPrefix
			}
			for _, ga := range resolved.Group() {
				if ga.Key == "component" && groupPrefix == "" && a.Key == "" {
					component = ga.Value.String()
					continue
				}
				if subPrefix != "" {
					ga.Key = subPrefix + "." + ga.Key
				}
				kvs = append(kvs, ga)
			}
			return
		}
		if groupPrefix == "" && a.Key == "component" {
			component = resolved.String()
			return
		}
		key := a.Key
		if groupPrefix != "" {
			key = groupPrefix + "." + key
		}
		kvs = append(kvs, slog.Attr{Key: key, Value: resolved})
	}

	groupPrefix := strings.Join(h.groups, ".")
	for _, a := range h.attrs {
		collect(a, "")
	}
	r.Attrs(func(a slog.Attr) bool {
		collect(a, groupPrefix)
		return true
	})

	if component == "" {
		component = "kumox"
	}
	tag := fmt.Sprintf("[%-9s]", component)
	if h.color {
		b.WriteString(AnsiDim)
		b.WriteString(tag)
		b.WriteString(AnsiReset)
	} else {
		b.WriteString(tag)
	}
	b.WriteString("  ")

	if h.color && r.Level >= slog.LevelError {
		b.WriteString(AnsiRed)
		b.WriteString(r.Message)
		b.WriteString(AnsiReset)
	} else if h.color {
		b.WriteString(AnsiBold)
		b.WriteString(r.Message)
		b.WriteString(AnsiReset)
	} else {
		b.WriteString(r.Message)
	}

	for _, kv := range kvs {
		b.WriteString("  ")
		valStr := formatValue(kv.Value)
		if h.color {
			b.WriteString(AnsiGray)
			b.WriteString(kv.Key)
			b.WriteByte('=')
			b.WriteString(AnsiReset)
			if kv.Key == "err" || kv.Key == "error" {
				b.WriteString(AnsiRed)
				b.WriteString(valStr)
				b.WriteString(AnsiReset)
			} else {
				b.WriteString(valStr)
			}
		} else {
			b.WriteString(kv.Key)
			b.WriteByte('=')
			b.WriteString(valStr)
		}
	}

	b.WriteByte('\n')

	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.out, b.String())
	return err
}

func (h *PrettyHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cp := *h
	cp.attrs = make([]slog.Attr, len(h.attrs)+len(attrs))
	copy(cp.attrs, h.attrs)
	copy(cp.attrs[len(h.attrs):], attrs)
	return &cp
}

func (h *PrettyHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	cp := *h
	cp.groups = make([]string, len(h.groups)+1)
	copy(cp.groups, h.groups)
	cp.groups[len(h.groups)] = name
	return &cp
}

func (h *PrettyHandler) formatLevel(lvl slog.Level) string {
	var code, label string
	switch {
	case lvl >= slog.LevelError:
		code, label = AnsiBold+AnsiRed, "ERR"
	case lvl >= slog.LevelWarn:
		code, label = AnsiYellow, "WRN"
	case lvl >= slog.LevelInfo:
		code, label = AnsiCyan, "INF"
	default:
		code, label = AnsiGray, "DBG"
	}
	if !h.color {
		return label
	}
	return code + label + AnsiReset
}

func formatValue(v slog.Value) string {
	switch v.Kind() {
	case slog.KindString:
		s := v.String()
		if s == "" || strings.ContainsAny(s, " \t\n\r\"") {
			return strconv.Quote(s)
		}
		return s
	default:
		s := v.String()
		if strings.ContainsAny(s, " \t\n\r\"") {
			return strconv.Quote(s)
		}
		return s
	}
}

// SupportsColor reports whether ANSI colors should be emitted for w.
func SupportsColor(w io.Writer) bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	if os.Getenv("FORCE_COLOR") != "" {
		return true
	}
	f, ok := w.(*os.File)
	if !ok {
		return false
	}
	info, err := f.Stat()
	if err != nil {
		return false
	}
	return (info.Mode() & os.ModeCharDevice) != 0
}

// ParseLevel converts a string log level into slog.Level.
func ParseLevel(s string) (slog.Level, error) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "info":
		return slog.LevelInfo, nil
	case "debug":
		return slog.LevelDebug, nil
	case "warn", "warning":
		return slog.LevelWarn, nil
	case "error":
		return slog.LevelError, nil
	default:
		return slog.LevelInfo, fmt.Errorf("invalid log level %q (want debug|info|warn|error)", s)
	}
}

// NewLogger constructs a slog.Logger configured for pretty, text, or json format.
func NewLogger(w io.Writer, format, level string) (*slog.Logger, error) {
	lvl, err := ParseLevel(level)
	if err != nil {
		return nil, err
	}

	switch strings.ToLower(strings.TrimSpace(format)) {
	case "", "pretty":
		return slog.New(NewPrettyHandler(w, lvl, SupportsColor(w))), nil
	case "text":
		return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: lvl})), nil
	case "json":
		return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: lvl})), nil
	default:
		return nil, fmt.Errorf("invalid log format %q (want pretty|text|json)", format)
	}
}

// Style wraps s with ANSI escape codes when color is enabled.
func Style(color bool, ansiCode, s string) string {
	if !color {
		return s
	}
	return ansiCode + s + AnsiReset
}

func BadgeOK(color bool) string {
	return Style(color, AnsiGreen, "[ OK ]")
}

func BadgeWarn(color bool) string {
	return Style(color, AnsiYellow, "[WARN]")
}

func BadgeFail(color bool) string {
	return Style(color, AnsiBold+AnsiRed, "[FAIL]")
}
