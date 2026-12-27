package airdrop

import (
	"bufio"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/hmac"
	"crypto/md5"
	"crypto/rsa"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/x509"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"hash"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// AppleIdentityStatus describes the current Apple ID / Mac AirDrop identity and sign-in progress.
type AppleIdentityStatus struct {
	Present          bool       `json:"present"`
	Source           string     `json:"source,omitempty"`
	Account          string     `json:"account,omitempty"`
	Region           string     `json:"region,omitempty"`
	CountryCode      string     `json:"country_code,omitempty"`
	CertificateUntil *time.Time `json:"certificate_until,omitempty"`
	ContactCount     int        `json:"contact_count"`
	CanSignIn        bool       `json:"can_sign_in"`
	HasLocalState    bool       `json:"has_local_state"`
	SignInState      string     `json:"signin_state"` // idle | working | need_code | done | later | error
	SignInSent       bool       `json:"signin_sent,omitempty"`
	SignInMethod     string     `json:"signin_method,omitempty"` // device | sms
	SignInMessage    string     `json:"signin_message,omitempty"`
	SignInError      string     `json:"signin_error,omitempty"`
	DownloadProgress int        `json:"download_progress,omitempty"`
	Pending          bool       `json:"pending,omitempty"`
}

// AppleSignInOptions configures optional region, calling code, and GSA client profile headers for Apple ID sign-in.
type AppleSignInOptions struct {
	Region        string `json:"region,omitempty"`         // "cn" (China mainland) | "global" (non-China)
	CountryCode   string `json:"country_code,omitempty"`   // Optional calling code digits (e.g. "86", "1", "852", "81")
	ClientProfile string `json:"client_profile,omitempty"` // "" / "auto" | "macos-akd" | "macos-akd-27" | "icloud-15" | "itunes"
	ClientInfo    string `json:"client_info,omitempty"`    // Optional custom APPLEID_CLIENT_INFO header
	UserAgent     string `json:"user_agent,omitempty"`     // Optional custom APPLEID_USER_AGENT header
}

// MacImportRequest describes inputs for importing a Mac-extracted AirDrop certificate bundle.
type MacImportRequest struct {
	Folder       string `json:"folder"`
	Passphrase   string `json:"passphrase,omitempty"`
	ContactsFile string `json:"contacts_file,omitempty"`
}

// AppleIDError carries a machine-readable error code for Mac import and Apple ID operations.
type AppleIDError struct {
	Code    string
	Message string
}

func (e *AppleIDError) Error() string {
	return e.Message
}

// AppleIDManager manages NekoDrop-compatible Apple AirDrop certificate identities and Apple ID sign-in.
type AppleIDManager interface {
	IdentityDir() string
	Status(appleIDExe string) AppleIdentityStatus
	StartSignIn(appleIDExe, email, password string, opts AppleSignInOptions, onChange func()) error
	SubmitCode(code string) error
	CancelSignIn() error
	Refresh(appleIDExe string) (AppleIdentityStatus, error)
	SignOut(appleIDExe string) error
	ImportMac(req MacImportRequest) (AppleIdentityStatus, error)
	ImportContacts(vcfPath string) (AppleIdentityStatus, error)
	ImportContactsData(data []byte) (AppleIdentityStatus, error)
}

const (
	contactHashFileName = "contact_hashes.txt"
	certDerFileName     = "certificate.der"
	intermDerFileName   = "intermediate.der"
	keyPk8DerFileName   = "key.pk8.der"
	recordCmsFileName   = "validation_record.cms"
	sourceTxtFileName   = "source.txt"
	accountTxtFileName  = "account.txt"
	regionTxtFileName   = "region.txt"
)

type defaultAppleIDManager struct {
	outDir       string
	localAppData string
	logger       *slog.Logger
	now          func() time.Time
	cmdFn        func(ctx context.Context, exe string, args ...string) *exec.Cmd

	writerMu sync.Mutex // serializes disk mutations (sign-in, refresh, import, signout)

	mu               sync.Mutex
	signInState      string
	signInSent       bool
	signInMethod     string
	signInMessage    string
	signInError      string
	downloadProgress int
	pending          bool
	activeCancel     context.CancelFunc
	activeToolDir    string
	codeCh           chan string
	signInRunning    bool
}

// NewAppleIDManager creates the default NekoDrop-compatible Apple identity manager.
func NewAppleIDManager(logger *slog.Logger) AppleIDManager {
	localApp := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	base := localApp
	if base == "" {
		if cfgDir, err := os.UserConfigDir(); err == nil {
			base = cfgDir
		} else {
			base = os.TempDir()
		}
	}
	return NewAppleIDManagerAt(filepath.Join(base, "nekodrop", "appleid"), localApp, logger)
}

// NewAppleIDManagerAt creates an Apple identity manager rooted at a specific directory (isolated for tests).
func NewAppleIDManagerAt(outDir, localAppData string, logger *slog.Logger) AppleIDManager {
	if logger == nil {
		logger = slog.Default()
	}
	return &defaultAppleIDManager{
		outDir:       filepath.Clean(outDir),
		localAppData: strings.TrimSpace(localAppData),
		logger:       logger,
		now:          func() time.Time { return time.Now().UTC() },
		cmdFn:        exec.CommandContext,
		signInState:  "idle",
	}
}

func (m *defaultAppleIDManager) IdentityDir() string {
	return filepath.Join(m.outDir, "identity")
}

func (m *defaultAppleIDManager) logFile() string {
	return filepath.Join(m.outDir, "appleid.log")
}

func (m *defaultAppleIDManager) presentOnDisk() bool {
	dir := m.IdentityDir()
	for _, name := range []string{certDerFileName, keyPk8DerFileName, recordCmsFileName} {
		if !isRegularFile(filepath.Join(dir, name)) {
			return false
		}
	}
	return true
}

func (m *defaultAppleIDManager) readIdentityText(name string) string {
	data, err := os.ReadFile(filepath.Join(m.IdentityDir(), name))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(data))
}

func (m *defaultAppleIDManager) certificateUntil() *time.Time {
	der, err := os.ReadFile(filepath.Join(m.IdentityDir(), certDerFileName))
	if err != nil {
		return nil
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil
	}
	t := cert.NotAfter.UTC()
	return &t
}

func (m *defaultAppleIDManager) contactCount() int {
	data, err := os.ReadFile(filepath.Join(m.IdentityDir(), contactHashFileName))
	if err != nil {
		return 0
	}
	count := 0
	for _, line := range strings.Split(string(data), "\n") {
		if len(strings.TrimSpace(line)) == 64 {
			count++
		}
	}
	return count
}

func (m *defaultAppleIDManager) hasLocalState() bool {
	if _, err := os.Stat(m.outDir); err == nil {
		return true
	}
	if m.localAppData != "" {
		if _, err := os.Stat(filepath.Join(m.localAppData, "WirDrop", "device.txt")); err == nil {
			return true
		}
	}
	return false
}

