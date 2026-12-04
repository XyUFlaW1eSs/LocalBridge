package logger

import (
	"io"
	"log/slog"
	"os"
	"strings"
)

func New(cfgLevel, cfgFormat string, out io.Writer) *slog.Logger {
	level := parseLevel(cfgLevel)
	if out == nil {
		out = os.Stdout
	}
	opts := &slog.HandlerOptions{Level: level}
	switch strings.ToLower(strings.TrimSpace(cfgFormat)) {
	case "json":
		return slog.New(slog.NewJSONHandler(out, opts))
	case "text":
		return slog.New(slog.NewTextHandler(out, opts))
	default:
		return slog.New(newPrettyHandler(out, level, enableColorForWriter(out)))
	}
}

func parseLevel(cfgLevel string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(cfgLevel)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
