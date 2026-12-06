package module

import (
	"context"
	"net/http"
	"reflect"
	"testing"
)

type plainTestModule struct {
	name string
}

func (m *plainTestModule) Name() string                { return m.name }
func (m *plainTestModule) Start(context.Context) error { return nil }
func (m *plainTestModule) Stop(context.Context) error  { return nil }
func (m *plainTestModule) Routes(*http.ServeMux)       {}

type metadataTestModule struct {
	plainTestModule
	meta Metadata
}

func (m *metadataTestModule) Metadata() Metadata { return m.meta }

func TestManagerAggregateMetadataDeduplicatesAndPreservesOrder(t *testing.T) {
	mgr := NewManager()

	if err := mgr.Register(&plainTestModule{name: "plain"}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Register(&metadataTestModule{
		plainTestModule: plainTestModule{name: "first"},
		meta: Metadata{
			Capabilities:            []string{"cap.a", " cap.b ", "", "cap.a"},
			PublicPathPrefixes:      []string{"/share/", " ", "/receive/"},
			LocalManagementPaths:    []string{"/api/v1/settings", "/api/v1/clipboard/status"},
			LocalManagementPrefixes: []string{"/api/v1/files/"},
			QuietGetPaths:           []string{"/api/v1/settings", "/api/v1/files/shares"},
			QuietGetPrefixes:        []string{"/quiet/a/"},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Register(&metadataTestModule{
		plainTestModule: plainTestModule{name: "second"},
		meta: Metadata{
			Capabilities:            []string{"cap.b", "cap.c"},
			PublicPathPrefixes:      []string{"/receive/", "/custom/"},
			LocalManagementPaths:    []string{"/api/v1/clipboard/status", "/api/v1/other"},
			LocalManagementPrefixes: []string{"/api/v1/files/", "/api/v1/settings/"},
			QuietGetPaths:           []string{"/api/v1/files/shares", "/api/v1/clipboard/status"},
			QuietGetPrefixes:        []string{"/quiet/a/", "/quiet/b/"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	got := mgr.AggregateMetadata()
	want := Metadata{
		Capabilities:            []string{"cap.a", "cap.b", "cap.c"},
		PublicPathPrefixes:      []string{"/share/", "/receive/", "/custom/"},
		LocalManagementPaths:    []string{"/api/v1/settings", "/api/v1/clipboard/status", "/api/v1/other"},
		LocalManagementPrefixes: []string{"/api/v1/files/", "/api/v1/settings/"},
		QuietGetPaths:           []string{"/api/v1/settings", "/api/v1/files/shares", "/api/v1/clipboard/status"},
		QuietGetPrefixes:        []string{"/quiet/a/", "/quiet/b/"},
	}

	if !reflect.DeepEqual(got, want) {
		t.Fatalf("AggregateMetadata() mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
}

func TestManagerAggregateMetadataEmptyWhenNoProviders(t *testing.T) {
	mgr := NewManager()
	if err := mgr.Register(&plainTestModule{name: "plain"}); err != nil {
		t.Fatal(err)
	}

	got := mgr.AggregateMetadata()
	if len(got.Capabilities) != 0 ||
		len(got.PublicPathPrefixes) != 0 ||
		len(got.LocalManagementPaths) != 0 ||
		len(got.LocalManagementPrefixes) != 0 ||
		len(got.QuietGetPaths) != 0 ||
		len(got.QuietGetPrefixes) != 0 {
		t.Fatalf("expected empty metadata, got %#v", got)
	}
}