func (m *defaultAppleIDManager) Status(appleIDExe string) AppleIdentityStatus {
	present := m.presentOnDisk()
	var source, account string
	var certUntil *time.Time
	var contacts int
	if present {
		source = m.readIdentityText(sourceTxtFileName)
		account = m.readIdentityText(accountTxtFileName)
		certUntil = m.certificateUntil()
		contacts = m.contactCount()
	}
	region, countryCode := m.loadRegionPreference()

	m.mu.Lock()
	st := AppleIdentityStatus{
		Present:          present,
		Source:           source,
		Account:          account,
		Region:           region,
		CountryCode:      countryCode,
		CertificateUntil: certUntil,
		ContactCount:     contacts,
		CanSignIn:        strings.TrimSpace(appleIDExe) != "" && isRegularFile(appleIDExe),
		HasLocalState:    m.hasLocalState(),
		SignInState:      m.signInState,
		SignInSent:       m.signInSent,
		SignInMethod:     m.signInMethod,
		SignInMessage:    m.signInMessage,
		SignInError:      m.signInError,
		DownloadProgress: m.downloadProgress,
		Pending:          m.pending,
	}
	m.mu.Unlock()
	if st.SignInState == "" {
		st.SignInState = "idle"
	}
	return st
}

func (m *defaultAppleIDManager) StartSignIn(appleIDExe, email, password string, opts AppleSignInOptions, onChange func()) error {
	region, cc := resolveAppleRegionAndCC(opts.Region, opts.CountryCode)
	cleanEmail := normalizeAppleAccount(email, region)
	if cleanEmail == "" || password == "" {
		return &AppleIDError{Code: "missing_credentials", Message: "请输入 Apple ID 和密码"}
	}
	exe := strings.TrimSpace(appleIDExe)
	if exe == "" || !isRegularFile(exe) {
		return &AppleIDError{Code: "no_tool", Message: "未找到 appleid.exe（请确认 NekoDrop 运行时目录包含 appleid/appleid.exe）"}
	}

	if !m.writerMu.TryLock() {
		return &AppleIDError{Code: "busy", Message: "正在执行证书或登录操作，请稍候"}
	}

	_ = m.saveRegionPreference(region, cc)
	clientInfo, userAgent := resolveAppleClientHeaders(opts)
	envOpts := appleIDEnvOptions{
		CountryCode: cc,
		ClientInfo:  clientInfo,
		UserAgent:   userAgent,
	}

	ctx, cancel := context.WithCancel(context.Background())
	codeCh := make(chan string, 1)

	m.mu.Lock()
	m.signInRunning = true
	m.activeCancel = cancel
	m.activeToolDir = filepath.Dir(exe)
	m.codeCh = codeCh
	m.signInState = "working"
	m.signInSent = false
	m.signInMethod = ""
	m.signInMessage = "正在连接 Apple ID 登录服务…"
	m.signInError = ""
	m.downloadProgress = 0
	m.pending = false
	m.mu.Unlock()

	if onChange != nil {
		onChange()
	}

	go func() {
		defer m.writerMu.Unlock()
		defer func() {
			cancel()
			m.mu.Lock()
			m.signInRunning = false
			m.activeCancel = nil
			m.activeToolDir = ""
			m.codeCh = nil
			m.mu.Unlock()
		}()

		errMsg, pending, cancelled := m.runSignInWithAdiRetry(ctx, exe, cleanEmail, password, envOpts, codeCh, onChange)
		// Clear plaintext password string reference from this frame
		password = ""

		if cancelled {
			m.mu.Lock()
			m.signInState = "idle"
			m.signInMessage = ""
			m.signInError = ""
			m.downloadProgress = 0
			m.mu.Unlock()
			if onChange != nil {
				onChange()
			}
			return
		}

		if errMsg != "" {
			m.mu.Lock()
			m.signInState = "error"
			m.signInError = explainAppleIDFailure(errMsg)
			m.signInMessage = ""
			m.downloadProgress = 0
			m.mu.Unlock()
			if onChange != nil {
				onChange()
			}
			return
		}

		if !pending || !m.presentOnDisk() {
			dir := m.IdentityDir()
			if err := os.MkdirAll(dir, 0o700); err == nil {
				_ = writeFileAtomic(filepath.Join(dir, sourceTxtFileName), []byte("appleid"), 0o600)
				_ = writeFileAtomic(filepath.Join(dir, accountTxtFileName), []byte(cleanEmail), 0o600)
			}
		}

		m.mu.Lock()
		if pending {
			m.signInState = "later"
			m.pending = true
			m.signInMessage = "已提交验证，Apple 正在签发 AirDrop 证书，请稍后刷新证书。"
		} else {
			m.signInState = "done"
			m.pending = false
			m.signInMessage = "Apple ID 登录成功，已获取 AirDrop 证书。"
		}
		m.signInError = ""
		m.downloadProgress = 0
		m.mu.Unlock()

		if onChange != nil {
			onChange()
		}
	}()

	return nil
}

func (m *defaultAppleIDManager) runSignInWithAdiRetry(ctx context.Context, exe, email, password string, envOpts appleIDEnvOptions, codeCh <-chan string, onChange func()) (errMsg string, pending bool, cancelled bool) {
	errMsg, pending, cancelled = m.runSignInOnce(ctx, exe, email, password, envOpts, codeCh, onChange)
	if cancelled {
		return "", false, true
	}
	if strings.Contains(errMsg, "-22410") {
		if moved := moveStaleAdiWindows(m.now()); moved != "" {
			m.mu.Lock()
			m.signInState = "working"
			m.signInMessage = "检测到旧版 ADI 状态，已备份并重试登录…"
			m.signInError = ""
			m.mu.Unlock()
			if onChange != nil {
				onChange()
			}
			return m.runSignInOnce(ctx, exe, email, password, envOpts, codeCh, onChange)
		}
	}
	return errMsg, pending, cancelled
}

