package network

import (
	"errors"
	"fmt"
	"net"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

// Interface is the small, testable subset of net.Interface used for address
// discovery. Tests can provide deterministic interfaces without depending on
// the host running the test suite.
type Interface struct {
	Name  string
	Flags net.Flags
	Addrs []net.Addr
}

// Source supplies the current network interfaces.
type Source func() ([]Interface, error)

// Candidate is a LAN address that can be used as an HTTP authority.
type Candidate struct {
	Address   string `json:"address"`
	Interface string `json:"interface"`
	Family    string `json:"family"`
	Private   bool   `json:"private"`
	Virtual   bool   `json:"virtual"`
}

// Resolution is the effective address selected for public links. BaseURL is
// empty when the listener cannot currently advertise a LAN address.
type Resolution struct {
	Candidates []Candidate
	Selected   Candidate
	BaseURL    string
}

// Resolver discovers and ranks addresses for a listener. The selected value
// is deliberately supplied by the caller so settings remain the source of
// persistence and the resolver stays stateless and easy to test.
type Resolver struct {
	listenHost string
	source     Source
}

func NewResolver(listenHost string, source Source) *Resolver {
	if source == nil {
		source = systemInterfaces
	}
	return &Resolver{listenHost: strings.TrimSpace(listenHost), source: source}
}

func (r *Resolver) Resolve(selected, scheme string, port int) (Resolution, error) {
	if r == nil {
		return Resolution{}, errors.New("network resolver is nil")
	}
	if scheme != "http" && scheme != "https" {
		return Resolution{}, fmt.Errorf("unsupported URL scheme %q", scheme)
	}
	if port < 1 || port > 65535 {
		return Resolution{}, fmt.Errorf("port must be between 1 and 65535: %d", port)
	}

	candidates, err := r.candidates()
	if err != nil {
		return Resolution{}, err
	}
	selectedIP := normalizeIP(selected)
	chosen := Candidate{}
	for _, candidate := range candidates {
		if candidate.Address == selectedIP {
			chosen = candidate
			break
		}
	}
	if chosen.Address == "" && len(candidates) > 0 {
		chosen = candidates[0]
	}
	resolution := Resolution{Candidates: candidates, Selected: chosen}
	if chosen.Address != "" {
		resolution.BaseURL = BuildBaseURL(scheme, chosen.Address, port)
	}
	return resolution, nil
}

func (r *Resolver) candidates() ([]Candidate, error) {
	if isWildcardHost(r.listenHost) {
		return Discover(r.source)
	}
	if ip := net.ParseIP(strings.Trim(r.listenHost, "[]")); isUsable(ip) {
		return []Candidate{{Address: canonicalIP(ip), Interface: "configured", Family: family(ip), Private: ip.IsPrivate()}}, nil
	}
	return nil, nil
}

func Discover(source Source) ([]Candidate, error) {
	if source == nil {
		source = systemInterfaces
	}
	interfaces, err := source()
	if err != nil {
		return nil, fmt.Errorf("discover network interfaces: %w", err)
	}
	result := make([]Candidate, 0)
	seen := make(map[string]struct{})
	for _, iface := range interfaces {
		if iface.Flags != 0 && iface.Flags&net.FlagUp == 0 {
			continue
		}
		virtual := isVirtualInterface(iface.Name)
		for _, addr := range iface.Addrs {
			ip := addrIP(addr)
			if !isUsable(ip) {
				continue
			}
			address := canonicalIP(ip)
			if _, ok := seen[address]; ok {
				continue
			}
			seen[address] = struct{}{}
			result = append(result, Candidate{Address: address, Interface: iface.Name, Family: family(ip), Private: ip.IsPrivate(), Virtual: virtual})
		}
	}
	sort.SliceStable(result, func(i, j int) bool {
		si, sj := candidateScore(result[i]), candidateScore(result[j])
		if si != sj {
			return si < sj
		}
		li, lj := strings.ToLower(result[i].Interface), strings.ToLower(result[j].Interface)
		if li != lj {
			return li < lj
		}
		return result[i].Address < result[j].Address
	})
	return result, nil
}

func BuildBaseURL(scheme, address string, port int) string {
	return scheme + "://" + net.JoinHostPort(strings.Trim(address, "[]"), strconv.Itoa(port))
}

func ValidateAddress(address string) bool {
	return isUsable(net.ParseIP(strings.TrimSpace(strings.Trim(address, "[]"))))
}

// CanonicalAddress validates and normalizes a user-selected address before it
// is persisted in settings.
func CanonicalAddress(address string) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(strings.Trim(address, "[]")))
	if !isUsable(ip) {
		return "", errors.New("address is not a usable unicast address")
	}
	return canonicalIP(ip), nil
}

