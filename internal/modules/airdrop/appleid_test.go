package airdrop

import (
	"bufio"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func TestContactsVCFParsingAndPhoneNormalization(t *testing.T) {
	vcf := strings.Join([]string{
		"BEGIN:VCARD",
		"VERSION:3.0",
		"FN:Alice",
		"item1.EMAIL;TYPE=INTERNET:Alice@Example.COM",
		"TEL;TYPE=CELL:+86 138-0013-8000",
		"END:VCARD",
		"BEGIN:VCARD",
		"VERSION:3.0",
		"FN:Bob",
		"EMAIL;TYPE=HOME:bob@",
		" example.org",
		"TEL:tel:13912345678;ext=42",
		"TEL:123",
		"END:VCARD",
	}, "\r\n")

	hashesStr, people := ParseContactsVCF([]byte(vcf), "86")
	if people != 2 {
		t.Fatalf("expected 2 people, got %d", people)
	}
	lines := make(map[string]bool)
	for _, line := range strings.Split(hashesStr, "\n") {
		if line != "" {
			lines[line] = true
		}
	}

	expected := []string{
		sha256Hex("alice@example.com"),
		sha256Hex("Alice@Example.COM"),
		sha256Hex("bob@example.org"), // unfolded continuation line
		sha256Hex("+8613800138000"),
		sha256Hex("8613800138000"),
		sha256Hex("13800138000"),
		sha256Hex("+8613912345678"),
		sha256Hex("13912345678"),
	}
	for _, want := range expected {
		if !lines[want] {
			t.Fatalf("expected hash %s in parsed contact hashes", want)
		}
	}
	if lines[sha256Hex("123")] {
		t.Fatal("short <5 digit number must not be hashed")
	}
}

type testCertBundle struct {
	leafKey    *rsa.PrivateKey
	leafCert   *x509.Certificate
	intermCert *x509.Certificate
	certPEM    []byte
	recordCMS  []byte
}

func generateTestCertBundle(t *testing.T, notAfter time.Time) testCertBundle {
	t.Helper()
	rootKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rootTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Test Apple Root CA"},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().Add(3650 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	rootDER, err := x509.CreateCertificate(rand.Reader, rootTmpl, rootTmpl, &rootKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	rootCert, _ := x509.ParseCertificate(rootDER)

	intermKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	intermTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: "Test Apple Intermediate CA"},
		NotBefore:             time.Now().Add(-24 * time.Hour),
		NotAfter:              time.Now().Add(1800 * 24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	intermDER, err := x509.CreateCertificate(rand.Reader, intermTmpl, rootCert, &intermKey.PublicKey, rootKey)
	if err != nil {
		t.Fatal(err)
	}
	intermCert, _ := x509.ParseCertificate(intermDER)

	leafKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	leafTmpl := &x509.Certificate{
		SerialNumber: big.NewInt(3),
		Subject:      pkix.Name{CommonName: "Test AirDrop Leaf"},
		NotBefore:    time.Now().Add(-1 * time.Hour),
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
	}
	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, intermCert, &leafKey.PublicKey, intermKey)
	if err != nil {
		t.Fatal(err)
	}
	leafCert, _ := x509.ParseCertificate(leafDER)

	var pemBuf []byte
	pemBuf = append(pemBuf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})...)
	pemBuf = append(pemBuf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: intermDER})...)
	pemBuf = append(pemBuf, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: rootDER})...)

	rawHash := sha256.Sum256([]byte("owner@example.com"))
	b64Hash := base64.StdEncoding.EncodeToString(rawHash[:])
	record := fmt.Sprintf("<plist><dict><key>ValidatedEmailHashes</key><array><data>%s</data></array></dict></plist>", b64Hash)

	return testCertBundle{
		leafKey:    leafKey,
		leafCert:   leafCert,
		intermCert: intermCert,
		certPEM:    pemBuf,
		recordCMS:  []byte(record),
	}
}

