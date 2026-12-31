package procbridge

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type BrandInfo struct {
	ID            string `json:"id"`
	AppName       string `json:"app_name"`
	DisplayNameZH string `json:"display_name_zh"`
	DisplayNameEN string `json:"display_name_en"`
	DescriptionZH string `json:"description_zh"`
	DescriptionEN string `json:"description_en"`
	AutostartKey  string `json:"autostart_key"`
	DataDirName   string `json:"data_dir_name"`
}

type DriverStatus struct {
	Available bool   `json:"available"`
	DLLFound  bool   `json:"dll_found"`
	SYSFound  bool   `json:"sys_found"`
	Elevated  bool   `json:"elevated"`
	Detail    string `json:"detail,omitempty"`
}

type HealthResponse struct {
	OK           bool      `json:"ok"`
	Version      string    `json:"version"`
	Brand        BrandInfo `json:"brand"`
	Running      bool      `json:"running"`
	Mode         string    `json:"mode"`
	DriverReady  bool      `json:"driver_ready"`
	IsAdmin      bool      `json:"is_admin"`
	AuthRequired bool      `json:"auth_required"`
	ActiveConns  int       `json:"active_conns"`
}

type EngineStatus struct {
	Running           bool         `json:"running"`
	Mode              string       `json:"mode"`
	UptimeSeconds     int64        `json:"uptime_seconds"`
	RelayPort         uint16       `json:"relay_port"`
	ActiveConnections int          `json:"active_connections"`
	BytesUp           int64        `json:"bytes_up"`
	BytesDown         int64        `json:"bytes_down"`
	MatchedPackets    int64        `json:"matched_packets"`
	BypassedPackets   int64        `json:"bypassed_packets"`
	BlockedPackets    int64        `json:"blocked_packets"`
	RuleCount         int          `json:"rule_count"`
	UpstreamCount     int          `json:"upstream_count"`
	Driver            DriverStatus `json:"driver"`
	LastError         string       `json:"last_error,omitempty"`
}

type StatusResponse struct {
	Brand  BrandInfo    `json:"brand"`
	Status EngineStatus `json:"status"`
}

type Rule struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Enabled     bool   `json:"enabled"`
	Priority    int    `json:"priority"`
	MatchType   string `json:"match_type"`
	Pattern     string `json:"pattern"`
	Protocol    string `json:"protocol"`
	RemotePort  string `json:"remote_port,omitempty"`
	Action      string `json:"action"`
	UpstreamID  string `json:"upstream_id,omitempty"`
	SniffDomain bool   `json:"sniff_domain"`
	Note        string `json:"note,omitempty"`
}

type Upstream struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	Username  string `json:"username,omitempty"`
	Password  string `json:"password,omitempty"`
	Enabled   bool   `json:"enabled"`
	IsDefault bool   `json:"is_default"`
}

