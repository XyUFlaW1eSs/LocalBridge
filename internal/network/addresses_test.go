package network

import (
	"net"
	"reflect"
	"testing"
)

func ipNet(t *testing.T, value string) net.Addr {
	t.Helper()
	ip, network, err := net.ParseCIDR(value + "/32")
	if err != nil {
		t.Fatal(err)
	}
	network.IP = ip
	return network
}

func TestDiscoverFiltersAndRanksLANAddresses(t *testing.T) {
	interfaces := []Interface{
		{Name: "Ethernet", Flags: net.FlagUp, Addrs: []net.Addr{ipNet(t, "192.168.50.20"), ipNet(t, "169.254.50.20"), ipNet(t, "127.0.0.1"), ipNet(t, "0.0.0.0"), ipNet(t, "224.0.0.1")}},
		{Name: "Wi-Fi", Flags: net.FlagUp, Addrs: []net.Addr{ipNet(t, "8.8.8.8")}},
		{Name: "Radmin VPN", Flags: net.FlagUp, Addrs: []net.Addr{ipNet(t, "10.0.0.2")}},
		{Name: "Tailscale", Flags: net.FlagUp, Addrs: []net.Addr{ipNet(t, "10.0.0.3")}},
		{Name: "Office Tunnel", Flags: net.FlagUp, Addrs: []net.Addr{ipNet(t, "10.0.0.4")}},
		{Name: "Disabled", Flags: net.FlagBroadcast, Addrs: []net.Addr{ipNet(t, "192.168.50.99")}},
	}
	candidates, err := Discover(func() ([]Interface, error) { return interfaces, nil })
	if err != nil {
		t.Fatal(err)
	}
	addresses := make([]string, 0, len(candidates))
	for _, candidate := range candidates {
		addresses = append(addresses, candidate.Address)
	}
	if !reflect.DeepEqual(addresses, []string{"192.168.50.20", "8.8.8.8", "10.0.0.4", "10.0.0.2", "10.0.0.3"}) {
		t.Fatalf("unexpected candidates/order: %#v", candidates)
	}
	if candidates[0].Virtual || !candidates[2].Virtual || !candidates[3].Virtual || !candidates[4].Virtual {
		t.Fatalf("virtual interface classification is incorrect: %#v", candidates)
	}
}

func TestResolverPersistsExplicitSelectionAndFallsBackWhenMissing(t *testing.T) {
	interfaces := []Interface{{Name: "Ethernet", Flags: net.FlagUp, Addrs: []net.Addr{ipNet(t, "192.168.1.25")}}, {Name: "Wi-Fi", Flags: net.FlagUp, Addrs: []net.Addr{ipNet(t, "192.168.1.26")}}}
	resolver := NewResolver("0.0.0.0", func() ([]Interface, error) { return interfaces, nil })
	selected, err := resolver.Resolve("192.168.1.26", "http", 38899)
	if err != nil {
		t.Fatal(err)
	}
	if selected.Selected.Address != "192.168.1.26" || selected.BaseURL != "http://192.168.1.26:38899" {
		t.Fatalf("explicit selection was not used: %#v", selected)
	}
	interfaces = interfaces[:1]
	fallback, err := resolver.Resolve("192.168.1.26", "http", 38899)
	if err != nil {
		t.Fatal(err)
	}
	if fallback.Selected.Address != "192.168.1.25" || fallback.BaseURL != "http://192.168.1.25:38899" {
		t.Fatalf("missing selection did not safely fall back: %#v", fallback)
	}
}

func TestCanonicalURLFormatsIPv4AndIPv6Authorities(t *testing.T) {
	ipv4, err := CanonicalURL("http", "192.168.1.25", 38899, "/share/token")
	if err != nil || ipv4 != "http://192.168.1.25:38899/share/token" {
		t.Fatalf("unexpected IPv4 URL: %q err=%v", ipv4, err)
	}
	ipv6, err := CanonicalURL("https", "fd00::25", 9443, "/receive/token")
	if err != nil || ipv6 != "https://[fd00::25]:9443/receive/token" {
		t.Fatalf("unexpected IPv6 URL: %q err=%v", ipv6, err)
	}
	if _, err := CanonicalURL("http", "192.168.1.25:9999", 38899, "/share/token"); err == nil {
		t.Fatal("address containing a port was accepted")
	}
}

func TestResolverNoEligibleLANAddressIsRestricted(t *testing.T) {
	resolver := NewResolver("0.0.0.0", func() ([]Interface, error) {
		return []Interface{{Name: "Ethernet", Flags: net.FlagUp, Addrs: []net.Addr{ipNet(t, "127.0.0.1"), ipNet(t, "169.254.1.2"), ipNet(t, "224.0.0.1")}}}, nil
	})
	resolution, err := resolver.Resolve("", "http", 38899)
	if err != nil {
		t.Fatal(err)
	}
	if len(resolution.Candidates) != 0 || resolution.Selected.Address != "" || resolution.BaseURL != "" {
		t.Fatalf("restricted resolution was not empty: %#v", resolution)
	}
}