func encryptTraditionalRSAPEM(t *testing.T, key *rsa.PrivateKey, alg, passphrase string) []byte {
	t.Helper()
	pkcs1 := x509.MarshalPKCS1PrivateKey(key)
	var iv []byte
	var keyLen int
	var makeBlock func([]byte) (cipher.Block, error)
	switch alg {
	case "AES-256-CBC":
		iv = make([]byte, aes.BlockSize)
		keyLen = 32
		makeBlock = aes.NewCipher
	case "DES-EDE3-CBC":
		iv = make([]byte, des.BlockSize)
		keyLen = 24
		makeBlock = des.NewTripleDESCipher
	default:
		t.Fatalf("unsupported test alg %s", alg)
	}
	_, _ = rand.Read(iv)
	salt := iv
	if len(salt) > 8 {
		salt = salt[:8]
	}
	dk := deriveOpenSSLBytesToKey([]byte(passphrase), salt, keyLen)
	blk, err := makeBlock(dk)
	if err != nil {
		t.Fatal(err)
	}
	padLen := blk.BlockSize() - (len(pkcs1) % blk.BlockSize())
	padded := append([]byte(nil), pkcs1...)
	for i := 0; i < padLen; i++ {
		padded = append(padded, byte(padLen))
	}
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(ciphertext, padded)
	return pem.EncodeToMemory(&pem.Block{
		Type: "RSA PRIVATE KEY",
		Headers: map[string]string{
			"Proc-Type": "4,ENCRYPTED",
			"DEK-Info":  alg + "," + strings.ToUpper(hex.EncodeToString(iv)),
		},
		Bytes: ciphertext,
	})
}

func encryptPKCS8PBES2PEM(t *testing.T, key *rsa.PrivateKey, passphrase string) []byte {
	t.Helper()
	pk8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	salt := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	iv := make([]byte, aes.BlockSize)
	_, _ = rand.Read(iv)
	iter := 2048
	dk := pbkdf2Key([]byte(passphrase), salt, iter, 32, sha256.New)
	blk, err := aes.NewCipher(dk)
	if err != nil {
		t.Fatal(err)
	}
	padLen := aes.BlockSize - (len(pk8) % aes.BlockSize)
	padded := append([]byte(nil), pk8...)
	for i := 0; i < padLen; i++ {
		padded = append(padded, byte(padLen))
	}
	ciphertext := make([]byte, len(padded))
	cipher.NewCBCEncrypter(blk, iv).CryptBlocks(ciphertext, padded)

	kdfParamsDER, _ := asn1.Marshal(struct {
		Salt           []byte
		IterationCount int
		PRF            struct {
			Algorithm  asn1.ObjectIdentifier
			Parameters asn1.RawValue `asn1:"optional"`
		}
	}{
		Salt:           salt,
		IterationCount: iter,
		PRF: struct {
			Algorithm  asn1.ObjectIdentifier
			Parameters asn1.RawValue `asn1:"optional"`
		}{Algorithm: oidHMACWithSHA256},
	})
	ivDER, _ := asn1.Marshal(iv)
	pbes2DER, _ := asn1.Marshal(struct {
		KDF struct {
			Algorithm  asn1.ObjectIdentifier
			Parameters asn1.RawValue
		}
		Enc struct {
			Algorithm  asn1.ObjectIdentifier
			Parameters asn1.RawValue
		}
	}{
		KDF: struct {
			Algorithm  asn1.ObjectIdentifier
			Parameters asn1.RawValue
		}{Algorithm: oidPBKDF2, Parameters: asn1.RawValue{FullBytes: kdfParamsDER}},
		Enc: struct {
			Algorithm  asn1.ObjectIdentifier
			Parameters asn1.RawValue
		}{Algorithm: oidAES256CBC, Parameters: asn1.RawValue{FullBytes: ivDER}},
	})
	epkiDER, _ := asn1.Marshal(struct {
		Alg struct {
			Algorithm  asn1.ObjectIdentifier
			Parameters asn1.RawValue
		}
		Data []byte
	}{
		Alg: struct {
			Algorithm  asn1.ObjectIdentifier
			Parameters asn1.RawValue
		}{Algorithm: oidPBES2, Parameters: asn1.RawValue{FullBytes: pbes2DER}},
		Data: ciphertext,
	})
	return pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: epkiDER})
}

