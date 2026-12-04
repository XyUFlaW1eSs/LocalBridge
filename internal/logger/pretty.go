package logger

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[2m"
	ansiBold   = "\x1b[1m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
	ansiGray   = "\x1b[90m"
)

type scopedAttr struct {
	prefix string
	attr   slog.Attr
}

type prettyHandler struct {
	out    io.Writer
	mu     *sync.Mutex
	level  slog.Leveler
	color  bool
	module string
	groups []string
	attrs  []scopedAttr
}

func newPrettyHandler(out io.Writer, level slog.Leveler, color bool) *prettyHandler {
	if level == nil {
		level = slog.LevelInfo
	}
	return &prettyHandler{
		out:   out,
		mu:    &sync.Mutex{},
		level: level,
		color: color,
	}
}

func (h *prettyHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level.Level()
}

func (h *prettyHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if len(attrs) == 0 {
		return h
	}
	clone := h.clone()
	prefix := strings.Join(clone.groups, ".")
	for _, a := range attrs {
		if len(clone.groups) == 0 && a.Key == "module" {
			val := a.Value.Resolve()
			if val.Kind() == slog.KindString {
				if mod := strings.TrimSpace(val.String()); mod != "" {
					clone.module = mod
					continue
				}
			}
		}
		clone.attrs = append(clone.attrs, scopedAttr{prefix: prefix, attr: a})
	}
	return clone
}

func (h *prettyHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	clone := h.clone()
	clone.groups = append(clone.groups, name)
	return clone
}

func (h *prettyHandler) clone() *prettyHandler {
	groups := make([]string, len(h.groups))
	copy(groups, h.groups)
	attrs := make([]scopedAttr, len(h.attrs))
	copy(attrs, h.attrs)
	return &prettyHandler{
		out:    h.out,
		mu:     h.mu,
		level:  h.level,
		color:  h.color,
		module: h.module,
		groups: groups,
		attrs:  attrs,
	}
}

func (h *prettyHandler) Handle(_ context.Context, r slog.Record) error {
	module := h.module
	recordPrefix := strings.Join(h.groups, ".")

	var buf bytes.Buffer
	ts := r.Time
	if ts.IsZero() {
		ts = time.Now()
	}
	if h.color {
		buf.WriteString(ansiGray)
		buf.WriteString(ts.Format("15:04:05"))
		buf.WriteString(ansiReset)
	} else {
		buf.WriteString(ts.Format("15:04:05"))
	}
	buf.WriteString("  ")
	writeLevelBadge(&buf, r.Level, h.color)

	collected := make([]scopedAttr, 0, len(h.attrs)+r.NumAttrs())
	collected = append(collected, h.attrs...)
	r.Attrs(func(a slog.Attr) bool {
		if len(h.groups) == 0 && a.Key == "module" {
			val := a.Value.Resolve()
			if val.Kind() == slog.KindString {
				if mod := strings.TrimSpace(val.String()); mod != "" {
					module = mod
					return true
				}
			}
		}
		collected = append(collected, scopedAttr{prefix: recordPrefix, attr: a})
		return true
	})

	if module != "" {
		buf.WriteString("  ")
		badge := fmt.Sprintf("%-11s", "["+module+"]")
		if h.color {
			buf.WriteString(ansiCyan)
			buf.WriteString(badge)
			buf.WriteString(ansiReset)
		} else {
			buf.WriteString(badge)
		}
	}

	if r.Message != "" {
		buf.WriteString("  ")
		if h.color && r.Level >= slog.LevelError {
			buf.WriteString(ansiBold)
			buf.WriteString(r.Message)
			buf.WriteString(ansiReset)
		} else {
			buf.WriteString(r.Message)
		}
	}

	var kv bytes.Buffer
	for _, item := range collected {
		appendPrettyAttr(&kv, item.prefix, item.attr, h.color)
	}
	if kv.Len() > 0 {
		buf.WriteString(" ")
		buf.Write(kv.Bytes())
	}
	buf.WriteByte('\n')

	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := h.out.Write(buf.Bytes())
	return err
}

