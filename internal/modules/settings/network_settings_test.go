package settings

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/config"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/network"
)

func settingsIP(t *testing.T, value string) net.Addr {
	t.Helper()
	ip, cidr, err := net.ParseCIDR(value + "/32")
	if err != nil {
		t.Fatal(err)
	}
	cidr.IP = ip
	return cidr
}

func TestSettingsConfiguredAndEffectiveLANAddressSemantics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	module, err := New(config.SettingsConfig{StorePath: path}, nil)
	if err != nil {
		t.Fatal(err)
	}
	interfaces := []network.Interface{{Name: "Ethernet", Flags: net.FlagUp, Addrs: []net.Addr{settingsIP(t, "192.168.1.20"), settingsIP(t, "192.168.1.21")}}}
	resolver := network.NewResolver("0.0.0.0", func() ([]network.Interface, error) { return interfaces, nil })
	module.SetNetworkResolver(resolver, "http", 38899)
	mux := http.NewServeMux()
	module.Routes(mux)

	get := func() SettingsView {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "http://attacker.example/api/v1/settings", nil)
		request.RemoteAddr = "127.0.0.1:1234"
		recorder := httptest.NewRecorder()
		mux.ServeHTTP(recorder, request)
		if recorder.Code != http.StatusOK {
			t.Fatalf("settings GET status=%d body=%s", recorder.Code, recorder.Body.String())
		}
		var view SettingsView
		if err := json.Unmarshal(recorder.Body.Bytes(), &view); err != nil {
			t.Fatal(err)
		}
		return view
	}

	auto := get()
	if auto.LANAddress != "" || auto.ConfiguredLANAddress != "" || auto.EffectiveLANAddress != "192.168.1.20" || auto.LANSelectionState != "auto" || !auto.LANAddressAvailable {
		t.Fatalf("automatic selection semantics are incorrect: %#v", auto)
	}

	payload := map[string]any{
		"version": 1, "lan_address": "192.168.1.21", "effective_lan_address": "attacker.example",
		"lan_address_candidates": []any{"attacker.example"}, "auto_accept": true,
	}
	body, _ := json.Marshal(payload)
	request := httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewReader(body))
	request.RemoteAddr = "127.0.0.1:1234"
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("settings PUT status=%d body=%s", recorder.Code, recorder.Body.String())
	}
	configured := get()
	if configured.LANAddress != "192.168.1.21" || configured.ConfiguredLANAddress != "192.168.1.21" || configured.EffectiveLANAddress != "192.168.1.21" || configured.LANSelectionState != "configured" || !configured.LANAddressValid {
		t.Fatalf("explicit selection semantics are incorrect: %#v", configured)
	}
	reloaded, err := NewStore(path)
	if err != nil {
		t.Fatal(err)
	}
	if reloaded.Get().LANAddress != "192.168.1.21" {
		t.Fatalf("explicit LAN selection was not persisted: %#v", reloaded.Get())
	}
	stored, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(stored, []byte("effective_lan_address")) || bytes.Contains(stored, []byte("lan_address_candidates")) {
		t.Fatalf("dynamic settings fields were persisted: %s", stored)
	}

	interfaces[0].Addrs = []net.Addr{settingsIP(t, "192.168.1.20")}
	fallback := get()
	if fallback.LANAddress != "192.168.1.21" || fallback.ConfiguredLANAddress != "192.168.1.21" || fallback.EffectiveLANAddress != "192.168.1.20" || fallback.LANSelectionState != "fallback" || fallback.LANAddressValid || fallback.LANBaseURL != "http://192.168.1.20:38899" || fallback.LANAddressNotice == "" {
		t.Fatalf("disappeared selection did not expose safe fallback: %#v", fallback)
	}

	invalidBody, _ := json.Marshal(map[string]any{"version": 1, "lan_address": "192.168.1.99"})
	request = httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewReader(invalidBody))
	request.RemoteAddr = "127.0.0.1:1234"
	recorder = httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("non-candidate address was accepted: %d %s", recorder.Code, recorder.Body.String())
	}

	runtimeInvalid := httptest.NewRequest(http.MethodPut, "/api/v1/settings/runtime", bytes.NewReader(invalidBody))
	runtimeInvalid.RemoteAddr = "127.0.0.1:1234"
	runtimeRecorder := httptest.NewRecorder()
	mux.ServeHTTP(runtimeRecorder, runtimeInvalid)
	if runtimeRecorder.Code != http.StatusBadRequest {
		t.Fatalf("non-candidate address was accepted on runtime endpoint: %d %s", runtimeRecorder.Code, runtimeRecorder.Body.String())
	}
}

func TestSettingsNoEligibleLANAddressIsExplicitlyRestricted(t *testing.T) {
	module, err := New(config.SettingsConfig{StorePath: filepath.Join(t.TempDir(), "settings.json")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	resolver := network.NewResolver("0.0.0.0", func() ([]network.Interface, error) {
		return []network.Interface{{Name: "Ethernet", Flags: net.FlagUp, Addrs: []net.Addr{settingsIP(t, "127.0.0.1"), settingsIP(t, "169.254.1.8")}}}, nil
	})
	module.SetNetworkResolver(resolver, "http", 38899)
	mux := http.NewServeMux()
	module.Routes(mux)
	request := httptest.NewRequest(http.MethodGet, "/api/v1/settings", nil)
	request.RemoteAddr = "127.0.0.1:1234"
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("restricted settings GET status=%d", recorder.Code)
	}
	var view SettingsView
	if err := json.Unmarshal(recorder.Body.Bytes(), &view); err != nil {
		t.Fatal(err)
	}
	if view.LANAddressAvailable || view.EffectiveLANAddress != "" || view.LANBaseURL != "" || view.LANAddressNotice == "" || len(view.LANAddressCandidates) != 0 {
		t.Fatalf("no-address state is not explicit: %#v", view)
	}
}