func (m *defaultAppleIDManager) runSignInOnce(ctx context.Context, exe, email, password string, envOpts appleIDEnvOptions, codeCh <-chan string, onChange func()) (errMsg string, pending bool, cancelled bool) {
	if err := os.MkdirAll(m.outDir, 0o700); err != nil {
		return fmt.Sprintf("创建证书目录失败: %v", err), false, false
	}

	cmd := m.cmdFn(ctx, exe, "--json")
	cmd.Dir = filepath.Dir(exe)
	hideCommandWindow(cmd)
	cmd.Env = m.appleIDEnv(cmd.Env, envOpts)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return fmt.Sprintf("启动登录工具失败: %v", err), false, false
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return fmt.Sprintf("读取登录输出失败: %v", err), false, false
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return fmt.Sprintf("无法启动 appleid.exe: %v", err), false, false
	}

	// Send initial credentials once over stdin; never persisted or logged.
	// Disable HTML escaping so characters like '&', '<', '>' in passwords are sent verbatim.
	var initBuf bytes.Buffer
	initEnc := json.NewEncoder(&initBuf)
	initEnc.SetEscapeHTML(false)
	if err := initEnc.Encode(map[string]string{
		"email":    email,
		"password": password,
		"model":    "MacBookPro18,3",
	}); err != nil {
		_ = stdin.Close()
		_ = cmd.Wait()
		return "构造登录请求失败", false, false
	}
	initPayload := initBuf.Bytes()
	if _, err := stdin.Write(initPayload); err != nil {
		clear(initPayload)
		_ = stdin.Close()
		_ = cmd.Wait()
		return "写入登录凭据失败", false, false
	}
	clear(initPayload)

	var (
		outcomeSet bool
		outcomeErr string
		isPending  bool
	)

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 16*1024), 256*1024)
	for scanner.Scan() {
		if ctx.Err() != nil {
			_ = stdin.Close()
			stopAppleIDHelpers(filepath.Dir(exe))
			if cmd.Process != nil {
				_ = cmd.Process.Kill()
			}
			_ = cmd.Wait()
			return "", false, true
		}
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var ev struct {
			Ev     string  `json:"ev"`
			Msg    string  `json:"msg"`
			Sent   bool    `json:"sent"`
			Method string  `json:"method"`
			Done   float64 `json:"done"`
			Total  float64 `json:"total"`
		}
		if json.Unmarshal([]byte(line), &ev) != nil {
			continue
		}

		switch ev.Ev {
		case "status":
			m.mu.Lock()
			m.signInState = "working"
			m.signInMessage = translateAppleIDProgress(ev.Msg)
			m.downloadProgress = 0
			m.mu.Unlock()
			if onChange != nil {
				onChange()
			}
		case "progress":
			pct := 0
			msg := "正在下载 Apple 登录组件…"
			if ev.Total > 0 {
				pct = int((ev.Done * 100) / ev.Total)
				if pct > 100 {
					pct = 100
				}
				if pct < 0 {
					pct = 0
				}
				msg = fmt.Sprintf("正在下载 Apple 登录组件（%d%% · %.0f / %.0f MB）", pct, ev.Done/1048576, ev.Total/1048576)
			} else if ev.Done > 0 {
				msg = fmt.Sprintf("正在下载 Apple 登录组件（%.0f MB）", ev.Done/1048576)
			}
			m.mu.Lock()
			m.signInState = "working"
			m.downloadProgress = pct
			m.signInMessage = msg
			m.mu.Unlock()
			if onChange != nil {
				onChange()
			}
		case "need_code":
			method := strings.ToLower(strings.TrimSpace(ev.Method))
			if method != "sms" && method != "device" {
				if ev.Sent {
					method = "device"
				} else {
					method = "sms"
				}
			}
			m.mu.Lock()
			m.signInState = "need_code"
			m.signInSent = ev.Sent
			m.signInMethod = method
			m.downloadProgress = 0
			if method == "sms" {
				m.signInMessage = "请输入发送到您受信任手机号的 6 位短信验证码"
			} else if ev.Sent {
				m.signInMessage = "请输入发送到受信任 Apple 设备的 6 位双重验证码"
			} else {
				m.signInMessage = "请在受信任 Apple 设备「设置 → Apple 账户 → 登录与安全性 → 双重认证 → 获取验证码」查看 6 位验证码"
			}
			m.mu.Unlock()
			if onChange != nil {
				onChange()
			}

			select {
			case <-ctx.Done():
				_ = stdin.Close()
				stopAppleIDHelpers(filepath.Dir(exe))
				if cmd.Process != nil {
					_ = cmd.Process.Kill()
				}
				_ = cmd.Wait()
				return "", false, true
			case code := <-codeCh:
				m.mu.Lock()
				m.signInState = "working"
				m.signInMessage = "正在校验双重验证码…"
				m.mu.Unlock()
				if onChange != nil {
					onChange()
				}
				codePayload, _ := json.Marshal(map[string]string{"code": code})
				_, writeErr := stdin.Write(append(codePayload, '\n'))
				clear(codePayload)
				if writeErr != nil {
					outcomeSet = true
					outcomeErr = "提交验证码失败"
				}
			}
		case "done":
			outcomeSet = true
			outcomeErr = ""
			isPending = false
		case "later":
			outcomeSet = true
			outcomeErr = ""
			isPending = true
		case "error":
			outcomeSet = true
			outcomeErr = strings.TrimSpace(ev.Msg)
			if outcomeErr == "" {
				outcomeErr = "Apple ID 登录失败"
			}
		}
	}

	_ = stdin.Close()
	waitErr := cmd.Wait()
	if ctx.Err() != nil {
		stopAppleIDHelpers(filepath.Dir(exe))
		return "", false, true
	}

	if outcomeSet && outcomeErr != "" {
		return sanitizeAppleIDError(outcomeErr), false, false
	}
	if waitErr != nil {
		if stderr := strings.TrimSpace(stderrBuf.String()); stderr != "" {
			return sanitizeAppleIDError(stderr), false, false
		}
		return "Apple ID 登录异常结束", false, false
	}
	if !outcomeSet {
		return "Apple ID 登录未返回证书结果", false, false
	}
	if !isPending && !m.presentOnDisk() {
		return "登录完成但未生成有效证书文件", false, false
	}
	return "", isPending, false
}

func (m *defaultAppleIDManager) SubmitCode(code string) error {
	trimmed := strings.TrimSpace(code)
	if len(trimmed) < 6 {
		return &AppleIDError{Code: "invalid_code", Message: "请输入完整的 6 位验证码"}
	}
	m.mu.Lock()
	running := m.signInRunning
	state := m.signInState
	ch := m.codeCh
	m.mu.Unlock()

	if !running || state != "need_code" || ch == nil {
		return &AppleIDError{Code: "not_waiting_code", Message: "当前未处于等待验证码阶段"}
	}
	select {
	case ch <- trimmed:
		return nil
	default:
		return &AppleIDError{Code: "code_already_submitted", Message: "验证码已提交，请稍候"}
	}
}

func (m *defaultAppleIDManager) CancelSignIn() error {
	m.mu.Lock()
	cancel := m.activeCancel
	toolDir := m.activeToolDir
	m.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if toolDir != "" {
		stopAppleIDHelpers(toolDir)
	}
	return nil
}

func (m *defaultAppleIDManager) Refresh(appleIDExe string) (AppleIdentityStatus, error) {
	if !m.writerMu.TryLock() {
		return m.Status(appleIDExe), &AppleIDError{Code: "busy", Message: "正在执行其他证书操作，请稍候"}
	}
	defer m.writerMu.Unlock()

	exe := strings.TrimSpace(appleIDExe)
	if exe == "" || !isRegularFile(exe) || m.readIdentityText(sourceTxtFileName) != "appleid" {
		return m.Status(appleIDExe), nil
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	_, cc := m.loadRegionPreference()
	envOpts := appleIDEnvOptions{CountryCode: cc}

	cmd := m.cmdFn(ctx, exe, "--refresh")
	cmd.Dir = filepath.Dir(exe)
	hideCommandWindow(cmd)
	cmd.Env = m.appleIDEnv(cmd.Env, envOpts)
	if err := cmd.Run(); err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			switch exitErr.ExitCode() {
			case 2:
				m.mu.Lock()
				m.signInState = "idle"
				m.pending = false
				m.signInMessage = ""
				m.mu.Unlock()
				return m.Status(appleIDExe), &AppleIDError{Code: "signed_out", Message: "Apple ID 会话已失效，请重新登录"}
			case 1:
				return m.Status(appleIDExe), &AppleIDError{Code: "later", Message: "证书暂不可刷新，请稍后再试"}
			}
		}
		return m.Status(appleIDExe), fmt.Errorf("刷新 Apple 证书失败: %w", err)
	}

	contactsCmd := m.cmdFn(ctx, exe, "--contacts")
	contactsCmd.Dir = filepath.Dir(exe)
	hideCommandWindow(contactsCmd)
	contactsCmd.Env = m.appleIDEnv(contactsCmd.Env, envOpts)
	if err := contactsCmd.Run(); err != nil {
		m.logger.Debug("appleid --contacts finished with non-zero status", "error", err)
	}

	if m.presentOnDisk() {
		m.mu.Lock()
		m.signInState = "idle"
		m.pending = false
		m.signInMessage = ""
		m.signInError = ""
		m.mu.Unlock()
	}
	return m.Status(appleIDExe), nil
}