func TestMacImportValidationEncryptedKeysAndRollback(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "appleid")
	mgr := NewAppleIDManagerAt(outDir, "", nil)

	bundle := generateTestCertBundle(t, time.Now().Add(90*24*time.Hour))

	// 1. Missing file check
	emptyDir := t.TempDir()
	_, err := mgr.ImportMac(MacImportRequest{Folder: emptyDir})
	if ae, ok := err.(*AppleIDError); !ok || ae.Code != "missing_file" {
		t.Fatalf("expected missing_file error, got %v", err)
	}

	// 2. Encrypted traditional PEM (AES-256-CBC): needs passphrase, rejects wrong, succeeds right
	srcDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(srcDir, "certificate.pem"), bundle.certPEM, 0o600)
	_ = os.WriteFile(filepath.Join(srcDir, "key.pem"), encryptTraditionalRSAPEM(t, bundle.leafKey, "AES-256-CBC", "s3cret!"), 0o600)
	_ = os.WriteFile(filepath.Join(srcDir, "validation_record.cms"), bundle.recordCMS, 0o600)
	vcfPath := filepath.Join(srcDir, "contacts.vcf")
	_ = os.WriteFile(vcfPath, []byte("BEGIN:VCARD\nEMAIL:friend@apple.com\nEND:VCARD\n"), 0o600)

	_, err = mgr.ImportMac(MacImportRequest{Folder: srcDir})
	if ae, ok := err.(*AppleIDError); !ok || ae.Code != "needs_passphrase" {
		t.Fatalf("expected needs_passphrase, got %v", err)
	}
	_, err = mgr.ImportMac(MacImportRequest{Folder: srcDir, Passphrase: "wrong"})
	if ae, ok := err.(*AppleIDError); !ok || ae.Code != "wrong_passphrase" {
		t.Fatalf("expected wrong_passphrase, got %v", err)
	}

	st, err := mgr.ImportMac(MacImportRequest{Folder: srcDir, Passphrase: "s3cret!", ContactsFile: vcfPath})
	if err != nil {
		t.Fatalf("expected MacImport success, got %v", err)
	}
	if !st.Present || st.Source != "mac" || st.ContactCount != 1 || st.CertificateUntil == nil {
		t.Fatalf("unexpected status after MacImport: %#v", st)
	}
	// Intermediate DER must be installed alongside leaf
	if !isRegularFile(filepath.Join(mgr.IdentityDir(), "intermediate.der")) {
		t.Fatal("expected intermediate.der to be installed")
	}

	// 3. Re-import with expired cert fails AND preserves existing valid identity & contacts!
	expiredBundle := generateTestCertBundle(t, time.Now().Add(-2*time.Hour))
	badDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(badDir, "certificate.pem"), expiredBundle.certPEM, 0o600)
	_ = os.WriteFile(filepath.Join(badDir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(expiredBundle.leafKey)}), 0o600)
	_ = os.WriteFile(filepath.Join(badDir, "validation_record.cms"), expiredBundle.recordCMS, 0o600)
	_, err = mgr.ImportMac(MacImportRequest{Folder: badDir})
	if ae, ok := err.(*AppleIDError); !ok || ae.Code != "expired_certificate" {
		t.Fatalf("expected expired_certificate, got %v", err)
	}
	afterFail := mgr.Status("")
	if !afterFail.Present || afterFail.ContactCount != 1 {
		t.Fatalf("expected existing identity preserved after failed import, got %#v", afterFail)
	}

	// 4. Key mismatch rejected
	otherKey, _ := rsa.GenerateKey(rand.Reader, 2048)
	_ = os.WriteFile(filepath.Join(badDir, "certificate.pem"), bundle.certPEM, 0o600)
	_ = os.WriteFile(filepath.Join(badDir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(otherKey)}), 0o600)
	_, err = mgr.ImportMac(MacImportRequest{Folder: badDir})
	if ae, ok := err.(*AppleIDError); !ok || ae.Code != "key_mismatch" {
		t.Fatalf("expected key_mismatch, got %v", err)
	}

	// 5. Bad validation_record.cms rejected
	_ = os.WriteFile(filepath.Join(badDir, "key.pem"), pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(bundle.leafKey)}), 0o600)
	_ = os.WriteFile(filepath.Join(badDir, "validation_record.cms"), []byte("not-a-record"), 0o600)
	_, err = mgr.ImportMac(MacImportRequest{Folder: badDir})
	if ae, ok := err.(*AppleIDError); !ok || ae.Code != "bad_record" {
		t.Fatalf("expected bad_record, got %v", err)
	}

	// 6. Encrypted PKCS#8 PBES2 + re-import without ContactsFile preserves existing contact_hashes.txt!
	p8Dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(p8Dir, "certificate.pem"), bundle.certPEM, 0o600)
	_ = os.WriteFile(filepath.Join(p8Dir, "key.pem"), encryptPKCS8PBES2PEM(t, bundle.leafKey, "pbes2pass"), 0o600)
	_ = os.WriteFile(filepath.Join(p8Dir, "validation_record.cms"), bundle.recordCMS, 0o600)
	stP8, err := mgr.ImportMac(MacImportRequest{Folder: p8Dir, Passphrase: "pbes2pass"})
	if err != nil {
		t.Fatalf("expected encrypted PKCS#8 import to succeed, got %v", err)
	}
	if !stP8.Present || stP8.ContactCount != 1 {
		t.Fatalf("expected preserved contact hashes on re-import, got %#v", stP8)
	}
}