type UpstreamTestResult struct {
	OK        bool   `json:"ok"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

type ProcessInfo struct {
	PID  uint32 `json:"pid"`
	Name string `json:"name"`
	Path string `json:"path,omitempty"`
}

type ConnectionSnapshot struct {
	ID          string `json:"id"`
	Protocol    string `json:"protocol"`
	PID         uint32 `json:"pid"`
	ProcessName string `json:"process_name"`
	TargetHost  string `json:"target_host"`
	TargetPort  uint16 `json:"target_port"`
	OrigDstIP   string `json:"orig_dst_ip"`
	SniffedBy   string `json:"sniffed_by,omitempty"`
	RuleID      string `json:"rule_id"`
	RuleName    string `json:"rule_name,omitempty"`
	UpstreamID  string `json:"upstream_id"`
	Active      bool   `json:"active"`
	BytesUp     int64  `json:"bytes_up"`
	BytesDown   int64  `json:"bytes_down"`
	StartedAt   string `json:"started_at"`
	Error       string `json:"error,omitempty"`
}

type TrafficLogConfig struct {
	Enabled     bool   `json:"enabled"`
	Granularity string `json:"granularity"`
	LogDir      string `json:"log_dir"`
}

type ProcessTraffic struct {
	Name        string `json:"name"`
	BytesUp     int64  `json:"bytes_up"`
	BytesDown   int64  `json:"bytes_down"`
	Connections int64  `json:"connections"`
}

type TrafficLogEntry struct {
	Period      string           `json:"period"`
	Granularity string           `json:"granularity"`
	TotalUp     int64            `json:"total_up"`
	TotalDown   int64            `json:"total_down"`
	TotalBytes  int64            `json:"total_bytes"`
	UpdatedAt   string           `json:"updated_at"`
	Processes   []ProcessTraffic `json:"processes"`
}

type TrafficSummary struct {
	Config          TrafficLogConfig  `json:"config"`
	EffectiveLogDir string            `json:"effective_log_dir"`
	CurrentLogFile  string            `json:"current_log_file"`
	Current         TrafficLogEntry   `json:"current"`
	History         []TrafficLogEntry `json:"history"`
}

// SidecarClient abstracts loopback HTTP calls to ProcBridge so tests can inject mocks cleanly.
type SidecarClient interface {
	Health(ctx context.Context) (HealthResponse, error)
	Status(ctx context.Context) (StatusResponse, error)
	StartEngine(ctx context.Context) error
	StopEngine(ctx context.Context) error
	ReloadEngine(ctx context.Context) error
	Elevate(ctx context.Context) error
	Shutdown(ctx context.Context) error
	GetConfig(ctx context.Context) (map[string]any, error)
	PutConfig(ctx context.Context, cfg map[string]any) (map[string]any, error)
	ListRules(ctx context.Context) ([]Rule, error)
	CreateRule(ctx context.Context, r Rule) ([]Rule, error)
	UpdateRule(ctx context.Context, id string, r Rule) ([]Rule, error)
	DeleteRule(ctx context.Context, id string) ([]Rule, error)
	ListUpstreams(ctx context.Context) ([]Upstream, error)
	CreateUpstream(ctx context.Context, u Upstream) ([]Upstream, error)
	UpdateUpstream(ctx context.Context, id string, u Upstream) ([]Upstream, error)
	DeleteUpstream(ctx context.Context, id string) ([]Upstream, error)
	TestUpstream(ctx context.Context, id string) (UpstreamTestResult, error)
	ListProcesses(ctx context.Context) ([]ProcessInfo, error)
	ListConnections(ctx context.Context) ([]ConnectionSnapshot, error)
	TrafficSummary(ctx context.Context) (TrafficSummary, error)
	PutTrafficConfig(ctx context.Context, cfg TrafficLogConfig) (TrafficSummary, error)
}

type HTTPClient struct {
	baseURLFn     func() string
	dataDirNameFn func() string
	runtimeDirFn  func() string
	httpClient    *http.Client
}

func NewHTTPClient(baseURLFn, dataDirNameFn, runtimeDirFn func() string) *HTTPClient {
	return &HTTPClient{
		baseURLFn:     baseURLFn,
		dataDirNameFn: dataDirNameFn,
		runtimeDirFn:  runtimeDirFn,
		httpClient: &http.Client{
			Timeout: 6 * time.Second,
		},
	}
}

func (c *HTTPClient) readToken() string {
	// 1. Check portable mode (<runtimeDir>/data/api.token) if portable.flag exists next to sidecar binary.
	if c.runtimeDirFn != nil {
		if rtDir := strings.TrimSpace(c.runtimeDirFn()); rtDir != "" {
			if _, err := os.Stat(filepath.Join(rtDir, "portable.flag")); err == nil {
				if raw, err := os.ReadFile(filepath.Join(rtDir, "data", "api.token")); err == nil {
					if tok := strings.TrimSpace(string(raw)); tok != "" {
						return tok
					}
				}
			}
		}
	}
	// 2. Explicit absolute unified plugin directory or %APPDATA%\<DataDirName>\api.token.
	dirName := "ProcBridge"
	if c.dataDirNameFn != nil {
		if v := strings.TrimSpace(c.dataDirNameFn()); v != "" {
			dirName = v
		}
	}
	if filepath.IsAbs(dirName) {
		if raw, err := os.ReadFile(filepath.Join(dirName, "api.token")); err == nil {
			if tok := strings.TrimSpace(string(raw)); tok != "" {
				return tok
			}
		}
		// Fallback to standalone %APPDATA%\PrismFlow or legacy %APPDATA%\ProcBridge if an external instance uses it.
		if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
			for _, fallbackName := range []string{"PrismFlow", "ProcBridge"} {
				if raw, err := os.ReadFile(filepath.Join(cfgDir, fallbackName, "api.token")); err == nil {
					if tok := strings.TrimSpace(string(raw)); tok != "" {
						return tok
					}
				}
			}
		}
		return ""
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(cfgDir, dirName, "api.token"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(raw))
}

func (c *HTTPClient) doJSON(ctx context.Context, method, path string, reqBody any, dst any, useAuth bool) error {
	base := strings.TrimRight(c.baseURLFn(), "/")
	var bodyReader io.Reader
	if reqBody != nil {
		b, err := json.Marshal(reqBody)
		if err != nil {
			return err
		}
		bodyReader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, bodyReader)
	if err != nil {
		return err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if useAuth {
		if tok := c.readToken(); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(raw, &errPayload) == nil && errPayload.Error != "" {
			return fmt.Errorf("%s", errPayload.Error)
		}
		return fmt.Errorf("sidecar HTTP %d", resp.StatusCode)
	}
	if dst != nil && len(raw) > 0 {
		return json.Unmarshal(raw, dst)
	}
	return nil
}

func (c *HTTPClient) Health(ctx context.Context) (HealthResponse, error) {
	var out HealthResponse
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/health", nil, &out, false)
	return out, err
}

func (c *HTTPClient) Status(ctx context.Context) (StatusResponse, error) {
	var out StatusResponse
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/status", nil, &out, true)
	return out, err
}

func (c *HTTPClient) StartEngine(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/engine/start", nil, nil, true)
}

func (c *HTTPClient) StopEngine(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/engine/stop", nil, nil, true)
}

func (c *HTTPClient) ReloadEngine(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/engine/reload", nil, nil, true)
}

func (c *HTTPClient) Elevate(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/engine/elevate", nil, nil, true)
}

func (c *HTTPClient) Shutdown(ctx context.Context) error {
	return c.doJSON(ctx, http.MethodPost, "/api/v1/shutdown", nil, nil, true)
}

func (c *HTTPClient) GetConfig(ctx context.Context) (map[string]any, error) {
	var out struct {
		Config map[string]any `json:"config"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/config", nil, &out, true)
	return out.Config, err
}