func (m *defaultAppleIDManager) SignOut(appleIDExe string) error {
	_ = m.CancelSignIn()
	m.writerMu.Lock()
	defer m.writerMu.Unlock()

	if exe := strings.TrimSpace(appleIDExe); exe != "" {
		stopAppleIDHelpers(filepath.Dir(exe))
	}
	if err := os.RemoveAll(m.outDir); err != nil {
		return fmt.Errorf("清理 Apple 身份目录失败: %w", err)
	}
	cleanupWirDropHostState(m.localAppData)

	m.mu.Lock()
	m.signInState = "idle"
	m.signInSent = false
	m.signInMethod = ""
	m.signInMessage = ""
	m.signInError = ""
	m.downloadProgress = 0
	m.pending = false
	m.mu.Unlock()
	return nil
}

func (m *defaultAppleIDManager) ImportMac(req MacImportRequest) (AppleIdentityStatus, error) {
	if !m.writerMu.TryLock() {
		return m.Status(""), &AppleIDError{Code: "busy", Message: "正在执行其他证书操作，请稍候"}
	}
	defer m.writerMu.Unlock()

	folder := strings.TrimSpace(req.Folder)
	if folder == "" {
		return m.Status(""), &AppleIDError{Code: "missing_folder", Message: "请选择包含 Mac 导出证书的文件夹"}
	}
	cleanFolder := filepath.Clean(folder)

	certPath := filepath.Join(cleanFolder, "certificate.pem")
	keyPath := filepath.Join(cleanFolder, "key.pem")
	recPath := filepath.Join(cleanFolder, recordCmsFileName)

	for _, item := range []struct {
		name string
		path string
	}{
		{"certificate.pem", certPath},
		{"key.pem", keyPath},
		{recordCmsFileName, recPath},
	} {
		if !isRegularFile(item.path) {
			return m.Status(""), &AppleIDError{Code: "missing_file", Message: fmt.Sprintf("缺少必需文件: %s", item.name)}
		}
	}

	certPemBytes, err := os.ReadFile(certPath)
	if err != nil {
		return m.Status(""), &AppleIDError{Code: "read_failed", Message: "读取 certificate.pem 失败"}
	}
	certs, err := parsePEMCertificates(certPemBytes)
	if err != nil || len(certs) == 0 {
		return m.Status(""), &AppleIDError{Code: "bad_certificate", Message: "certificate.pem 不是有效的 X.509 证书"}
	}

	keyPemBytes, err := os.ReadFile(keyPath)
	if err != nil {
		return m.Status(""), &AppleIDError{Code: "read_failed", Message: "读取 key.pem 失败"}
	}
	rsaKey, keyErr := parsePEMRSAPrivateKey(keyPemBytes, req.Passphrase)
	clear(keyPemBytes)
	if keyErr != nil {
		return m.Status(""), keyErr
	}

	var leaf *x509.Certificate
	for _, c := range certs {
		if certMatchesRSAPublicKey(c, &rsaKey.PublicKey) {
			leaf = c
			break
		}
	}
	if leaf == nil {
		return m.Status(""), &AppleIDError{Code: "key_mismatch", Message: "key.pem 私钥与 certificate.pem 证书不匹配"}
	}
	if leaf.NotAfter.UTC().Before(m.now()) {
		return m.Status(""), &AppleIDError{Code: "expired_certificate", Message: "导入的 Apple AirDrop 证书已过期"}
	}
	issuer := findIntermediateIssuer(leaf, certs)

	recordBytes, err := os.ReadFile(recPath)
	if err != nil {
		return m.Status(""), &AppleIDError{Code: "read_failed", Message: "读取 validation_record.cms 失败"}
	}
	if !hasRecordHashes(recordBytes) {
		return m.Status(""), &AppleIDError{Code: "bad_record", Message: "validation_record.cms 缺少有效的邮箱或手机号哈希"}
	}

	var contactsHashes string
	var hasContacts bool
	if contactsPath := strings.TrimSpace(req.ContactsFile); contactsPath != "" {
		vcfBytes, vcfErr := os.ReadFile(filepath.Clean(contactsPath))
		if vcfErr != nil {
			return m.Status(""), &AppleIDError{Code: "contacts_unreadable", Message: "无法读取指定的 .vcf 通讯录文件"}
		}
		_, cc := m.loadRegionPreference()
		contactsHashes, _ = ParseContactsVCF(vcfBytes, cc)
		hasContacts = true
	}

	if err := m.installIdentityAtomic(leaf, issuer, rsaKey, recordBytes, contactsHashes, hasContacts); err != nil {
		return m.Status(""), &AppleIDError{Code: "write_failed", Message: fmt.Sprintf("写入证书目录失败: %v", err)}
	}
	return m.Status(""), nil
}

func (m *defaultAppleIDManager) ImportContacts(vcfPath string) (AppleIdentityStatus, error) {
	cleanPath := strings.TrimSpace(vcfPath)
	if cleanPath == "" {
		return m.Status(""), &AppleIDError{Code: "contacts_unreadable", Message: "请提供有效的 .vcf 通讯录文件路径"}
	}
	data, err := os.ReadFile(filepath.Clean(cleanPath))
	if err != nil {
		return m.Status(""), &AppleIDError{Code: "contacts_unreadable", Message: "无法读取 .vcf 通讯录文件"}
	}
	return m.ImportContactsData(data)
}

func (m *defaultAppleIDManager) ImportContactsData(data []byte) (AppleIdentityStatus, error) {
	if !m.writerMu.TryLock() {
		return m.Status(""), &AppleIDError{Code: "busy", Message: "正在执行其他证书操作，请稍候"}
	}
	defer m.writerMu.Unlock()

	if !m.presentOnDisk() {
		return m.Status(""), &AppleIDError{Code: "no_identity", Message: "请先登录 Apple ID 或从 Mac 导入证书，再导入通讯录"}
	}
	_, cc := m.loadRegionPreference()
	hashes, _ := ParseContactsVCF(data, cc)
	dest := filepath.Join(m.IdentityDir(), contactHashFileName)
	if err := writeFileAtomic(dest, []byte(hashes), 0o600); err != nil {
		return m.Status(""), &AppleIDError{Code: "write_failed", Message: fmt.Sprintf("保存通讯录哈希失败: %v", err)}
	}
	return m.Status(""), nil
}

