package main

import (
	_ "embed"
	"encoding/json"
	"flag"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/brand"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/native"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/paths"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/privservice"
	"github.com/XyUFlaW1eSs/LocalBridge/internal/version"
)

//go:embed ui.html
var wizardHTML []byte

func main() {
	silent := flag.Bool("silent", false, "run unattended silent installation or uninstallation")
	uninstall := flag.Bool("uninstall", false, "uninstall mode")
	installDirFlag := flag.String("install-dir", "", "installation directory")
	receiveDirFlag := flag.String("receive-dir", "", "default file receive directory")
	autoSaveFlag := flag.Bool("auto-save", true, "automatically save received files to receive-dir")
	regServiceFlag := flag.Bool("register-service", false, "register PrismDock privilege service")
	serviceModeFlag := flag.String("service-mode", privservice.StartupModeAuto, "privilege service startup mode: auto|on_demand")
	autoStartFlag := flag.Bool("auto-start", false, "enable app autostart")
	contextMenuFlag := flag.Bool("context-menu", true, "enable Explorer context menu")
	desktopShortcutFlag := flag.Bool("desktop-shortcut", true, "create Desktop shortcut")
	startMenuShortcutFlag := flag.Bool("start-menu-shortcut", true, "create Start Menu shortcut")
	removeDataFlag := flag.Bool("remove-data", false, "remove user profile data during uninstall")
	payloadZipFlag := flag.String("payload", "", "optional external payload zip path (defaults to self)")
	flag.Parse()

	selfExe, _ := os.Executable()
	payloadPath := strings.TrimSpace(*payloadZipFlag)
	if payloadPath == "" {
		payloadPath = selfExe
	}

	b := brand.Default()
	meta := SetupMeta{
		AppName:    b.AppName,
		BrandID:    b.ID,
		Version:    version.Value,
		Variant:    "standard",
		MainExe:    "prismdock.exe",
		ServiceExe: "prismdock-service.exe",
	}
	if !*uninstall {
		if _, f, loadedMeta, err := openPayloadArchive(payloadPath); err == nil {
			_ = f.Close()
			meta = loadedMeta
			if meta.AppName != "" {
				b = brand.SetCurrent(brand.Merge(b, brand.Brand{ID: meta.BrandID, AppName: meta.AppName}))
			}
		}
	}

	if *silent {
		if *uninstall {
			if err := executeUninstall(UninstallRequest{
				InstallDir: strings.TrimSpace(*installDirFlag),
				RemoveData: *removeDataFlag,
			}); err != nil {
				fmt.Fprintf(os.Stderr, "uninstall failed: %v\n", err)
				os.Exit(1)
			}
			fmt.Println("uninstall completed")
			return
		}
		targetDir := strings.TrimSpace(*installDirFlag)
		if targetDir == "" {
			targetDir = defaultInstallDir(b)
		}
		res := executeInstall(payloadPath, selfExe, InstallRequest{
			InstallDir:          targetDir,
			ReceiveDir:          strings.TrimSpace(*receiveDirFlag),
			AutoSaveReceiveDir:  *autoSaveFlag,
			RegisterService:     *regServiceFlag,
			ServiceStartupMode:  *serviceModeFlag,
			AutoStart:           *autoStartFlag,
			ExplorerContextMenu: *contextMenuFlag,
			DesktopShortcut:     *desktopShortcutFlag,
			StartMenuShortcut:   *startMenuShortcutFlag,
		}, nil)
		if !res.OK {
			fmt.Fprintf(os.Stderr, "install failed: %s\n", res.Error)
			os.Exit(1)
		}
		fmt.Printf("installed %s to %s (%d files)\n", b.AppName, res.InstallDir, res.FilesWritten)
		return
	}

	// Graphical WebView2 setup wizard backed by a local loopback HTTP controller.
	var progMu sync.Mutex
	progPct := 0
	progMsg := ""
	setProgress := func(pct int, msg string) {
		progMu.Lock()
		progPct = pct
		progMsg = msg
		progMu.Unlock()
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintf(os.Stderr, "setup server failed: %v\n", err)
		os.Exit(1)
	}
	defer ln.Close()

	layout := paths.Resolve(filepath.Dir(selfExe), b.DataDirName)
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(wizardHTML)
	})
	mux.HandleFunc("/api/init", func(w http.ResponseWriter, r *http.Request) {
		defInst := strings.TrimSpace(*installDirFlag)
		if defInst == "" {
			defInst = defaultInstallDir(b)
		}
		defRecv := strings.TrimSpace(*receiveDirFlag)
		if defRecv == "" {
			defRecv = layout.DefaultReceiveDir
		}
		writeSetupJSON(w, map[string]any{
			"app_name":            b.AppName,
			"version":             meta.Version,
			"variant":             meta.Variant,
			"uninstall_mode":      *uninstall,
			"default_install_dir": defInst,
			"default_receive_dir": defRecv,
			"user_data_dir":       layout.RootDir,
		})
	})
	mux.HandleFunc("/api/pick-folder", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Title   string `json:"title"`
			Initial string `json:"initial"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		p, ok, err := native.PickFolder(body.Title, body.Initial)
		if err != nil {
			writeSetupJSON(w, map[string]any{"selected": false, "error": err.Error()})
			return
		}
		writeSetupJSON(w, map[string]any{"selected": ok, "path": p})
	})
	mux.HandleFunc("/api/progress", func(w http.ResponseWriter, r *http.Request) {
		progMu.Lock()
		p, m := progPct, progMsg
		progMu.Unlock()
		writeSetupJSON(w, map[string]any{"percent": p, "message": m})
	})
	mux.HandleFunc("/api/install", func(w http.ResponseWriter, r *http.Request) {
		var req InstallRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeSetupJSON(w, InstallResult{OK: false, Error: "参数格式无效"})
			return
		}
		res := executeInstall(payloadPath, selfExe, req, setProgress)
		writeSetupJSON(w, res)
	})
	mux.HandleFunc("/api/uninstall", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RemoveData bool `json:"remove_data"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		err := executeUninstall(UninstallRequest{
			InstallDir: strings.TrimSpace(*installDirFlag),
			RemoveData: body.RemoveData,
		})
		if err != nil {
			writeSetupJSON(w, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeSetupJSON(w, map[string]any{"ok": true})
	})
	mux.HandleFunc("/api/launch-and-close", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Exe string `json:"exe"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if strings.TrimSpace(body.Exe) != "" {
			_ = launchInstalledApp(body.Exe)
		}
		writeSetupJSON(w, map[string]any{"ok": true})
		go os.Exit(0)
	})
	mux.HandleFunc("/api/close", func(w http.ResponseWriter, r *http.Request) {
		writeSetupJSON(w, map[string]any{"ok": true})
		go os.Exit(0)
	})

	srv := &http.Server{Handler: mux}
	go func() { _ = srv.Serve(ln) }()

	title := b.AppName + " 安装向导"
	if *uninstall {
		title = b.AppName + " 卸载向导"
	}
	url := fmt.Sprintf("http://%s/", ln.Addr().String())
	_ = runWizardWindow(title, url, func() { os.Exit(0) })
}

func writeSetupJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}