func TestAppleIDStatusReusesNekoDropAndSignOutPreservesICloud(t *testing.T) {
	localApp := t.TempDir()
	outDir := filepath.Join(localApp, "nekodrop", "appleid")
	idDir := filepath.Join(outDir, "identity")
	if err := os.MkdirAll(idDir, 0o700); err != nil {
		t.Fatal(err)
	}

	bundle := generateTestCertBundle(t, time.Now().Add(30*24*time.Hour))
	_ = os.WriteFile(filepath.Join(idDir, "certificate.der"), bundle.leafCert.Raw, 0o600)
	_ = os.WriteFile(filepath.Join(idDir, "key.pk8.der"), []byte("pk8-der-placeholder"), 0o600)
	_ = os.WriteFile(filepath.Join(idDir, "validation_record.cms"), bundle.recordCMS, 0o600)
	_ = os.WriteFile(filepath.Join(idDir, "source.txt"), []byte("appleid"), 0o600)
	_ = os.WriteFile(filepath.Join(idDir, "account.txt"), []byte("user@icloud.com"), 0o600)
	_ = os.WriteFile(filepath.Join(idDir, "contact_hashes.txt"), []byte(sha256Hex("a@b.com")+"\n"), 0o600)

	// Simulate WirDrop icloud cache & device.txt
	wirDropDir := filepath.Join(localApp, "WirDrop")
	icloudDir := filepath.Join(wirDropDir, "icloud")
	_ = os.MkdirAll(icloudDir, 0o700)
	_ = os.WriteFile(filepath.Join(icloudDir, "AOSKit.dll"), []byte("cached"), 0o600)
	_ = os.WriteFile(filepath.Join(wirDropDir, "device.txt"), []byte("dev"), 0o600)

	mgr := NewAppleIDManagerAt(outDir, localApp, nil)
	st := mgr.Status("")
	if !st.Present || st.Source != "appleid" || st.Account != "user@icloud.com" || st.ContactCount != 1 || !st.HasLocalState {
		t.Fatalf("expected auto-reused NekoDrop identity, got %#v", st)
	}

	if err := mgr.SignOut(""); err != nil {
		t.Fatalf("SignOut failed: %v", err)
	}
	if _, err := os.Stat(outDir); !os.IsNotExist(err) {
		t.Fatalf("expected outDir removed on SignOut")
	}
	if _, err := os.Stat(filepath.Join(wirDropDir, "device.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected WirDrop device.txt removed on SignOut")
	}
	if !isRegularFile(filepath.Join(icloudDir, "AOSKit.dll")) {
		t.Fatal("expected WirDrop\\icloud cache to be PRESERVED on SignOut")
	}
}