func (m *defaultAppleIDManager) installIdentityAtomic(leaf, issuer *x509.Certificate, rsaKey *rsa.PrivateKey, record []byte, contacts string, hasContacts bool) error {
	if err := os.MkdirAll(m.outDir, 0o700); err != nil {
		return err
	}
	suffix := newID()
	pendingDir := filepath.Join(m.outDir, "identity-import-"+suffix)
	previousDir := pendingDir + "-previous"
	identityDir := m.IdentityDir()

	defer func() {
		_ = os.RemoveAll(pendingDir)
	}()

	if err := os.MkdirAll(pendingDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(pendingDir, certDerFileName), leaf.Raw, 0o600); err != nil {
		return err
	}
	if issuer != nil {
		if err := os.WriteFile(filepath.Join(pendingDir, intermDerFileName), issuer.Raw, 0o600); err != nil {
			return err
		}
	}
	pk8, err := x509.MarshalPKCS8PrivateKey(rsaKey)
	if err != nil {
		return err
	}
	writeKeyErr := os.WriteFile(filepath.Join(pendingDir, keyPk8DerFileName), pk8, 0o600)
	clear(pk8)
	if writeKeyErr != nil {
		return writeKeyErr
	}
	if err := os.WriteFile(filepath.Join(pendingDir, recordCmsFileName), record, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(pendingDir, sourceTxtFileName), []byte("mac"), 0o600); err != nil {
		return err
	}
	if hasContacts {
		if err := os.WriteFile(filepath.Join(pendingDir, contactHashFileName), []byte(contacts), 0o600); err != nil {
			return err
		}
	} else {
		oldContacts := filepath.Join(identityDir, contactHashFileName)
		if existing, readErr := os.ReadFile(oldContacts); readErr == nil {
			if err := os.WriteFile(filepath.Join(pendingDir, contactHashFileName), existing, 0o600); err != nil {
				return err
			}
		}
	}

	_, statErr := os.Stat(identityDir)
	hadIdentity := statErr == nil
	if hadIdentity {
		if err := os.Rename(identityDir, previousDir); err != nil {
			return err
		}
	}
	if err := os.Rename(pendingDir, identityDir); err != nil {
		if hadIdentity {
			_ = os.Rename(previousDir, identityDir)
		}
		return err
	}
	if hadIdentity {
		_ = os.RemoveAll(previousDir)
	}
	return nil
}

type appleIDEnvOptions struct {
	CountryCode string
	ClientInfo  string
	UserAgent   string
}

func (m *defaultAppleIDManager) loadRegionPreference() (string, string) {
	data, err := os.ReadFile(filepath.Join(m.outDir, regionTxtFileName))
	if err == nil {
		raw := strings.TrimSpace(string(data))
		if parts := strings.SplitN(raw, ":", 2); len(parts) == 2 {
			return resolveAppleRegionAndCC(parts[0], parts[1])
		}
		if raw != "" {
			return resolveAppleRegionAndCC(raw, "")
		}
	}
	return resolveAppleRegionAndCC("", "")
}

func (m *defaultAppleIDManager) saveRegionPreference(region, cc string) error {
	if err := os.MkdirAll(m.outDir, 0o700); err != nil {
		return err
	}
	return writeFileAtomic(filepath.Join(m.outDir, regionTxtFileName), []byte(region+":"+cc+"\n"), 0o600)
}

func resolveAppleRegionAndCC(region, countryCode string) (string, string) {
	cleanRegion := strings.ToLower(strings.TrimSpace(region))
	cleanCC := sanitizeCallingCode(countryCode)
	if cleanRegion != "cn" && cleanRegion != "global" {
		if cleanCC == "86" {
			cleanRegion = "cn"
		} else if cleanCC != "" {
			cleanRegion = "global"
		} else if detectCountryCode() == "86" {
			cleanRegion = "cn"
		} else {
			cleanRegion = "global"
		}
	}
	if cleanRegion == "cn" {
		if cleanCC == "" {
			cleanCC = "86"
		}
		return "cn", cleanCC
	}
	if cleanCC == "" || cleanCC == "86" {
		detected := detectCountryCode()
		if detected != "" && detected != "86" {
			cleanCC = detected
		} else {
			cleanCC = "1"
		}
	}
	return "global", cleanCC
}

func sanitizeCallingCode(raw string) string {
	s := strings.TrimSpace(raw)
	s = strings.TrimPrefix(s, "+")
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < 4; i++ {
		if s[i] >= '0' && s[i] <= '9' {
			b.WriteByte(s[i])
		}
	}
	return b.String()
}

func normalizeAppleAccount(raw, region string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "@") {
		return strings.ToLower(s)
	}
	// Check whether the identifier looks like a phone number.
	compact := strings.Map(func(r rune) rune {
		if r == ' ' || r == '-' || r == '(' || r == ')' || r == '\t' {
			return -1
		}
		return r
	}, s)
	isPhone := len(compact) >= 6
	for i, r := range compact {
		if i == 0 && r == '+' {
			continue
		}
		if r < '0' || r > '9' {
			isPhone = false
			break
		}
	}
	if !isPhone {
		return s
	}
	if strings.HasPrefix(compact, "+") {
		return compact
	}
	if strings.HasPrefix(compact, "00") && len(compact) > 4 {
		return "+" + compact[2:]
	}
	if region == "cn" && len(compact) == 11 && compact[0] == '1' {
		return "+86" + compact
	}
	return compact
}

func sanitizeAppleHeaderValue(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || len(trimmed) > 256 {
		return ""
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return ""
		}
	}
	return trimmed
}

func resolveAppleClientHeaders(opts AppleSignInOptions) (clientInfo, userAgent string) {
	userAgent = sanitizeAppleHeaderValue(opts.UserAgent)
	if custom := sanitizeAppleHeaderValue(opts.ClientInfo); custom != "" {
		return custom, userAgent
	}
	switch strings.ToLower(strings.TrimSpace(opts.ClientProfile)) {
	case "macos-akd":
		return "<MacPro7,1> <Mac OS X;15.3.1;24D70> <com.apple.AuthKit/1 (com.apple.akd/1.0)>", userAgent
	case "macos-akd-27":
		return "<MacBookPro13,3> <Mac OS X;27.2;26B118> <com.apple.AuthKit/1 (com.apple.akd/1.0)>", userAgent
	case "icloud-15":
		return "<PC> <Windows;10.0.26100;> <com.apple.AuthKitWin/1 (com.apple.iCloud/15.3.149)>", userAgent
	case "itunes":
		return "<PC> <Windows;6.2(0,0);9200> <com.apple.AuthKit/1 (com.apple.iTunes/12.12.4.1)>", userAgent
	default:
		return "", userAgent
	}
}

func (m *defaultAppleIDManager) appleIDEnv(base []string, opts appleIDEnvOptions) []string {
	src := base
	if len(src) == 0 {
		src = os.Environ()
	}
	env := make([]string, 0, len(src)+5)
	for _, kv := range src {
		if strings.HasPrefix(kv, "APPLEID_OUT=") ||
			strings.HasPrefix(kv, "APPLEID_LOG=") ||
			strings.HasPrefix(kv, "APPLEID_CC=") ||
			strings.HasPrefix(kv, "APPLEID_CLIENT_INFO=") ||
			strings.HasPrefix(kv, "APPLEID_USER_AGENT=") {
			continue
		}
		env = append(env, kv)
	}
	cc := sanitizeCallingCode(opts.CountryCode)
	if cc == "" {
		_, cc = m.loadRegionPreference()
	}
	env = append(env,
		"APPLEID_OUT="+m.outDir,
		"APPLEID_LOG="+m.logFile(),
		"APPLEID_CC="+cc,
	)
	if opts.ClientInfo != "" {
		env = append(env, "APPLEID_CLIENT_INFO="+opts.ClientInfo)
	}
	if opts.UserAgent != "" {
		env = append(env, "APPLEID_USER_AGENT="+opts.UserAgent)
	}
	return env
}

func parsePEMCertificates(pemBytes []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	rest := pemBytes
	for len(rest) > 0 {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, err
		}
		certs = append(certs, cert)
	}
	return certs, nil
}

func certMatchesRSAPublicKey(cert *x509.Certificate, expected *rsa.PublicKey) bool {
	pub, ok := cert.PublicKey.(*rsa.PublicKey)
	if !ok || pub == nil || expected == nil {
		return false
	}
	return pub.Equal(expected)
}