func systemInterfaces() ([]Interface, error) {
	values, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	result := make([]Interface, 0, len(values))
	for _, iface := range values {
		addrs, err := iface.Addrs()
		if err != nil {
			return nil, fmt.Errorf("read addresses for %q: %w", iface.Name, err)
		}
		result = append(result, Interface{Name: iface.Name, Flags: iface.Flags, Addrs: addrs})
	}
	return result, nil
}

func addrIP(addr net.Addr) net.IP {
	switch value := addr.(type) {
	case *net.IPNet:
		return value.IP
	case *net.IPAddr:
		return value.IP
	default:
		if value == nil {
			return nil
		}
		text := value.String()
		if host, _, err := net.SplitHostPort(text); err == nil {
			text = host
		}
		return net.ParseIP(strings.Trim(text, "[]"))
	}
}

func isUsable(ip net.IP) bool {
	return ip != nil && !ip.IsUnspecified() && !ip.IsLoopback() && !ip.IsMulticast() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast()
}

func canonicalIP(ip net.IP) string {
	if v4 := ip.To4(); v4 != nil {
		return v4.String()
	}
	return ip.String()
}

func normalizeIP(value string) string {
	return canonicalIP(net.ParseIP(strings.TrimSpace(strings.Trim(value, "[]"))))
}

func family(ip net.IP) string {
	if ip.To4() != nil {
		return "ipv4"
	}
	return "ipv6"
}

func candidateScore(candidate Candidate) int {
	score := 0
	if candidate.Virtual {
		score += 1000
	}
	if candidate.Family == "ipv4" && candidate.Private {
		return score + 0
	}
	if candidate.Family == "ipv6" && candidate.Private {
		return score + 100
	}
	if candidate.Family == "ipv4" {
		return score + 200
	}
	return score + 300
}

func isWildcardHost(host string) bool {
	host = strings.Trim(strings.TrimSpace(host), "[]")
	return host == "" || host == "0.0.0.0" || host == "::"
}

func isVirtualInterface(name string) bool {
	name = strings.ToLower(strings.TrimSpace(name))
	for _, marker := range []string{"vpn", "virtual", "vmware", "vbox", "hyper-v", "hyperv", "wsl", "docker", "tunnel", "tun", "tap", "zerotier", "tailscale", "wireguard", "loopback"} {
		if strings.Contains(name, marker) {
			return true
		}
	}
	return false
}

// Authority validates and canonicalizes an address for use in a URL. It is
// intentionally limited to host IPs so a client cannot inject userinfo,
// paths, ports, or another scheme into a public link.
func Authority(address string, port int) (string, error) {
	ip := net.ParseIP(strings.TrimSpace(strings.Trim(address, "[]")))
	if !isUsable(ip) {
		return "", errors.New("address is not a usable unicast address")
	}
	if port < 1 || port > 65535 {
		return "", errors.New("port is invalid")
	}
	return net.JoinHostPort(canonicalIP(ip), strconv.Itoa(port)), nil
}

// CanonicalURL validates all URL components used for an advertised link.
func CanonicalURL(scheme, address string, port int, path string) (string, error) {
	if scheme != "http" && scheme != "https" {
		return "", errors.New("scheme is invalid")
	}
	if path == "" || !strings.HasPrefix(path, "/") || strings.ContainsAny(path, "\r\n") {
		return "", errors.New("path is invalid")
	}
	authority, err := Authority(address, port)
	if err != nil {
		return "", err
	}
	return (&url.URL{Scheme: scheme, Host: authority, Path: path}).String(), nil
}