func TestMoveStaleAdiInDir(t *testing.T) {
	adiDir := t.TempDir()
	now := time.Now().UTC()

	fresh := filepath.Join(adiDir, "adi.pb")
	_ = os.WriteFile(fresh, []byte("fresh"), 0o600)
	if moved := moveStaleAdiInDir(adiDir, now); moved != "" {
		t.Fatalf("fresh ADI should not be moved, got %q", moved)
	}

	oldTime := now.Add(-20 * time.Minute)
	_ = os.Chtimes(fresh, oldTime, oldTime)
	moved := moveStaleAdiInDir(adiDir, now)
	if moved == "" {
		t.Fatal("expected stale ADI to be moved to backup dir")
	}
	if !isRegularFile(filepath.Join(moved, "adi.pb")) {
		t.Fatalf("expected adi.pb inside backup dir %q", moved)
	}
	if _, err := os.Stat(fresh); !os.IsNotExist(err) {
		t.Fatal("expected original adi.pb moved away")
	}
}

func TestHelperAppleIDProcess(t *testing.T) {
	if os.Getenv("LB_FAKE_APPLEID_HELPER") != "1" {
		return
	}
	outDir := os.Getenv("APPLEID_OUT")
	idDir := filepath.Join(outDir, "identity")
	scanner := bufio.NewScanner(os.Stdin)
	if !scanner.Scan() {
		os.Exit(1)
	}
	var initReq map[string]string
	if err := json.Unmarshal(scanner.Bytes(), &initReq); err != nil {
		os.Exit(1)
	}
	if initReq["email"] == "" || initReq["password"] == "" || initReq["model"] != "MacBookPro18,3" {
		os.Exit(1)
	}

	fmt.Println(`{"ev":"progress","done":52428800,"total":104857600}`)
	fmt.Println(`{"ev":"status","msg":"waiting 10 s for Apple to sign the certificate (attempt 1)"}`)
	if os.Getenv("LB_FAKE_APPLEID_METHOD") == "sms" {
		fmt.Println(`{"ev":"status","msg":"a verification code is on the way by text message"}`)
		fmt.Println(`{"ev":"need_code","sent":true,"method":"sms"}`)
	} else {
		fmt.Println(`{"ev":"need_code","sent":true}`)
	}

	if !scanner.Scan() {
		os.Exit(2)
	}
	var codeReq map[string]string
	if err := json.Unmarshal(scanner.Bytes(), &codeReq); err != nil || codeReq["code"] != "654321" {
		fmt.Println(`{"ev":"error","msg":"bad code"}`)
		os.Exit(0)
	}

	_ = os.MkdirAll(idDir, 0o700)
	_ = os.WriteFile(filepath.Join(idDir, "certificate.der"), []byte("cert-der"), 0o600)
	_ = os.WriteFile(filepath.Join(idDir, "key.pk8.der"), []byte("key-der"), 0o600)
	_ = os.WriteFile(filepath.Join(idDir, "validation_record.cms"), []byte("cms"), 0o600)
	fmt.Println(`{"ev":"done"}`)
	os.Exit(0)
}