func findIntermediateIssuer(leaf *x509.Certificate, certs []*x509.Certificate) *x509.Certificate {
	for _, cand := range certs {
		if bytes.Equal(cand.RawSubject, leaf.RawIssuer) && !bytes.Equal(cand.RawSubject, cand.RawIssuer) {
			return cand
		}
	}
	return nil
}

func parsePEMRSAPrivateKey(pemBytes []byte, passphrase string) (*rsa.PrivateKey, error) {
	var block *pem.Block
	rest := pemBytes
	for len(rest) > 0 {
		var candidate *pem.Block
		candidate, rest = pem.Decode(rest)
		if candidate == nil {
			break
		}
		switch candidate.Type {
		case "RSA PRIVATE KEY", "PRIVATE KEY", "ENCRYPTED PRIVATE KEY":
			block = candidate
		}
		if block != nil {
			break
		}
	}
	if block == nil {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "key.pem 格式不支持"}
	}

	switch block.Type {
	case "RSA PRIVATE KEY":
		if procType, ok := block.Headers["Proc-Type"]; ok && strings.EqualFold(strings.TrimSpace(procType), "4,ENCRYPTED") {
			if passphrase == "" {
				return nil, &AppleIDError{Code: "needs_passphrase", Message: "key.pem 已加密，请输入导出时设置的私钥密码"}
			}
			der, err := decryptTraditionalPEM(block.Headers["DEK-Info"], block.Bytes, passphrase)
			if err != nil {
				return nil, err
			}
			defer clear(der)
			key, parseErr := x509.ParsePKCS1PrivateKey(der)
			if parseErr != nil {
				return nil, &AppleIDError{Code: "wrong_passphrase", Message: "私钥密码错误或私钥损坏"}
			}
			return key, nil
		}
		key, err := x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, &AppleIDError{Code: "unsupported_key", Message: "无法解析 RSA 私钥"}
		}
		return key, nil

	case "PRIVATE KEY":
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, &AppleIDError{Code: "unsupported_key", Message: "无法解析 PKCS#8 私钥"}
		}
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, &AppleIDError{Code: "unsupported_key", Message: "仅支持 RSA 私钥"}
		}
		return rsaKey, nil

	case "ENCRYPTED PRIVATE KEY":
		if passphrase == "" {
			return nil, &AppleIDError{Code: "needs_passphrase", Message: "key.pem 已加密，请输入导出时设置的私钥密码"}
		}
		der, err := decryptPKCS8PBES2(block.Bytes, passphrase)
		if err != nil {
			return nil, err
		}
		defer clear(der)
		parsed, parseErr := x509.ParsePKCS8PrivateKey(der)
		if parseErr != nil {
			return nil, &AppleIDError{Code: "wrong_passphrase", Message: "私钥密码错误或私钥格式不支持"}
		}
		rsaKey, ok := parsed.(*rsa.PrivateKey)
		if !ok {
			return nil, &AppleIDError{Code: "unsupported_key", Message: "仅支持 RSA 私钥"}
		}
		return rsaKey, nil

	default:
		return nil, &AppleIDError{Code: "unsupported_key", Message: "不支持的私钥类型: " + block.Type}
	}
}

func decryptTraditionalPEM(dekInfo string, ciphertext []byte, passphrase string) ([]byte, error) {
	parts := strings.SplitN(strings.TrimSpace(dekInfo), ",", 2)
	if len(parts) != 2 {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "不支持的加密私钥 DEK-Info"}
	}
	alg := strings.ToUpper(strings.TrimSpace(parts[0]))
	iv, err := hex.DecodeString(strings.TrimSpace(parts[1]))
	if err != nil {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "无效的加密私钥 IV"}
	}

	var keyLen int
	var makeBlock func([]byte) (cipher.Block, error)
	switch alg {
	case "DES-EDE3-CBC":
		if len(iv) != des.BlockSize {
			return nil, &AppleIDError{Code: "unsupported_key", Message: "无效的 3DES IV 长度"}
		}
		keyLen = 24
		makeBlock = des.NewTripleDESCipher
	case "AES-128-CBC":
		if len(iv) != aes.BlockSize {
			return nil, &AppleIDError{Code: "unsupported_key", Message: "无效的 AES IV 长度"}
		}
		keyLen = 16
		makeBlock = aes.NewCipher
	case "AES-192-CBC":
		if len(iv) != aes.BlockSize {
			return nil, &AppleIDError{Code: "unsupported_key", Message: "无效的 AES IV 长度"}
		}
		keyLen = 24
		makeBlock = aes.NewCipher
	case "AES-256-CBC":
		if len(iv) != aes.BlockSize {
			return nil, &AppleIDError{Code: "unsupported_key", Message: "无效的 AES IV 长度"}
		}
		keyLen = 32
		makeBlock = aes.NewCipher
	default:
		return nil, &AppleIDError{Code: "unsupported_key", Message: "不支持的 PEM 加密算法: " + alg}
	}

	if len(ciphertext) == 0 || len(ciphertext)%len(iv) != 0 {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "加密私钥密文长度无效"}
	}

	salt := iv
	if len(salt) > 8 {
		salt = salt[:8]
	}
	key := deriveOpenSSLBytesToKey([]byte(passphrase), salt, keyLen)
	defer clear(key)

	blk, err := makeBlock(key)
	if err != nil {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "初始化解密器失败"}
	}
	plain := make([]byte, len(ciphertext))
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(plain, ciphertext)
	unpadded, ok := pkcs7Unpad(plain, blk.BlockSize())
	if !ok {
		clear(plain)
		return nil, &AppleIDError{Code: "wrong_passphrase", Message: "私钥密码错误"}
	}
	out := make([]byte, len(unpadded))
	copy(out, unpadded)
	clear(plain)
	return out, nil
}

func deriveOpenSSLBytesToKey(password, salt []byte, keyLen int) []byte {
	key := make([]byte, 0, keyLen)
	var prev []byte
	for len(key) < keyLen {
		h := md5.New()
		if len(prev) > 0 {
			h.Write(prev)
		}
		h.Write(password)
		h.Write(salt)
		prev = h.Sum(nil)
		key = append(key, prev...)
	}
	clear(prev)
	return key[:keyLen]
}

var (
	oidPBES2          = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 13}
	oidPBKDF2         = asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 5, 12}
	oidHMACWithSHA1   = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 7}
	oidHMACWithSHA256 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 9}
	oidHMACWithSHA512 = asn1.ObjectIdentifier{1, 2, 840, 113549, 2, 11}
	oidAES128CBC      = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 2}
	oidAES192CBC      = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 22}
	oidAES256CBC      = asn1.ObjectIdentifier{2, 16, 840, 1, 101, 3, 4, 1, 42}
	oidDESEDE3CBC     = asn1.ObjectIdentifier{1, 2, 840, 113549, 3, 7}
)

type encryptedPrivateKeyInfo struct {
	Algorithm struct {
		Algorithm  asn1.ObjectIdentifier
		Parameters asn1.RawValue
	}
	EncryptedData []byte
}

type pbes2Params struct {
	KeyDerivationFunc struct {
		Algorithm  asn1.ObjectIdentifier
		Parameters asn1.RawValue
	}
	EncryptionScheme struct {
		Algorithm  asn1.ObjectIdentifier
		Parameters asn1.RawValue
	}
}

type pbkdf2Params struct {
	Salt           asn1.RawValue
	IterationCount int
	KeyLength      int `asn1:"optional"`
	PRF            struct {
		Algorithm  asn1.ObjectIdentifier
		Parameters asn1.RawValue `asn1:"optional"`
	} `asn1:"optional"`
}

