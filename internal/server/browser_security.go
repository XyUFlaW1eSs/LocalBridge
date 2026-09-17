package server

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
)

const (
	baseContentSecurityPolicy = "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'; object-src 'none'"
	permissionsPolicy         = "camera=(), microphone=(), geolocation=(), usb=(), payment=()"
)

func browserSecurityMiddleware(s *Server, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		setSecurityHeaders(w)
		if err := s.checkBrowserRequest(r); err != nil {
			writeError(w, http.StatusForbidden, "browser request origin is not allowed", requestIDFrom(r))
			return
		}
		next.ServeHTTP(w, r)
	})
}

func setSecurityHeaders(w http.ResponseWriter) {
	header := w.Header()
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Referrer-Policy", "no-referrer")
	header.Set("X-Frame-Options", "DENY")
	header.Set("Permissions-Policy", permissionsPolicy)
	header.Set("Cross-Origin-Resource-Policy", "same-origin")
	header.Set("Content-Security-Policy", baseContentSecurityPolicy)
	header.Set("Cache-Control", "no-store")
}

type parsedOrigin struct {
	scheme    string
	authority string
}

func (s *Server) checkBrowserRequest(r *http.Request) error {
	origin, hasOrigin, originErr := parseOriginHeader(r.Header.Values("Origin"))
	fetchSite, hasFetchSite, fetchErr := parseFetchSiteHeader(r.Header.Values("Sec-Fetch-Site"))
	publicPath := s.isPublicPath(r.URL.Path)
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		if publicPath {
			return nil
		}
		if originErr != nil || (hasOrigin && !s.sameOrigin(r, origin)) {
			return errors.New("origin is not same-origin")
		}
		if fetchErr != nil || (hasFetchSite && fetchSite == "cross-site") {
			return errors.New("cross-site management navigation")
		}
		return nil
	}

	if originErr != nil || (hasOrigin && !s.sameOrigin(r, origin)) {
		return errors.New("origin is not same-origin")
	}
	if fetchErr != nil || (hasFetchSite && fetchSite != "same-origin" && fetchSite != "none") {
		return errors.New("fetch metadata is not same-origin")
	}
	return nil
}

func parseOriginHeader(values []string) (parsedOrigin, bool, error) {
	if len(values) == 0 {
		return parsedOrigin{}, false, nil
	}
	if len(values) != 1 {
		return parsedOrigin{}, true, errors.New("multiple origin values")
	}
	value := strings.TrimSpace(values[0])
	if value == "" || strings.EqualFold(value, "null") {
		return parsedOrigin{}, true, errors.New("origin is empty or null")
	}
	parsed, err := url.Parse(value)
	if err != nil || strings.ContainsAny(value, "?#") || parsed.Scheme == "" || parsed.Host == "" || parsed.User != nil || parsed.Opaque != "" || parsed.Path != "" || parsed.RawPath != "" || parsed.RawQuery != "" || parsed.Fragment != "" {
		return parsedOrigin{}, true, errors.New("origin is malformed")
	}
	scheme := strings.ToLower(parsed.Scheme)
	authority, err := canonicalAuthority(parsed.Host, scheme)
	if err != nil {
		return parsedOrigin{}, true, errors.New("origin authority is malformed")
	}
	return parsedOrigin{scheme: scheme, authority: authority}, true, nil
}

func parseFetchSiteHeader(values []string) (string, bool, error) {
	if len(values) == 0 {
		return "", false, nil
	}
	if len(values) != 1 {
		return "", true, errors.New("multiple fetch metadata values")
	}
	value := strings.TrimSpace(values[0])
	switch value {
	case "same-origin", "same-site", "cross-site", "none":
		return value, true, nil
	default:
		return "", true, errors.New("unknown fetch metadata value")
	}
}

func (s *Server) sameOrigin(r *http.Request, origin parsedOrigin) bool {
	scheme := s.Scheme()
	if origin.scheme != scheme {
		return false
	}
	authority, err := canonicalAuthority(r.Host, scheme)
	return err == nil && origin.authority == authority
}

func canonicalAuthority(raw, scheme string) (string, error) {
	if scheme != "http" && scheme != "https" {
		return "", errors.New("unsupported scheme")
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.ContainsAny(raw, "\x00\r\n\t @/?#") {
		return "", errors.New("authority contains invalid characters")
	}
	host := raw
	port := defaultPort(scheme)
	hasPort := false
	if strings.HasPrefix(raw, "[") {
		end := strings.IndexByte(raw, ']')
		if end < 0 {
			return "", errors.New("IPv6 authority is malformed")
		}
		host = raw[1:end]
		rest := raw[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") || len(rest) == 1 {
				return "", errors.New("IPv6 port is malformed")
			}
			port, hasPort = parsePort(rest[1:])
			if port == 0 {
				return "", errors.New("IPv6 port is invalid")
			}
		}
	} else if strings.Count(raw, ":") > 1 {
		return "", errors.New("IPv6 authority must be bracketed")
	} else if separator := strings.LastIndexByte(raw, ':'); separator >= 0 {
		host = raw[:separator]
		if separator == len(raw)-1 {
			return "", errors.New("port is empty")
		}
		port, hasPort = parsePort(raw[separator+1:])
		if port == 0 {
			return "", errors.New("port is invalid")
		}
	}
	if host == "" || strings.ContainsAny(host, "[]%") {
		return "", errors.New("host is malformed")
	}
	if ip := net.ParseIP(host); ip != nil {
		if hasPort && port == 0 {
			return "", errors.New("port is invalid")
		}
		return net.JoinHostPort(ip.String(), strconv.Itoa(port)), nil
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if host == "" || len(host) > 253 {
		return "", errors.New("hostname is malformed")
	}
	for _, char := range host {
		if (char >= 'a' && char <= 'z') || (char >= '0' && char <= '9') || char == '-' || char == '.' {
			continue
		}
		return "", errors.New("hostname contains invalid characters")
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", errors.New("hostname label is malformed")
		}
	}
	return fmt.Sprintf("%s:%d", host, port), nil
}

func defaultPort(scheme string) int {
	if scheme == "https" {
		return 443
	}
	return 80
}

func parsePort(value string) (int, bool) {
	if value == "" {
		return 0, false
	}
	for _, char := range value {
		if char < '0' || char > '9' {
			return 0, false
		}
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < 1 || parsed > 65535 {
		return 0, false
	}
	return parsed, true
}

func redactRequestPath(path string) string {
	parts := strings.Split(path, "/")
	if len(parts) > 2 && (parts[1] == "share" || parts[1] == "receive") && parts[2] != "" {
		parts[2] = "<capability>"
	}
	return strings.Join(parts, "/")
}