func writeLevelBadge(buf *bytes.Buffer, level slog.Level, color bool) {
	label := "INF"
	code := ansiGreen
	switch {
	case level < slog.LevelInfo:
		label = "DBG"
		code = ansiGray
	case level < slog.LevelWarn:
		label = "INF"
		code = ansiGreen
	case level < slog.LevelError:
		label = "WRN"
		code = ansiYellow
	default:
		label = "ERR"
		code = ansiBold + ansiRed
	}
	if color {
		buf.WriteString(code)
		buf.WriteString(label)
		buf.WriteString(ansiReset)
		return
	}
	buf.WriteString(label)
}

func appendPrettyAttr(buf *bytes.Buffer, prefix string, attr slog.Attr, color bool) {
	attr.Value = attr.Value.Resolve()
	if attr.Equal(slog.Attr{}) {
		return
	}
	if attr.Value.Kind() == slog.KindGroup {
		groupPrefix := prefix
		if attr.Key != "" {
			groupPrefix = joinAttrPrefix(prefix, attr.Key)
		}
		for _, child := range attr.Value.Group() {
			appendPrettyAttr(buf, groupPrefix, child, color)
		}
		return
	}
	if attr.Value.Kind() == slog.KindString && attr.Value.String() == "" {
		return
	}

	key := joinAttrPrefix(prefix, attr.Key)
	if key == "" {
		return
	}
	formattedValue := formatPrettyValue(attr.Value)
	if formattedValue == "" {
		return
	}

	isError := key == "error" || key == "err" || strings.HasSuffix(key, ".error")
	buf.WriteByte(' ')
	if color {
		if isError {
			buf.WriteString(ansiRed)
			buf.WriteString(key)
			buf.WriteByte('=')
			buf.WriteString(formattedValue)
			buf.WriteString(ansiReset)
			return
		}
		buf.WriteString(ansiDim)
		buf.WriteString(key)
		buf.WriteByte('=')
		buf.WriteString(ansiReset)
		buf.WriteString(formattedValue)
		return
	}
	buf.WriteString(key)
	buf.WriteByte('=')
	buf.WriteString(formattedValue)
}

func joinAttrPrefix(prefix, key string) string {
	if prefix == "" {
		return key
	}
	if key == "" {
		return prefix
	}
	return prefix + "." + key
}

func formatPrettyValue(v slog.Value) string {
	switch v.Kind() {
	case slog.KindString:
		return formatPrettyString(v.String())
	case slog.KindDuration:
		return formatDuration(v.Duration())
	case slog.KindTime:
		return v.Time().Format("15:04:05")
	case slog.KindInt64:
		return strconv.FormatInt(v.Int64(), 10)
	case slog.KindUint64:
		return strconv.FormatUint(v.Uint64(), 10)
	case slog.KindFloat64:
		return strconv.FormatFloat(v.Float64(), 'f', -1, 64)
	case slog.KindBool:
		return strconv.FormatBool(v.Bool())
	case slog.KindAny:
		if err, ok := v.Any().(error); ok {
			return formatPrettyString(err.Error())
		}
		return formatPrettyString(fmt.Sprint(v.Any()))
	default:
		return formatPrettyString(v.String())
	}
}

func formatPrettyString(s string) string {
	if s == "" {
		return ""
	}
	if needsQuoting(s) {
		return strconv.Quote(s)
	}
	return s
}

func needsQuoting(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c <= ' ' || c == '"' || c == '=' || c == 0x7f {
			return true
		}
	}
	return false
}

func formatDuration(d time.Duration) string {
	switch {
	case d < 0:
		return d.String()
	case d < time.Millisecond:
		return d.Round(time.Microsecond).String()
	case d < time.Second:
		return d.Round(100 * time.Microsecond).String()
	default:
		return d.Round(10 * time.Millisecond).String()
	}
}