func decryptPKCS8PBES2(der []byte, passphrase string) ([]byte, error) {
	var epki encryptedPrivateKeyInfo
	rest, err := asn1.Unmarshal(der, &epki)
	if err != nil || len(rest) != 0 || !epki.Algorithm.Algorithm.Equal(oidPBES2) {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "不支持的加密 PKCS#8 私钥格式"}
	}
	var params pbes2Params
	if _, err := asn1.Unmarshal(epki.Algorithm.Parameters.FullBytes, &params); err != nil {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "无效的 PBES2 参数"}
	}
	if !params.KeyDerivationFunc.Algorithm.Equal(oidPBKDF2) {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "不支持的 PKCS#8 密钥派生算法"}
	}
	var kdf pbkdf2Params
	if _, err := asn1.Unmarshal(params.KeyDerivationFunc.Parameters.FullBytes, &kdf); err != nil || kdf.Salt.Tag != asn1.TagOctetString || kdf.IterationCount <= 0 {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "无效的 PBKDF2 参数"}
	}

	var hashFn func() hash.Hash
	switch {
	case len(kdf.PRF.Algorithm) == 0 || kdf.PRF.Algorithm.Equal(oidHMACWithSHA1):
		hashFn = sha1.New
	case kdf.PRF.Algorithm.Equal(oidHMACWithSHA256):
		hashFn = sha256.New
	case kdf.PRF.Algorithm.Equal(oidHMACWithSHA512):
		hashFn = sha512.New
	default:
		return nil, &AppleIDError{Code: "unsupported_key", Message: "不支持的 PBKDF2 PRF 算法"}
	}

	var keyLen int
	var makeBlock func([]byte) (cipher.Block, error)
	switch {
	case params.EncryptionScheme.Algorithm.Equal(oidAES128CBC):
		keyLen = 16
		makeBlock = aes.NewCipher
	case params.EncryptionScheme.Algorithm.Equal(oidAES192CBC):
		keyLen = 24
		makeBlock = aes.NewCipher
	case params.EncryptionScheme.Algorithm.Equal(oidAES256CBC):
		keyLen = 32
		makeBlock = aes.NewCipher
	case params.EncryptionScheme.Algorithm.Equal(oidDESEDE3CBC):
		keyLen = 24
		makeBlock = des.NewTripleDESCipher
	default:
		return nil, &AppleIDError{Code: "unsupported_key", Message: "不支持的 PKCS#8 加密算法"}
	}

	var iv []byte
	if _, err := asn1.Unmarshal(params.EncryptionScheme.Parameters.FullBytes, &iv); err != nil {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "无效的 PKCS#8 加密 IV"}
	}

	derivedKey := pbkdf2Key([]byte(passphrase), kdf.Salt.Bytes, kdf.IterationCount, keyLen, hashFn)
	defer clear(derivedKey)

	blk, err := makeBlock(derivedKey)
	if err != nil || len(iv) != blk.BlockSize() || len(epki.EncryptedData) == 0 || len(epki.EncryptedData)%blk.BlockSize() != 0 {
		return nil, &AppleIDError{Code: "unsupported_key", Message: "无效的 PKCS#8 密文参数"}
	}
	plain := make([]byte, len(epki.EncryptedData))
	cipher.NewCBCDecrypter(blk, iv).CryptBlocks(plain, epki.EncryptedData)
	unpadded, ok := pkcs7Unpad(plain, blk.BlockSize())
	if !ok {
		clear(plain)
		return nil, &AppleIDError{Code: "wrong_passphrase", Message: "私钥密码错误"}
	}
	out := make([]byte, len(unpadded))
	copy(out, unpadded)
	clear(plain)
	return out, nil
}