func TestSignInJSONLineProtocolSubprocess(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "appleid")
	mgr := NewAppleIDManagerAt(outDir, "", nil).(*defaultAppleIDManager)

	// Guard checks
	if err := mgr.SubmitCode("123456"); err == nil {
		t.Fatal("expected SubmitCode to fail when idle")
	}
	if err := mgr.StartSignIn("", "a@b.com", "pw", AppleSignInOptions{}, nil); err == nil {
		t.Fatal("expected StartSignIn to fail without appleid.exe")
	}

	// Create stub exe path so isRegularFile passes
	fakeExeDir := t.TempDir()
	fakeExe := filepath.Join(fakeExeDir, "appleid.exe")
	_ = os.WriteFile(fakeExe, []byte("stub"), 0o600)

	mgr.cmdFn = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperAppleIDProcess$")
		cmd.Env = append(os.Environ(), "LB_FAKE_APPLEID_HELPER=1")
		return cmd
	}

	needCodeCh := make(chan struct{}, 1)
	doneCh := make(chan struct{}, 1)
	var mu sync.Mutex
	var states []string
	onChange := func() {
		st := mgr.Status(fakeExe)
		mu.Lock()
		states = append(states, st.SignInState)
		mu.Unlock()
		if st.SignInState == "need_code" {
			select {
			case needCodeCh <- struct{}{}:
			default:
			}
		}
		if st.SignInState == "done" || st.SignInState == "error" {
			select {
			case doneCh <- struct{}{}:
			default:
			}
		}
	}

	if err := mgr.StartSignIn(fakeExe, "Tester@iCloud.com", "TopSecretPassword123", AppleSignInOptions{Region: "global", CountryCode: "1"}, onChange); err != nil {
		t.Fatalf("StartSignIn failed: %v", err)
	}

	select {
	case <-needCodeCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for need_code, states=%v", states)
	}

	stNeed := mgr.Status(fakeExe)
	if !stNeed.SignInSent || stNeed.SignInState != "need_code" || stNeed.SignInMethod != "device" {
		t.Fatalf("unexpected need_code status: %#v", stNeed)
	}

	if err := mgr.SubmitCode("654321"); err != nil {
		t.Fatalf("SubmitCode failed: %v", err)
	}

	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for done, states=%v", states)
	}

	stDone := mgr.Status(fakeExe)
	if stDone.SignInState != "done" || !stDone.Present || stDone.Source != "appleid" || stDone.Account != "tester@icloud.com" || stDone.Region != "global" || stDone.CountryCode != "1" {
		t.Fatalf("unexpected done status: %#v", stDone)
	}
}

func TestSignInSMSMethodProtocolSubprocess(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "appleid")
	mgr := NewAppleIDManagerAt(outDir, "", nil).(*defaultAppleIDManager)
	fakeExe := filepath.Join(t.TempDir(), "appleid.exe")
	_ = os.WriteFile(fakeExe, []byte("stub"), 0o600)

	mgr.cmdFn = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperAppleIDProcess$")
		cmd.Env = append(os.Environ(), "LB_FAKE_APPLEID_HELPER=1", "LB_FAKE_APPLEID_METHOD=sms")
		return cmd
	}

	needCodeCh := make(chan struct{}, 1)
	doneCh := make(chan struct{}, 1)
	onChange := func() {
		st := mgr.Status(fakeExe)
		if st.SignInState == "need_code" {
			select {
			case needCodeCh <- struct{}{}:
			default:
			}
		}
		if st.SignInState == "done" || st.SignInState == "error" {
			select {
			case doneCh <- struct{}{}:
			default:
			}
		}
	}

	if err := mgr.StartSignIn(fakeExe, "13800138000", "TopSecretPassword123", AppleSignInOptions{Region: "cn"}, onChange); err != nil {
		t.Fatalf("StartSignIn failed: %v", err)
	}
	select {
	case <-needCodeCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SMS need_code")
	}

	stNeed := mgr.Status(fakeExe)
	if stNeed.SignInState != "need_code" || stNeed.SignInMethod != "sms" || !strings.Contains(stNeed.SignInMessage, "短信") {
		t.Fatalf("unexpected SMS need_code status: %#v", stNeed)
	}

	if err := mgr.SubmitCode("654321"); err != nil {
		t.Fatalf("SubmitCode failed: %v", err)
	}
	select {
	case <-doneCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for SMS done")
	}

	stDone := mgr.Status(fakeExe)
	if stDone.SignInState != "done" || !stDone.Present || stDone.Account != "+8613800138000" {
		t.Fatalf("unexpected SMS done status: %#v", stDone)
	}
}

