package files

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/XyUFlaW1eSs/LocalBridge/internal/eventbus"
)

type failingReader struct {
	prefix []byte
	offset int
	err    error
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.offset < len(r.prefix) {
		n := copy(p, r.prefix[r.offset:])
		r.offset += n
		return n, nil
	}
	return 0, r.err
}

func TestQuickDigestSmallAndLargeFilesAndSameMsTampering(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxFileBytes = 2 * 1024 * 1024
	cfg.MaxTotalBytes = 4 * 1024 * 1024

	dir := t.TempDir()
	smallPath := filepath.Join(dir, "small.bin")
	exactThresholdPath := filepath.Join(dir, "exact-192k.bin")
	largePath := filepath.Join(dir, "large.bin")

	smallData := bytes.Repeat([]byte("S"), 1024)
	if err := os.WriteFile(smallPath, smallData, 0600); err != nil {
		t.Fatal(err)
	}
	exactData := bytes.Repeat([]byte("E"), quickDigestFullThreshold)
	if err := os.WriteFile(exactThresholdPath, exactData, 0600); err != nil {
		t.Fatal(err)
	}
	largeSize := int64(quickDigestFullThreshold + 256*1024)
	largeHash := writeDeterministicFile(t, largePath, largeSize)

	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	share, err := store.CreateShare([]string{smallPath, exactThresholdPath, largePath}, "quick-digest-sizes", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	store.mu.RLock()
	stored := store.shares[share.ID]
	store.mu.RUnlock()

	if len(stored.Files) != 3 {
		t.Fatalf("stored files=%d want=3", len(stored.Files))
	}
	for i := 0; i < 2; i++ {
		sf := stored.Files[i]
		if sf.ModTimeUnixNano == 0 || sf.QuickDigest == "" || sf.QuickDigest != sf.SHA256 {
			t.Fatalf("small/threshold file[%d] expected QuickDigest == SHA256 and non-zero ModTimeUnixNano, got %#v", i, sf)
		}
	}
	largeSF := stored.Files[2]
	if largeSF.ModTimeUnixNano == 0 || largeSF.QuickDigest == "" || largeSF.SHA256 != largeHash || largeSF.QuickDigest == largeSF.SHA256 {
		t.Fatalf("large file expected distinct QuickDigest and valid SHA256, got %#v", largeSF)
	}

	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()

	// Verify HEAD and Range succeed before tampering.
	largeURL := server.URL + "/share/" + share.Token + "/files/" + largeSF.ID
	headReq, _ := http.NewRequest(http.MethodHead, largeURL, nil)
	headRes, err := server.Client().Do(headReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = headRes.Body.Close()
	if headRes.StatusCode != http.StatusOK {
		t.Fatalf("HEAD large file status=%d want=200", headRes.StatusCode)
	}

	// Same-size, same-timestamp tampering on sampled regions (first, middle, last 64 KiB) must return 410 Gone.
	largeInfo, err := os.Stat(largePath)
	if err != nil {
		t.Fatal(err)
	}
	origModTime := largeInfo.ModTime()
	sampledOffsets := []int64{
		17,
		(largeSize-quickDigestChunkBytes)/2 + 123,
		largeSize - 19,
	}
	for _, offset := range sampledOffsets {
		backup, err := os.ReadFile(largePath)
		if err != nil {
			t.Fatal(err)
		}
		tampered := append([]byte(nil), backup...)
		tampered[offset] ^= 0xff
		if err := os.WriteFile(largePath, tampered, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(largePath, origModTime, origModTime); err != nil {
			t.Fatal(err)
		}

		for _, method := range []string{http.MethodGet, http.MethodHead} {
			req, _ := http.NewRequest(method, largeURL, nil)
			res, err := server.Client().Do(req)
			if err != nil {
				t.Fatal(err)
			}
			_ = res.Body.Close()
			if res.StatusCode != http.StatusGone {
				t.Fatalf("%s on same-ms tampered large file at offset %d status=%d want=410", method, offset, res.StatusCode)
			}
		}
		rangeReq, _ := http.NewRequest(http.MethodGet, largeURL, nil)
		rangeReq.Header.Set("Range", "bytes=0-15")
		rangeRes, err := server.Client().Do(rangeReq)
		if err != nil {
			t.Fatal(err)
		}
		_ = rangeRes.Body.Close()
		if rangeRes.StatusCode != http.StatusGone {
			t.Fatalf("Range on same-ms tampered large file at offset %d status=%d want=410", offset, rangeRes.StatusCode)
		}

		// Restore original bytes and modtime before next offset.
		if err := os.WriteFile(largePath, backup, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(largePath, origModTime, origModTime); err != nil {
			t.Fatal(err)
		}
	}

	// Same-size, same-timestamp tampering on small file must also return 410 Gone.
	smallInfo, err := os.Stat(smallPath)
	if err != nil {
		t.Fatal(err)
	}
	smallOrigMod := smallInfo.ModTime()
	smallTampered := append([]byte(nil), smallData...)
	smallTampered[500] ^= 0xff
	if err := os.WriteFile(smallPath, smallTampered, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(smallPath, smallOrigMod, smallOrigMod); err != nil {
		t.Fatal(err)
	}
	smallRes, err := server.Client().Get(server.URL + "/share/" + share.Token + "/files/" + share.Files[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	_ = smallRes.Body.Close()
	if smallRes.StatusCode != http.StatusGone {
		t.Fatalf("same-ms tampered small file status=%d want=410", smallRes.StatusCode)
	}
}

func TestLegacyFilesJSONFallbackAndDownloadEvents(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxFileBytes = 2 * 1024 * 1024
	cfg.MaxTotalBytes = 4 * 1024 * 1024

	largePath := filepath.Join(t.TempDir(), "legacy-large.bin")
	largeSize := int64(quickDigestFullThreshold + 128*1024)
	writeDeterministicFile(t, largePath, largeSize)

	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	share, err := store.CreateShare([]string{largePath}, "legacy-fallback", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	// Strip mod_time_unix_nano and quick_digest from files.json to simulate a legacy store file.
	raw, err := os.ReadFile(cfg.StorePath)
	if err != nil {
		t.Fatal(err)
	}
	var state fileState
	if err := json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	for i := range state.Shares {
		for j := range state.Shares[i].Files {
			state.Shares[i].Files[j].ModTimeUnixNano = 0
			state.Shares[i].Files[j].QuickDigest = ""
		}
	}
	legacyBytes, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg.StorePath, legacyBytes, 0600); err != nil {
		t.Fatal(err)
	}

	reloaded, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	bus := eventbus.New()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	sentEvents := bus.Subscribe(ctx, eventbus.FileSent, 4)

	module := NewWithStoreAndBus(reloaded, bus, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()

	fileURL := server.URL + "/share/" + share.Token + "/files/" + share.Files[0].ID

	// HEAD and Range should work without publishing file.sent.
	headReq, _ := http.NewRequest(http.MethodHead, fileURL, nil)
	headRes, err := server.Client().Do(headReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = headRes.Body.Close()
	if headRes.StatusCode != http.StatusOK {
		t.Fatalf("legacy HEAD status=%d want=200", headRes.StatusCode)
	}
	assertNoSentEvent(t, sentEvents, "legacy HEAD")

	rangeReq, _ := http.NewRequest(http.MethodGet, fileURL, nil)
	rangeReq.Header.Set("Range", "bytes=0-1023")
	rangeRes, err := server.Client().Do(rangeReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = rangeRes.Body.Close()
	if rangeRes.StatusCode != http.StatusPartialContent {
		t.Fatalf("legacy Range status=%d want=206", rangeRes.StatusCode)
	}
	assertNoSentEvent(t, sentEvents, "legacy Range")

	// Full GET should succeed and emit file.sent.
	fullRes, err := server.Client().Get(fileURL)
	if err != nil {
		t.Fatal(err)
	}
	fullBody := readBytes(fullRes)
	if fullRes.StatusCode != http.StatusOK || int64(len(fullBody)) != largeSize {
		t.Fatalf("legacy full GET status=%d len=%d want=%d", fullRes.StatusCode, len(fullBody), largeSize)
	}
	assertSentFileEvent(t, sentEvents, share.ID, share.Files[0], largePath)

	// Tamper a byte outside QuickDigest's sampled regions while preserving mtime:
	// legacy fallback must still run full fileSHA256 and return 410 Gone.
	info, err := os.Stat(largePath)
	if err != nil {
		t.Fatal(err)
	}
	origMod := info.ModTime()
	data, err := os.ReadFile(largePath)
	if err != nil {
		t.Fatal(err)
	}
	data[quickDigestChunkBytes+100] ^= 0xff
	if err := os.WriteFile(largePath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(largePath, origMod, origMod); err != nil {
		t.Fatal(err)
	}
	tamperedRes, err := server.Client().Get(fileURL)
	if err != nil {
		t.Fatal(err)
	}
	_ = tamperedRes.Body.Close()
	if tamperedRes.StatusCode != http.StatusGone {
		t.Fatalf("legacy full SHA256 tamper check status=%d want=410", tamperedRes.StatusCode)
	}
	assertNoSentEvent(t, sentEvents, "legacy tampered GET")
}

func TestShouldTrackFullDownloadHelper(t *testing.T) {
	if req := httptest.NewRequest(http.MethodHead, "/share/t/files/f", nil); shouldTrackFullDownload(req) {
		t.Fatal("HEAD request should not allocate download tracker")
	}
	rangeReq := httptest.NewRequest(http.MethodGet, "/share/t/files/f", nil)
	rangeReq.Header.Set("Range", "bytes=0-10")
	if shouldTrackFullDownload(rangeReq) {
		t.Fatal("Range request should not allocate download tracker")
	}
	condReq := httptest.NewRequest(http.MethodGet, "/share/t/files/f", nil)
	condReq.Header.Set("If-Modified-Since", time.Now().UTC().Format(http.TimeFormat))
	if shouldTrackFullDownload(condReq) {
		t.Fatal("conditional request should not allocate download tracker")
	}
	fullReq := httptest.NewRequest(http.MethodGet, "/share/t/files/f", nil)
	if !shouldTrackFullDownload(fullReq) {
		t.Fatal("plain GET request should use full download tracker")
	}
}

func TestRLockFastPathAllowsConcurrentReadersWithoutUpgrade(t *testing.T) {
	cfg := testConfig(t)
	sourcePath := filepath.Join(t.TempDir(), "rlock.txt")
	if err := os.WriteFile(sourcePath, []byte("rlock test"), 0600); err != nil {
		t.Fatal(err)
	}
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	share, err := store.CreateShare([]string{sourcePath}, "rlock-share", now)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := store.CreateReceiver(now)
	if err != nil {
		t.Fatal(err)
	}

	// Hold RLock on the store. Any method that attempts to acquire Lock() would deadlock.
	store.mu.RLock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if shares := store.ListShares(now); len(shares) != 1 {
			t.Errorf("ListShares=%d want=1", len(shares))
		}
		if receivers := store.ListReceivers(now); len(receivers) != 1 {
			t.Errorf("ListReceivers=%d want=1", len(receivers))
		}
		if got, ok := store.PublicShare(share.Token, now); !ok || got.ID != share.ID {
			t.Errorf("PublicShare ok=%v id=%q", ok, got.ID)
		}
		if sid, f, p, ok := store.SourceFile(share.Token, share.Files[0].ID, now); !ok || sid != share.ID || f.ID != share.Files[0].ID || p == "" {
			t.Errorf("SourceFile ok=%v sid=%q", ok, sid)
		}
		if got, ok := store.GetShare(share.ID, now); !ok || got.ID != share.ID {
			t.Errorf("GetShare ok=%v id=%q", ok, got.ID)
		}
		if got, ok := store.ShareCapability(share.ID, now); !ok || got.Token == "" {
			t.Errorf("ShareCapability ok=%v", ok)
		}
		if got, ok := store.Receiver(receiver.Token, now); !ok || got.ID != receiver.ID {
			t.Errorf("Receiver ok=%v id=%q", ok, got.ID)
		}
		if got, ok := store.ActiveReceiver(now); !ok || got.ID != receiver.ID {
			t.Errorf("ActiveReceiver ok=%v id=%q", ok, got.ID)
		}
	}()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		store.mu.RUnlock()
		t.Fatal("read path deadlocked while RLock was held, indicating unexpected Lock() upgrade")
	}
	store.mu.RUnlock()

	// Now advance time past TTL and verify expiration upgrades to Lock() and persists.
	expiredAt := now.Add(2 * time.Hour)
	shares := store.ListShares(expiredAt)
	if len(shares) != 1 || shares[0].Status != shareStatusExpired {
		t.Fatalf("expected expired share after TTL, got %#v", shares)
	}
	if _, ok := store.Receiver(receiver.Token, expiredAt); ok {
		t.Fatal("expired receiver should no longer be active")
	}
	reloaded, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := reloaded.GetShare(share.ID, expiredAt); !ok || got.Status != shareStatusExpired {
		t.Fatalf("expired status was not persisted across reload: got=%#v ok=%v", got, ok)
	}
}

func TestStreamingUploadValidationRetryAndStateCleanup(t *testing.T) {
	cfg := testConfig(t)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	server := httptest.NewServer(mux)
	defer server.Close()

	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}

	payload := bytes.Repeat([]byte("chunk-data-"), 20000) // ~200 KB
	sum := sha256.Sum256(payload)
	expectedHash := hex.EncodeToString(sum[:])

	upload, status := createUploadOverHTTP(t, server.Client(), server.URL, receiver.Token, "stream.bin", int64(len(payload)), expectedHash, "stream-key-1", "stream-session")
	if status != http.StatusCreated {
		t.Fatalf("create upload status=%d", status)
	}

	chunk1 := payload[:len(payload)/2]
	chunk2 := payload[len(payload)/2:]

	// 1. Failing io.Reader on UploadStream must not advance ReceivedBytes and must invalidate incremental hash safely.
	_, failErr := store.UploadStream(upload.ID, receiver.Token, 0, int64(len(payload)), int64(len(chunk1)), &failingReader{
		prefix: chunk1[:1024],
		err:    errors.New("simulated network drop"),
	}, time.Now().UTC())
	if !errors.Is(failErr, errBadChunkBody) {
		t.Fatalf("expected errBadChunkBody on reader failure, got %v", failErr)
	}
	if cur, ok := store.GetUpload(upload.ID); !ok || cur.ReceivedBytes != 0 {
		t.Fatalf("ReceivedBytes advanced after failed read: %#v", cur)
	}

	// 2. Trailing bytes beyond Content-Range (chunked encoding without Content-Length) must return 400 Bad Request.
	overReq, err := http.NewRequest(http.MethodPut, server.URL+"/receive/"+receiver.Token+"/uploads/"+upload.ID, bytes.NewReader(append(append([]byte(nil), chunk1...), 'X')))
	if err != nil {
		t.Fatal(err)
	}
	overReq.ContentLength = -1
	overReq.Header.Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(chunk1)-1, len(payload)))
	overRes, err := server.Client().Do(overReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = overRes.Body.Close()
	if overRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("oversized body status=%d want=400", overRes.StatusCode)
	}

	// 3. Short body must return 400 Bad Request.
	shortReq, err := http.NewRequest(http.MethodPut, server.URL+"/receive/"+receiver.Token+"/uploads/"+upload.ID, bytes.NewReader(chunk1[:len(chunk1)-5]))
	if err != nil {
		t.Fatal(err)
	}
	shortReq.ContentLength = -1
	shortReq.Header.Set("Content-Range", fmt.Sprintf("bytes 0-%d/%d", len(chunk1)-1, len(payload)))
	shortRes, err := server.Client().Do(shortReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = shortRes.Body.Close()
	if shortRes.StatusCode != http.StatusBadRequest {
		t.Fatalf("short body status=%d want=400", shortRes.StatusCode)
	}

	// 4. Retry chunk1 cleanly and complete with chunk2.
	up1, err := store.UploadStream(upload.ID, receiver.Token, 0, int64(len(payload)), int64(len(chunk1)), bytes.NewReader(chunk1), time.Now().UTC())
	if err != nil || up1.ReceivedBytes != int64(len(chunk1)) {
		t.Fatalf("retry chunk1 failed: up=%#v err=%v", up1, err)
	}
	// Replay chunk1 via stream (both matching and conflicting).
	if replayed, err := store.UploadStream(upload.ID, receiver.Token, 0, int64(len(payload)), int64(len(chunk1)), bytes.NewReader(chunk1), time.Now().UTC()); err != nil || replayed.ReceivedBytes != int64(len(chunk1)) {
		t.Fatalf("stream replay failed: %#v err=%v", replayed, err)
	}
	badChunk1 := append([]byte(nil), chunk1...)
	badChunk1[100] ^= 0xff
	if _, err := store.UploadStream(upload.ID, receiver.Token, 0, int64(len(payload)), int64(len(chunk1)), bytes.NewReader(badChunk1), time.Now().UTC()); err == nil {
		t.Fatal("conflicting stream replay should fail")
	}

	up2, err := store.UploadStream(upload.ID, receiver.Token, int64(len(chunk1)), int64(len(payload)), int64(len(chunk2)), bytes.NewReader(chunk2), time.Now().UTC())
	if err != nil || up2.Status != uploadStatusDone {
		t.Fatalf("chunk2 failed: up=%#v err=%v", up2, err)
	}

	// Verify completed replay via HTTP PUT works and cleans up uploadStates.
	replayDoneReq, _ := http.NewRequest(http.MethodPut, server.URL+"/receive/"+receiver.Token+"/uploads/"+upload.ID, bytes.NewReader(chunk2))
	replayDoneReq.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", len(chunk1), len(payload)-1, len(payload)))
	replayDoneRes, err := server.Client().Do(replayDoneReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = replayDoneRes.Body.Close()
	if replayDoneRes.StatusCode != http.StatusCreated {
		t.Fatalf("completed replay status=%d want=201", replayDoneRes.StatusCode)
	}

	// Verify failed hash and rejected upload also clean up uploadStates.
	badHashUpload, err := store.CreateUpload(receiver.Token, "bad-hash.bin", 4, strings.Repeat("0", 64), "bad-hash-cleanup", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.UploadStream(badHashUpload.ID, receiver.Token, 0, 4, 4, strings.NewReader("abcd"), time.Now().UTC()); err == nil {
		t.Fatal("expected sha256 mismatch error")
	}

	pendingUpload, _, err := store.CreateUploadWithApproval(receiver.Token, "reject-cleanup.bin", 4, "", "reject-cleanup", false, time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RejectUpload(pendingUpload.ID, time.Now().UTC()); err != nil {
		t.Fatal(err)
	}

	store.uploadStatesMu.Lock()
	remainingStates := len(store.uploadStates)
	store.uploadStatesMu.Unlock()
	if remainingStates != 0 {
		t.Fatalf("expected 0 remaining per-upload states after completion/failure/rejection, got %d", remainingStates)
	}
}

func TestConcurrentStreamingUploads(t *testing.T) {
	cfg := testConfig(t)
	cfg.MaxFileBytes = 2 * 1024 * 1024
	cfg.MaxTotalBytes = 16 * 1024 * 1024

	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	server := newFilesHTTPServer(store)
	defer server.Close()

	const (
		workers   = 4
		fileSize  = 512 * 1024
		chunkSize = 64 * 1024
	)
	var wg sync.WaitGroup
	errs := make(chan error, workers)

	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(workerIdx int) {
			defer wg.Done()
			data := bytes.Repeat([]byte{byte('A' + workerIdx)}, fileSize)
			sum := sha256.Sum256(data)
			expectedHash := hex.EncodeToString(sum[:])

			name := fmt.Sprintf("concurrent-%d.bin", workerIdx)
			upload, status, err := store.CreateUploadWithApprovalAndSession(receiver.Token, name, fileSize, expectedHash, fmt.Sprintf("conc-key-%d", workerIdx), "conc-batch", true, time.Now().UTC())
			if err != nil {
				errs <- fmt.Errorf("worker %d create: %w", workerIdx, err)
				return
			}
			_ = status
			for offset := int64(0); offset < fileSize; offset += chunkSize {
				end := offset + chunkSize
				if end > fileSize {
					end = fileSize
				}
				req, err := http.NewRequest(http.MethodPut, server.URL+"/receive/"+receiver.Token+"/uploads/"+upload.ID, bytes.NewReader(data[offset:end]))
				if err != nil {
					errs <- err
					return
				}
				req.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, end-1, fileSize))
				res, err := server.Client().Do(req)
				if err != nil {
					errs <- err
					return
				}
				var updated Upload
				decodeErr := json.NewDecoder(res.Body).Decode(&updated)
				_ = res.Body.Close()
				if decodeErr != nil {
					errs <- decodeErr
					return
				}
				wantStatus := http.StatusOK
				if end == fileSize {
					wantStatus = http.StatusCreated
				}
				if res.StatusCode != wantStatus || updated.ReceivedBytes != end {
					errs <- fmt.Errorf("worker %d offset=%d status=%d received=%d want=%d/%d", workerIdx, offset, res.StatusCode, updated.ReceivedBytes, wantStatus, end)
					return
				}
			}
		}(w)
	}

	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}

	receives := store.ListReceives()
	if len(receives) != workers {
		t.Fatalf("receives=%d want=%d", len(receives), workers)
	}
	for _, rec := range receives {
		actualHash, actualSize := hashFileStreaming(t, rec.Path)
		if actualSize != fileSize || actualHash != rec.SHA256 {
			t.Fatalf("received file %s size=%d hash=%s want size=%d hash=%s", rec.Name, actualSize, actualHash, fileSize, rec.SHA256)
		}
	}
	store.uploadStatesMu.Lock()
	remainingStates := len(store.uploadStates)
	store.uploadStatesMu.Unlock()
	if remainingStates != 0 {
		t.Fatalf("expected 0 uploadStates after concurrent uploads, got %d", remainingStates)
	}
}