func pbkdf2Key(password, salt []byte, iter, keyLen int, h func() hash.Hash) []byte {
	prf := hmac.New(h, password)
	hashLen := prf.Size()
	numBlocks := (keyLen + hashLen - 1) / hashLen
	var dk []byte
	u := make([]byte, hashLen)
	t := make([]byte, hashLen)
	blockNum := make([]byte, 4)

	for block := 1; block <= numBlocks; block++ {
		prf.Reset()
		prf.Write(salt)
		blockNum[0] = byte(block >> 24)
		blockNum[1] = byte(block >> 16)
		blockNum[2] = byte(block >> 8)
		blockNum[3] = byte(block)
		prf.Write(blockNum)
		u = prf.Sum(u[:0])
		copy(t, u)

		for n := 2; n <= iter; n++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for k := range t {
				t[k] ^= u[k]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func pkcs7Unpad(data []byte, blockSize int) ([]byte, bool) {
	if len(data) == 0 || len(data)%blockSize != 0 {
		return nil, false
	}
	pad := int(data[len(data)-1])
	if pad == 0 || pad > blockSize || pad > len(data) {
		return nil, false
	}
	for i := len(data) - pad; i < len(data); i++ {
		if int(data[i]) != pad {
			return nil, false
		}
	}
	return data[:len(data)-pad], true
}

var (
	hashArrayPattern = regexp.MustCompile(`(?s)<key>Validated(?:Email|Phone)Hashes</key>\s*<array>(.*?)</array>`)
	hexHashPattern   = regexp.MustCompile(`<string>\s*[0-9A-Fa-f]{64}\s*</string>`)
	dataHashPattern  = regexp.MustCompile(`<data>([A-Za-z0-9+/=\s]+)</data>`)
)

func hasRecordHashes(record []byte) bool {
	if len(record) == 0 {
		return false
	}
	matches := hashArrayPattern.FindAllSubmatch(record, -1)
	for _, m := range matches {
		if len(m) < 2 {
			continue
		}
		body := m[1]
		if hexHashPattern.Match(body) {
			return true
		}
		for _, dm := range dataHashPattern.FindAllSubmatch(body, -1) {
			if len(dm) < 2 {
				continue
			}
			compact := strings.Map(func(r rune) rune {
				if r == ' ' || r == '\t' || r == '\r' || r == '\n' {
					return -1
				}
				return r
			}, string(dm[1]))
			if decoded, err := base64.StdEncoding.DecodeString(compact); err == nil && len(decoded) == 32 {
				return true
			}
		}
	}
	return false
}

// ParseContactsVCF parses a vCard (.vcf) file into newline-separated lowercase SHA-256 hashes and contact count.
func ParseContactsVCF(data []byte, countryCode string) (string, int) {
	if strings.TrimSpace(countryCode) == "" {
		countryCode = "86"
	}
	// Unfold RFC 6350/2426 continuation lines (CRLF or LF followed by space or tab)
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = regexp.MustCompile(`\n[ \t]`).ReplaceAllString(text, "")

	seen := make(map[string]struct{})
	var hashes []string
	addHash := func(s string) {
		if s == "" {
			return
		}
		sum := sha256.Sum256([]byte(s))
		hexStr := hex.EncodeToString(sum[:])
		if _, ok := seen[hexStr]; !ok {
			seen[hexStr] = struct{}{}
			hashes = append(hashes, hexStr)
		}
	}

	people := 0
	for _, line := range strings.Split(text, "\n") {
		if len(line) >= 11 && strings.EqualFold(line[:11], "BEGIN:VCARD") {
			people++
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon < 0 {
			continue
		}
		name := strings.SplitN(line[:colon], ";", 2)[0]
		if dot := strings.LastIndexByte(name, '.'); dot >= 0 {
			name = name[dot+1:]
		}
		value := strings.TrimSpace(line[colon+1:])
		if value == "" {
			continue
		}
		if strings.EqualFold(name, "EMAIL") {
			addHash(strings.ToLower(value))
			addHash(value)
		} else if strings.EqualFold(name, "TEL") {
			for _, variant := range phoneSpellings(value, countryCode) {
				addHash(variant)
			}
		}
	}
	return strings.Join(hashes, "\n"), people
}

func phoneSpellings(raw, cc string) []string {
	if len(raw) >= 4 && strings.EqualFold(raw[:4], "tel:") {
		raw = strings.SplitN(raw[4:], ";", 2)[0]
	}
	raw = strings.TrimLeft(raw, " \t")
	var digitsBuilder strings.Builder
	for i := 0; i < len(raw); i++ {
		if raw[i] >= '0' && raw[i] <= '9' {
			digitsBuilder.WriteByte(raw[i])
		}
	}
	digits := digitsBuilder.String()
	if len(digits) < 5 {
		return nil
	}
	var e164 string
	switch {
	case strings.HasPrefix(raw, "+"):
		e164 = "+" + digits
	case strings.HasPrefix(digits, "00"):
		e164 = "+" + digits[2:]
	case cc == "1" && len(digits) == 10:
		e164 = "+1" + digits
	case cc == "1" && len(digits) == 11 && digits[0] == '1':
		e164 = "+" + digits
	case len(digits) == 11 && digits[0] == '1':
		e164 = "+86" + digits
	case strings.HasPrefix(digits, "0"):
		e164 = "+" + cc + digits[1:]
	default:
		e164 = "+" + digits
	}

	variants := []string{e164, e164[1:], digits}
	if strings.HasPrefix(e164, "+"+cc) {
		variants = append(variants, "0"+e164[len(cc)+1:])
	}
	if strings.HasPrefix(e164, "+86") {
		variants = append(variants, e164[3:])
	}
	return variants
}

func regionToCallingCode(region string) string {
	switch strings.ToUpper(strings.TrimSpace(region)) {
	case "TW":
		return "886"
	case "HK":
		return "852"
	case "MO":
		return "853"
	case "SG":
		return "65"
	case "US", "CA":
		return "1"
	case "JP":
		return "81"
	case "KR":
		return "82"
	case "":
		return ""
	default:
		return "86"
	}
}

func writeFileAtomic(dst string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(dst)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".localbridge-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return replaceFileAtomic(tmpName, dst)
}

func moveStaleAdiInDir(adiDir string, now time.Time) string {
	entries, err := os.ReadDir(adiDir)
	if err != nil {
		return ""
	}
	var files []string
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		lower := strings.ToLower(name)
		if strings.HasPrefix(lower, "adi") && strings.HasSuffix(lower, ".pb") {
			info, infoErr := entry.Info()
			if infoErr != nil {
				return ""
			}
			if now.Sub(info.ModTime().UTC()) < 10*time.Minute {
				return ""
			}
			files = append(files, name)
		}
	}
	if len(files) == 0 {
		return ""
	}
	backupDir := filepath.Join(adiDir, "nekodrop-backup-"+now.Format("20060102-150405"))
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return ""
	}
	for _, name := range files {
		src := filepath.Join(adiDir, name)
		dst := filepath.Join(backupDir, name)
		if err := os.Rename(src, dst); err != nil {
			return ""
		}
	}
	return backupDir
}

var (
	tokenWaitPattern = regexp.MustCompile(`^Apple isn't giving the AirDrop token yet \((.+)\); asking again in (\d+) s$`)
	certWaitPattern  = regexp.MustCompile(`^waiting (\d+) s for Apple to sign the certificate \(attempt (\d+)\)$`)
)

func translateAppleIDProgress(msg string) string {
	trimmed := strings.TrimSpace(msg)
	lower := strings.ToLower(trimmed)
	switch {
	case lower == "starting apple's anisette":
		return "正在启动 Apple Anisette 验证组件…"
	case strings.HasPrefix(lower, "downloading apple icloud for windows"):
		return "正在首次下载 Apple iCloud for Windows 组件（约 160 MB）…"
	case lower == "unpacking icloud for windows":
		return "下载完成，正在解压 Apple 登录组件…"
	case lower == "signing in":
		return "正在验证 Apple ID 账号与密码…"
	case lower == "a verification code is on the way by text message":
		return "已请求 Apple 发送 6 位短信验证码，请查收手机短信…"
	case lower == "a verification code is on the way to the account's devices":
		return "已向您的受信任 Apple 设备推送 6 位验证码…"
	case lower == "login ok":
		return "Apple ID 验证通过，正在获取 AirDrop 证书…"
	case lower == "verification code accepted via fallback endpoint":
		return "验证码已通过备用接口校验，正在完成登录…"
	}
	if m := tokenWaitPattern.FindStringSubmatch(trimmed); len(m) == 3 {
		secs, _ := strconv.Atoi(m[2])
		return fmt.Sprintf("Apple 暂未返回 AirDrop 令牌（%s），%d 秒后重试…", m[1], secs)
	}
	if m := certWaitPattern.FindStringSubmatch(trimmed); len(m) == 3 {
		return fmt.Sprintf("等待 Apple 签发证书（%s 秒，第 %s 次尝试）…", m[1], m[2])
	}
	return trimmed
}

func sanitizeAppleIDError(msg string) string {
	collapsed := strings.Join(strings.Fields(msg), " ")
	if collapsed == "" {
		return ""
	}
	return windowsDrivePathPattern.ReplaceAllString(collapsed, "<path>")
}

func explainAppleIDFailure(failure string) string {
	msg := strings.TrimSpace(failure)
	lower := strings.ToLower(msg)
	if strings.Contains(msg, "-22406") {
		return "Apple ID 账号或密码不正确（-22406）。请核对：① 使用 Apple 账户主密码（不支持 App 专用密码）；② 邮箱请使用注册邮箱，国区手机号会自动补全 +86；③ 若确认无误，可展开下方「高级兼容选项」切换客户端标识（如 macOS akd）后重试。"
	}
	if strings.Contains(lower, "didn't text a verification code") || strings.Contains(lower, "405") {
		return "Apple 短信验证码发送请求失败（" + msg + "）。请确认：① 该账号已绑定可接收短信的受信任手机号；② 未在短时间内频繁请求验证码（可稍候几分钟再试）；③ 若仍失败，可展开下方「高级兼容选项」切换客户端标识后重试。"
	}
	if strings.Contains(lower, "verification code was refused") {
		return "6 位验证码校验失败（" + msg + "）。请确认输入的 6 位验证码正确且未过期，然后重试。"
	}
	if strings.Contains(msg, "-27952") {
		return msg + "（Apple 不接受旧版 iCloud 客户端标识，请展开下方「高级兼容选项」切换为 macOS akd 后重试）"
	}
	if strings.Contains(msg, "AOSKit") && strings.Contains(msg, "193") {
		return msg + "（AOSKit.dll 被 64 位新版 iCloud 替换，请清理 %LOCALAPPDATA%\\WirDrop\\icloud 后重试）"
	}
	if strings.Contains(msg, "-22410") {
		return msg + "（若此账号开启了高级数据保护 ADP 或硬件安全密钥，无法通过第三方客户端直接登录；若未开启，可尝试切换下方「高级兼容选项」中的客户端标识）"
	}
	return msg
}

var _ = io.EOF