func TestHelperAppleIDRefreshProcess(t *testing.T) {
	mode := os.Getenv("LB_FAKE_APPLEID_REFRESH")
	if mode == "" {
		return
	}
	outDir := os.Getenv("APPLEID_OUT")
	idDir := filepath.Join(outDir, "identity")
	switch mode {
	case "grant":
		_ = os.MkdirAll(idDir, 0o700)
		_ = os.WriteFile(filepath.Join(idDir, "certificate.der"), []byte("cert-der"), 0o600)
		_ = os.WriteFile(filepath.Join(idDir, "key.pk8.der"), []byte("key-der"), 0o600)
		_ = os.WriteFile(filepath.Join(idDir, "validation_record.cms"), []byte("cms"), 0o600)
		os.Exit(0)
	case "signed_out":
		os.Exit(2)
	default:
		os.Exit(0)
	}
}

func TestRefreshClearsPendingLaterAndSignedOutStates(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "appleid")
	idDir := filepath.Join(outDir, "identity")
	if err := os.MkdirAll(idDir, 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(idDir, "source.txt"), []byte("appleid"), 0o600)

	fakeExe := filepath.Join(t.TempDir(), "appleid.exe")
	_ = os.WriteFile(fakeExe, []byte("stub"), 0o600)

	mgr := NewAppleIDManagerAt(outDir, "", nil).(*defaultAppleIDManager)
	mgr.mu.Lock()
	mgr.signInState = "later"
	mgr.pending = true
	mgr.signInMessage = "pending cert"
	mgr.mu.Unlock()

	mgr.cmdFn = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperAppleIDRefreshProcess$")
		cmd.Env = append(os.Environ(), "LB_FAKE_APPLEID_REFRESH=grant")
		return cmd
	}

	st, err := mgr.Refresh(fakeExe)
	if err != nil {
		t.Fatalf("expected Refresh to succeed, got %v", err)
	}
	if !st.Present || st.SignInState != "idle" || st.Pending || st.SignInMessage != "" {
		t.Fatalf("expected pending later state cleared after Refresh, got %#v", st)
	}

	// Verify signed_out (exit code 2) clears later/pending state too
	mgr.mu.Lock()
	mgr.signInState = "later"
	mgr.pending = true
	mgr.signInMessage = "pending cert"
	mgr.mu.Unlock()
	mgr.cmdFn = func(ctx context.Context, _ string, _ ...string) *exec.Cmd {
		cmd := exec.CommandContext(ctx, os.Args[0], "-test.run=^TestHelperAppleIDRefreshProcess$")
		cmd.Env = append(os.Environ(), "LB_FAKE_APPLEID_REFRESH=signed_out")
		return cmd
	}
	stOut, err := mgr.Refresh(fakeExe)
	if ae, ok := err.(*AppleIDError); !ok || ae.Code != "signed_out" {
		t.Fatalf("expected signed_out error, got %v", err)
	}
	if stOut.SignInState != "idle" || stOut.Pending || stOut.SignInMessage != "" {
		t.Fatalf("expected pending state cleared on signed_out, got %#v", stOut)
	}
}

func TestMacImportSkipsLeadingNonKeyPEMBlockAndRedactsErrors(t *testing.T) {
	outDir := filepath.Join(t.TempDir(), "appleid")
	mgr := NewAppleIDManagerAt(outDir, "", nil)
	bundle := generateTestCertBundle(t, time.Now().Add(30*24*time.Hour))

	srcDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(srcDir, "certificate.pem"), bundle.certPEM, 0o600)
	// Prepend a non-key PEM block (CERTIFICATE) before the RSA PRIVATE KEY block
	keyWithLeadingBlock := append(
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: bundle.leafCert.Raw}),
		pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(bundle.leafKey)})...,
	)
	_ = os.WriteFile(filepath.Join(srcDir, "key.pem"), keyWithLeadingBlock, 0o600)
	_ = os.WriteFile(filepath.Join(srcDir, "validation_record.cms"), bundle.recordCMS, 0o600)

	st, err := mgr.ImportMac(MacImportRequest{Folder: srcDir})
	if err != nil || !st.Present {
		t.Fatalf("expected MacImport to skip leading non-key PEM block, got st=%#v err=%v", st, err)
	}

	sanitized := sanitizeAppleIDError(`open C:\Users\Alice\AppData\Local\WirDrop\adi.pb failed (-22410)`)
	if strings.Contains(sanitized, `C:\Users\Alice`) || !strings.Contains(sanitized, "<path>") || !strings.Contains(sanitized, "-22410") {
		t.Fatalf("expected Windows path redacted while keeping error code, got %q", sanitized)
	}
}

