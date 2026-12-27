package plugins

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func enableLoopbackURLsForTest(t *testing.T) {
	t.Helper()
	prev := allowInsecureLoopbackURLsForTest.Swap(true)
	t.Cleanup(func() {
		allowInsecureLoopbackURLsForTest.Store(prev)
	})
}

func buildTestZipBytes(t *testing.T, entries []struct {
	name          string
	body          []byte
	mode          os.FileMode
	externalAttrs uint32
}) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, entry := range entries {
		hdr := &zip.FileHeader{
			Name:   entry.name,
			Method: zip.Deflate,
		}
		if entry.mode != 0 {
			hdr.SetMode(entry.mode)
		}
		if entry.externalAttrs != 0 {
			hdr.ExternalAttrs = entry.externalAttrs
		}
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatalf("CreateHeader(%q): %v", entry.name, err)
		}
		if len(entry.body) > 0 {
			if _, err := w.Write(entry.body); err != nil {
				t.Fatalf("Write(%q): %v", entry.name, err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("Close zip: %v", err)
	}
	return buf.Bytes()
}

func writeTestZipFile(t *testing.T, zipPath string, entries []struct {
	name          string
	body          []byte
	mode          os.FileMode
	externalAttrs uint32
}) string {
	t.Helper()
	data := buildTestZipBytes(t, entries)
	if err := os.WriteFile(zipPath, data, 0o600); err != nil {
		t.Fatalf("WriteFile(%s): %v", zipPath, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func TestValidateSHA256Hex(t *testing.T) {
	validUpper := "  ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789ABCDEF0123456789 \n"
	got, err := ValidateSHA256Hex(validUpper)
	if err != nil {
		t.Fatalf("expected valid sha256, got %v", err)
	}
	if got != strings.ToLower(strings.TrimSpace(validUpper)) {
		t.Fatalf("expected lowercase normalized sha256, got %q", got)
	}

	for _, bad := range []string{"", "abc", strings.Repeat("a", 63), strings.Repeat("z", 64)} {
		if _, err := ValidateSHA256Hex(bad); !errors.Is(err, ErrInvalidSHA256) {
			t.Fatalf("expected ErrInvalidSHA256 for %q, got %v", bad, err)
		}
	}
}

func TestBuildMirroredURLStrictHTTPSAndLoopbackHook(t *testing.T) {
	// Ensure production default rejects http:// including loopback
	allowInsecureLoopbackURLsForTest.Store(false)

	for _, bad := range []string{
		"",
		"http://github.com/XyUFlaW1eSs/LocalBridge/releases/download/v1/a.zip",
		"http://127.0.0.1:8080/a.zip",
		"file:///C:/temp/a.zip",
		"https://user:pass@github.com/a.zip",
	} {
		if _, err := BuildMirroredURL(bad, ""); !errors.Is(err, ErrInvalidRemoteURL) {
			t.Fatalf("expected ErrInvalidRemoteURL for %q, got %v", bad, err)
		}
	}

	for _, badMirror := range []string{
		"http://mirror.example.com",
		"https://mirror.example.com/?q=1",
		"https://user@mirror.example.com",
	} {
		if _, err := BuildMirroredURL("https://github.com/XyUFlaW1eSs/LocalBridge/a.zip", badMirror); !errors.Is(err, ErrInvalidRemoteURL) {
			t.Fatalf("expected ErrInvalidRemoteURL for mirror %q, got %v", badMirror, err)
		}
	}

	mirrored, err := BuildMirroredURL("https://github.com/XyUFlaW1eSs/LocalBridge/a.zip", "https://ghproxy.example.com/")
	if err != nil {
		t.Fatalf("BuildMirroredURL failed: %v", err)
	}
	if mirrored != "https://ghproxy.example.com/https://github.com/XyUFlaW1eSs/LocalBridge/a.zip" {
		t.Fatalf("unexpected mirrored URL: %q", mirrored)
	}
	// Idempotent if already mirrored
	mirroredAgain, err := BuildMirroredURL(mirrored, "https://ghproxy.example.com")
	if err != nil || mirroredAgain != mirrored {
		t.Fatalf("expected idempotent mirrored URL, got %q err=%v", mirroredAgain, err)
	}

	// Test hook allows loopback http:// ONLY for loopback hosts
	enableLoopbackURLsForTest(t)
	if _, err := BuildMirroredURL("http://127.0.0.1:9000/pkg.zip", ""); err != nil {
		t.Fatalf("expected loopback http URL allowed in test mode, got %v", err)
	}
	if _, err := BuildMirroredURL("http://192.168.1.20:9000/pkg.zip", ""); !errors.Is(err, ErrInvalidRemoteURL) {
		t.Fatalf("expected non-loopback http URL rejected even in test mode, got %v", err)
	}
}

func TestSanitizeDiagnosticText(t *testing.T) {
	cases := []struct {
		in      string
		forbid  []string
		require []string
	}{
		{
			in:      `open C:\Users\alice\AppData\Local\Temp\pkg.zip: access is denied`,
			forbid:  []string{`C:\`, "alice", "AppData"},
			require: []string{"[local-path]:", "access is denied"},
		},
		{
			in:      `service mismatch at D:/Program Files/nekodrop/NekoDropService.exe`,
			forbid:  []string{`D:/`, "nekodrop"},
			require: []string{"[local-path]"},
		},
		{
			in:      `unc \\fileserver\share\secret failed`,
			forbid:  []string{`\\fileserver`, "secret"},
			require: []string{"[unc-path]"},
		},
		{
			in:      `unix /Users/bob/pkg.zip and /tmp/run.lock`,
			forbid:  []string{"/Users/bob", "/tmp/run.lock"},
			require: []string{"[local-path]"},
		},
		{
			in:      `download from https://tok:secret@github.com/XyUFlaW1eSs/LocalBridge/releases`,
			forbid:  []string{"tok:secret"},
			require: []string{"https://[redacted]@github.com/XyUFlaW1eSs/LocalBridge/releases"},
		},
	}

	for _, tc := range cases {
		got := SanitizeDiagnosticText(tc.in)
		for _, f := range tc.forbid {
			if strings.Contains(got, f) {
				t.Fatalf("SanitizeDiagnosticText(%q) = %q still contains %q", tc.in, got, f)
			}
		}
		for _, r := range tc.require {
			if !strings.Contains(got, r) {
				t.Fatalf("SanitizeDiagnosticText(%q) = %q missing %q", tc.in, got, r)
			}
		}
	}

	// Sanitized RuntimeStatus guarantees non-nil Warnings and clean strings
	status := sanitizeRuntimeStatus(RuntimeStatus{
		PluginID:       "airdrop",
		ConflictDetail: `found at C:\Program Files\nekodrop\NekoDropService.exe`,
		Notice:         `extracted /tmp/stage`,
	})
	if status.Warnings == nil {
		t.Fatal("expected non-nil Warnings slice")
	}
	if strings.Contains(status.ConflictDetail, `C:\`) || strings.Contains(status.Notice, "/tmp/") {
		t.Fatalf("expected paths scrubbed from RuntimeStatus, got %#v", status)
	}
}

func TestDownloadAndVerifyFilePassAndFailCleanup(t *testing.T) {
	enableLoopbackURLsForTest(t)

	payload := []byte("verified sidecar package content")
	sum := sha256.Sum256(payload)
	validSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/ok.zip":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(payload)
		case "/big.zip":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(bytes.Repeat([]byte("A"), 2048))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Pass case
	destDir := t.TempDir()
	destPath := filepath.Join(destDir, "pkg.zip")
	var progressCalls int
	gotSHA, gotBytes, err := DownloadAndVerifyFile(context.Background(), srv.Client(), srv.URL+"/ok.zip", validSHA, destPath, 1024, func(done, total int64) {
		progressCalls++
	})
	if err != nil {
		t.Fatalf("DownloadAndVerifyFile pass failed: %v", err)
	}
	if gotSHA != validSHA || gotBytes != int64(len(payload)) || progressCalls == 0 {
		t.Fatalf("unexpected download result: sha=%s bytes=%d progress=%d", gotSHA, gotBytes, progressCalls)
	}
	entries, _ := os.ReadDir(destDir)
	if len(entries) != 1 || entries[0].Name() != "pkg.zip" {
		t.Fatalf("expected only pkg.zip in destDir, got %v", entries)
	}

	// SHA-256 mismatch cleanup
	failDir := t.TempDir()
	failPath := filepath.Join(failDir, "bad.zip")
	wrongSHA := strings.Repeat("0", 64)
	if _, _, err := DownloadAndVerifyFile(context.Background(), srv.Client(), srv.URL+"/ok.zip", wrongSHA, failPath, 1024, nil); !errors.Is(err, ErrSHA256Mismatch) {
		t.Fatalf("expected ErrSHA256Mismatch, got %v", err)
	}
	if entries, _ := os.ReadDir(failDir); len(entries) != 0 {
		t.Fatalf("expected zero leftover files after SHA mismatch, got %v", entries)
	}

	// Oversize cleanup
	bigDir := t.TempDir()
	bigPath := filepath.Join(bigDir, "big.zip")
	if _, _, err := DownloadAndVerifyFile(context.Background(), srv.Client(), srv.URL+"/big.zip", "", bigPath, 1024, nil); !errors.Is(err, ErrPackageTooLarge) {
		t.Fatalf("expected ErrPackageTooLarge, got %v", err)
	}
	if entries, _ := os.ReadDir(bigDir); len(entries) != 0 {
		t.Fatalf("expected zero leftover files after oversize failure, got %v", entries)
	}
}

func TestExtractZipSafelySecurity(t *testing.T) {
	tmp := t.TempDir()

	// 1. Valid archive
	goodZip := filepath.Join(tmp, "good.zip")
	writeTestZipFile(t, goodZip, []struct {
		name          string
		body          []byte
		mode          os.FileMode
		externalAttrs uint32
	}{
		{name: "bin/", mode: os.ModeDir | 0o755},
		{name: "bin/tool.exe", body: []byte("hello"), mode: 0o755},
	})
	goodDest := filepath.Join(tmp, "good-out")
	if err := ExtractZipSafely(goodZip, goodDest, ZipExtractOptions{}); err != nil {
		t.Fatalf("expected valid zip extraction to succeed, got %v", err)
	}
	gotBody, err := os.ReadFile(filepath.Join(goodDest, "bin", "tool.exe"))
	if err != nil || string(gotBody) != "hello" {
		t.Fatalf("unexpected extracted content: %q err=%v", gotBody, err)
	}

	// 2. Zip-Slip variants
	for idx, evilName := range []string{
		"../escape.txt",
		"sub/../../escape.txt",
		`..\escape.txt`,
		`C:\escape.txt`,
		"/etc/passwd",
		"sub/\x00evil.txt",
	} {
		zipPath := filepath.Join(tmp, "slip-"+string(rune('a'+idx))+".zip")
		writeTestZipFile(t, zipPath, []struct {
			name          string
			body          []byte
			mode          os.FileMode
			externalAttrs uint32
		}{
			{name: "ok.txt", body: []byte("ok")},
			{name: evilName, body: []byte("pwned")},
		})
		dest := filepath.Join(tmp, "slip-out-"+string(rune('a'+idx)))
		if err := os.MkdirAll(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := ExtractZipSafely(zipPath, dest, ZipExtractOptions{}); !errors.Is(err, ErrInvalidZip) {
			t.Fatalf("expected ErrInvalidZip for %q, got %v", evilName, err)
		}
		if entries, _ := os.ReadDir(dest); len(entries) != 0 {
			t.Fatalf("expected dest untouched after zip-slip %q, got %v", evilName, entries)
		}
	}

	// 3. Symlink rejection (both Go ModeSymlink and raw Unix S_IFLNK external attr)
	symZip1 := filepath.Join(tmp, "sym1.zip")
	writeTestZipFile(t, symZip1, []struct {
		name          string
		body          []byte
		mode          os.FileMode
		externalAttrs uint32
	}{
		{name: "link", body: []byte("/etc/passwd"), mode: os.ModeSymlink | 0o777},
	})
	symDest1 := filepath.Join(tmp, "sym-out-1")
	if err := ExtractZipSafely(symZip1, symDest1, ZipExtractOptions{}); !errors.Is(err, ErrInvalidZip) {
		t.Fatalf("expected ErrInvalidZip for ModeSymlink, got %v", err)
	}

	symZip2 := filepath.Join(tmp, "sym2.zip")
	writeTestZipFile(t, symZip2, []struct {
		name          string
		body          []byte
		mode          os.FileMode
		externalAttrs uint32
	}{
		{name: "unix-link", body: []byte("../../secret"), externalAttrs: uint32(0o120777) << 16},
	})
	symDest2 := filepath.Join(tmp, "sym-out-2")
	if err := ExtractZipSafely(symZip2, symDest2, ZipExtractOptions{}); !errors.Is(err, ErrInvalidZip) {
		t.Fatalf("expected ErrInvalidZip for Unix S_IFLNK, got %v", err)
	}

	// 4. Zip bomb limits (max files, max file bytes, max total bytes)
	bombZip := filepath.Join(tmp, "bomb.zip")
	writeTestZipFile(t, bombZip, []struct {
		name          string
		body          []byte
		mode          os.FileMode
		externalAttrs uint32
	}{
		{name: "a.bin", body: bytes.Repeat([]byte("A"), 512)},
		{name: "b.bin", body: bytes.Repeat([]byte("B"), 512)},
		{name: "c.bin", body: bytes.Repeat([]byte("C"), 512)},
	})
	bombDest := filepath.Join(tmp, "bomb-out")
	if err := ExtractZipSafely(bombZip, bombDest, ZipExtractOptions{MaxFiles: 2}); !errors.Is(err, ErrPackageTooLarge) {
		t.Fatalf("expected ErrPackageTooLarge for MaxFiles, got %v", err)
	}
	if err := ExtractZipSafely(bombZip, bombDest, ZipExtractOptions{MaxFileBytes: 256}); !errors.Is(err, ErrPackageTooLarge) {
		t.Fatalf("expected ErrPackageTooLarge for MaxFileBytes, got %v", err)
	}
	if err := ExtractZipSafely(bombZip, bombDest, ZipExtractOptions{MaxTotalBytes: 1000}); !errors.Is(err, ErrPackageTooLarge) {
		t.Fatalf("expected ErrPackageTooLarge for MaxTotalBytes, got %v", err)
	}
	if _, err := os.Stat(bombDest); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected bombDest not created on extraction errors, got err=%v", err)
	}
}

func TestGenericSidecarRuntimeManagerLifecycle(t *testing.T) {
	enableLoopbackURLsForTest(t)

	tmp := t.TempDir()
	installDir := filepath.Join(tmp, "plugins", "sidecar-tool")
	zipBytes := buildTestZipBytes(t, []struct {
		name          string
		body          []byte
		mode          os.FileMode
		externalAttrs uint32
	}{
		{name: "tool.exe", body: []byte("binary-payload"), mode: 0o755},
	})
	zipSum := sha256.Sum256(zipBytes)
	zipSHA := hex.EncodeToString(zipSum[:])

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/manifest.json" || strings.HasSuffix(r.URL.Path, "/manifest.json"):
			_ = json.NewEncoder(w).Encode(RuntimeManifest{
				SchemaVersion: 1,
				GeneratedAt:   time.Now().UTC().Format(time.RFC3339),
				AppVersion:    "1.0.0",
				Plugins: map[string]RuntimeManifestEntry{
					"sidecar-tool": {
						ID:            "sidecar-tool",
						Name:          "Sidecar Tool",
						RuntimeKind:   RuntimeKindSidecarBinary,
						Version:       "1.2.0",
						MinAppVersion: "1.0.0",
						AssetName:     "sidecar-tool.zip",
						DownloadURL:   srvURL + "/sidecar-tool.zip",
						SizeBytes:     int64(len(zipBytes)),
						SHA256:        zipSHA,
					},
					"future-tool": {
						ID:            "future-tool",
						RuntimeKind:   RuntimeKindSidecarBinary,
						Version:       "2.0.0",
						MinAppVersion: "9.9.0",
						DownloadURL:   srvURL + "/sidecar-tool.zip",
						SHA256:        zipSHA,
					},
				},
			})
		case r.URL.Path == "/sidecar-tool.zip" || strings.HasSuffix(r.URL.Path, "/sidecar-tool.zip"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	mgr, err := NewGenericSidecarRuntimeManager(GenericSidecarConfig{
		Spec: RuntimePackageSpec{
			ID:                 "sidecar-tool",
			RuntimeKind:        RuntimeKindSidecarBinary,
			TargetSubdir:       "plugins/sidecar-tool",
			DefaultManifestURL: srv.URL + "/manifest.json",
			SupportsMirror:     true,
		},
		InstallDir:  installDir,
		EntryBinary: "tool.exe",
		AppVersion:  "1.0.0",
		HTTPClient:  srv.Client(),
	})
	if err != nil {
		t.Fatalf("NewGenericSidecarRuntimeManager failed: %v", err)
	}

	// 1. Initially not_installed
	st, err := mgr.Status(context.Background())
	if err != nil || st.State != RuntimeStateNotInstalled || st.Warnings == nil {
		t.Fatalf("unexpected initial status: %#v err=%v", st, err)
	}

	// 2. Bundled payload without metadata -> bundled_uninitialized -> Provision -> ready
	if err := os.MkdirAll(installDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(installDir, "tool.exe"), []byte("bundled"), 0o755); err != nil {
		t.Fatal(err)
	}
	st, err = mgr.Status(context.Background())
	if err != nil || st.State != RuntimeStateBundledUninitialized || !st.CanProvision {
		t.Fatalf("expected bundled_uninitialized, got %#v err=%v", st, err)
	}
	st, err = mgr.Provision(context.Background(), RuntimeProvisionOptions{})
	if err != nil || st.State != RuntimeStateReady || !st.ManagedByLocalBridge || st.Source != "bundled" {
		t.Fatalf("expected ready after provision, got %#v err=%v", st, err)
	}

	// 3. Uninstall keeping files -> bundled_uninitialized -> Repair -> ready
	st, err = mgr.Uninstall(context.Background(), RuntimeUninstallOptions{DeleteFiles: false})
	if err != nil || st.State != RuntimeStateBundledUninitialized {
		t.Fatalf("expected bundled_uninitialized after metadata-only uninstall, got %#v err=%v", st, err)
	}
	st, err = mgr.Repair(context.Background())
	if err != nil || st.State != RuntimeStateReady {
		t.Fatalf("expected ready after repair, got %#v err=%v", st, err)
	}

	// 4. Uninstall deleting files -> not_installed
	st, err = mgr.Uninstall(context.Background(), RuntimeUninstallOptions{DeleteFiles: true})
	if err != nil || st.State != RuntimeStateNotInstalled {
		t.Fatalf("expected not_installed after DeleteFiles uninstall, got %#v err=%v", st, err)
	}

	// 5. StartDownload via manifest + mirror -> wait for completion -> ready
	st, err = mgr.StartDownload(context.Background(), RuntimeDownloadRequest{
		ManifestURL: srv.URL + "/manifest.json",
		MirrorBase:  srv.URL + "/mirror",
	})
	if err != nil {
		t.Fatalf("StartDownload failed: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		st, _ = mgr.Status(context.Background())
		if st.State == RuntimeStateReady && st.InstalledVersion == "1.2.0" {
			break
		}
		if st.Progress.Error != "" {
			t.Fatalf("async download failed: %s", st.Progress.Error)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if st.State != RuntimeStateReady || st.InstalledVersion != "1.2.0" || st.Source != "downloaded" {
		t.Fatalf("expected ready downloaded 1.2.0, got %#v", st)
	}

	// 6. ImportZip SHA mismatch rejected; valid SHA succeeds
	localZip := filepath.Join(tmp, "local.zip")
	if err := os.WriteFile(localZip, zipBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.ImportZip(context.Background(), localZip, strings.Repeat("f", 64)); !errors.Is(err, ErrSHA256Mismatch) {
		t.Fatalf("expected ErrSHA256Mismatch on ImportZip, got %v", err)
	}
	st, err = mgr.ImportZip(context.Background(), localZip, zipSHA)
	if err != nil || st.State != RuntimeStateReady {
		t.Fatalf("expected ImportZip success, got %#v err=%v", st, err)
	}

	// 7. Incompatible min_app_version rejected
	incompatMgr, err := NewGenericSidecarRuntimeManager(GenericSidecarConfig{
		Spec: RuntimePackageSpec{
			ID:                 "future-tool",
			RuntimeKind:        RuntimeKindSidecarBinary,
			TargetSubdir:       "plugins/future-tool",
			DefaultManifestURL: srv.URL + "/manifest.json",
		},
		InstallDir: filepath.Join(tmp, "plugins", "future-tool"),
		AppVersion: "1.0.0",
		HTTPClient: srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := incompatMgr.StartDownload(context.Background(), RuntimeDownloadRequest{}); !errors.Is(err, ErrRuntimeIncompatible) {
		t.Fatalf("expected ErrRuntimeIncompatible, got %v", err)
	}
}