func (c *HTTPClient) PutConfig(ctx context.Context, cfg map[string]any) (map[string]any, error) {
	var out map[string]any
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/config", cfg, &out, true)
	return out, err
}

func (c *HTTPClient) ListRules(ctx context.Context) ([]Rule, error) {
	var out struct {
		Rules []Rule `json:"rules"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/rules", nil, &out, true)
	if out.Rules == nil {
		out.Rules = []Rule{}
	}
	return out.Rules, err
}

func (c *HTTPClient) CreateRule(ctx context.Context, r Rule) ([]Rule, error) {
	var out struct {
		Rules []Rule `json:"rules"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/rules", r, &out, true)
	if out.Rules == nil {
		out.Rules = []Rule{}
	}
	return out.Rules, err
}

func (c *HTTPClient) UpdateRule(ctx context.Context, id string, r Rule) ([]Rule, error) {
	var out struct {
		Rules []Rule `json:"rules"`
	}
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/rules/"+url.PathEscape(id), r, &out, true)
	if out.Rules == nil {
		out.Rules = []Rule{}
	}
	return out.Rules, err
}

func (c *HTTPClient) DeleteRule(ctx context.Context, id string) ([]Rule, error) {
	var out struct {
		Rules []Rule `json:"rules"`
	}
	err := c.doJSON(ctx, http.MethodDelete, "/api/v1/rules/"+url.PathEscape(id), nil, &out, true)
	if out.Rules == nil {
		out.Rules = []Rule{}
	}
	return out.Rules, err
}

func (c *HTTPClient) ListUpstreams(ctx context.Context) ([]Upstream, error) {
	var out struct {
		Upstreams []Upstream `json:"upstreams"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/upstreams", nil, &out, true)
	if out.Upstreams == nil {
		out.Upstreams = []Upstream{}
	}
	return out.Upstreams, err
}

func (c *HTTPClient) CreateUpstream(ctx context.Context, u Upstream) ([]Upstream, error) {
	var out struct {
		Upstreams []Upstream `json:"upstreams"`
	}
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/upstreams", u, &out, true)
	if out.Upstreams == nil {
		out.Upstreams = []Upstream{}
	}
	return out.Upstreams, err
}

func (c *HTTPClient) UpdateUpstream(ctx context.Context, id string, u Upstream) ([]Upstream, error) {
	var out struct {
		Upstreams []Upstream `json:"upstreams"`
	}
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/upstreams/"+url.PathEscape(id), u, &out, true)
	if out.Upstreams == nil {
		out.Upstreams = []Upstream{}
	}
	return out.Upstreams, err
}

func (c *HTTPClient) DeleteUpstream(ctx context.Context, id string) ([]Upstream, error) {
	var out struct {
		Upstreams []Upstream `json:"upstreams"`
	}
	err := c.doJSON(ctx, http.MethodDelete, "/api/v1/upstreams/"+url.PathEscape(id), nil, &out, true)
	if out.Upstreams == nil {
		out.Upstreams = []Upstream{}
	}
	return out.Upstreams, err
}

func (c *HTTPClient) TestUpstream(ctx context.Context, id string) (UpstreamTestResult, error) {
	var out UpstreamTestResult
	err := c.doJSON(ctx, http.MethodPost, "/api/v1/upstreams/"+url.PathEscape(id)+"/test", nil, &out, true)
	return out, err
}

func (c *HTTPClient) ListProcesses(ctx context.Context) ([]ProcessInfo, error) {
	var out struct {
		Processes []ProcessInfo `json:"processes"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/processes", nil, &out, true)
	if out.Processes == nil {
		out.Processes = []ProcessInfo{}
	}
	return out.Processes, err
}

func (c *HTTPClient) ListConnections(ctx context.Context) ([]ConnectionSnapshot, error) {
	var out struct {
		Connections []ConnectionSnapshot `json:"connections"`
	}
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/connections", nil, &out, true)
	if out.Connections == nil {
		out.Connections = []ConnectionSnapshot{}
	}
	return out.Connections, err
}

func (c *HTTPClient) TrafficSummary(ctx context.Context) (TrafficSummary, error) {
	var out TrafficSummary
	err := c.doJSON(ctx, http.MethodGet, "/api/v1/traffic/summary", nil, &out, true)
	if out.History == nil {
		out.History = []TrafficLogEntry{}
	}
	return out, err
}

func (c *HTTPClient) PutTrafficConfig(ctx context.Context, cfg TrafficLogConfig) (TrafficSummary, error) {
	var out TrafficSummary
	err := c.doJSON(ctx, http.MethodPut, "/api/v1/traffic/config", cfg, &out, true)
	if out.History == nil {
		out.History = []TrafficLogEntry{}
	}
	return out, err
}