func TestAppleIDErrorExplanationAndProgressTranslation(t *testing.T) {
	explained := explainAppleIDFailure("Enter the correct password for this Apple Account. (-22406)")
	if !strings.Contains(explained, "-22406") || !strings.Contains(explained, "主密码") {
		t.Fatalf("expected Chinese -22406 explanation, got %q", explained)
	}
	explained405 := explainAppleIDFailure("Apple didn't text a verification code (HTTP 405 Method Not Allowed)")
	if !strings.Contains(explained405, "HTTP 405") || !strings.Contains(explained405, "短信验证码") {
		t.Fatalf("expected Chinese SMS failure explanation, got %q", explained405)
	}
	explainedRefused := explainAppleIDFailure("the verification code was refused (HTTP 400)")
	if !strings.Contains(explainedRefused, "6 位验证码校验失败") {
		t.Fatalf("expected Chinese verification code refused explanation, got %q", explainedRefused)
	}
	if got := translateAppleIDProgress("signing in"); !strings.Contains(got, "验证 Apple ID") {
		t.Fatalf("expected translated signing in status, got %q", got)
	}
	if got := translateAppleIDProgress("a verification code is on the way by text message"); !strings.Contains(got, "短信验证码") {
		t.Fatalf("expected translated SMS progress status, got %q", got)
	}
	if got := translateAppleIDProgress("unpacking iCloud for Windows"); !strings.Contains(got, "解压") {
		t.Fatalf("expected translated unpacking status, got %q", got)
	}
}

func TestAppleRegionAccountNormalizationAndClientHeaders(t *testing.T) {
	if r, cc := resolveAppleRegionAndCC("cn", ""); r != "cn" || cc != "86" {
		t.Fatalf("expected cn/86, got %s/%s", r, cc)
	}
	if r, cc := resolveAppleRegionAndCC("global", ""); r != "global" || cc == "86" || cc == "" {
		t.Fatalf("expected global with non-86 calling code, got %s/%s", r, cc)
	}
	if r, cc := resolveAppleRegionAndCC("global", "+852"); r != "global" || cc != "852" {
		t.Fatalf("expected global/852, got %s/%s", r, cc)
	}

	if got := normalizeAppleAccount("  Alice@iCloud.COM ", "global"); got != "alice@icloud.com" {
		t.Fatalf("expected lowercased email, got %q", got)
	}
	if got := normalizeAppleAccount("138 0013-8000", "cn"); got != "+8613800138000" {
		t.Fatalf("expected +86 normalized CN mobile, got %q", got)
	}
	if got := normalizeAppleAccount("13800138000", "global"); got != "13800138000" {
		t.Fatalf("expected global number unchanged without +86, got %q", got)
	}

	ci, ua := resolveAppleClientHeaders(AppleSignInOptions{ClientProfile: "macos-akd", UserAgent: "akd/1.0"})
	if !strings.Contains(ci, "com.apple.akd/1.0") || ua != "akd/1.0" {
		t.Fatalf("unexpected resolved client headers: ci=%q ua=%q", ci, ua)
	}
	if ci2, _ := resolveAppleClientHeaders(AppleSignInOptions{ClientInfo: "bad\nheader"}); ci2 != "" {
		t.Fatalf("expected control-char header rejected, got %q", ci2)
	}
}
