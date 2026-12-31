package autostart

import (
	"fmt"
	"strings"
)

// BuildRunCommand quotes the executable path and any arguments with spaces safely for Windows Run / Task Scheduler.
func BuildRunCommand(exePath string, args []string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, quoteWindowsArg(exePath))
	for _, a := range args {
		parts = append(parts, quoteWindowsArg(a))
	}
	return strings.Join(parts, " ")
}

func quoteWindowsArg(s string) string {
	if s == "" {
		return `""`
	}
	if !strings.ContainsAny(s, " \t\"") {
		return s
	}
	escaped := strings.ReplaceAll(s, `"`, `\"`)
	return `"` + escaped + `"`
}

// TaskName derives a deterministic Windows Scheduled Task name from the brand autostart key.
func TaskName(key string) string {
	k := strings.TrimSpace(key)
	if k == "" {
		k = "ProcBridge"
	}
	var sb strings.Builder
	for _, r := range k {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		}
	}
	if sb.Len() == 0 {
		return "ProcBridge-AutoStart"
	}
	return fmt.Sprintf("%s-AutoStart", sb.String())
}
