package files

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

const (
	largeResumeChunkSize = 4 * 1024 * 1024
	largeResumeFileSize  = int64(largeResumeChunkSize) + 1024*1024 + 257
	streamBufferSize     = 64 * 1024
)

type deterministicStream struct {
	offset int64
}

func (r *deterministicStream) Read(buffer []byte) (int, error) {
	for index := range buffer {
		position := r.offset + int64(index)
		buffer[index] = byte((position*31 + position/251 + 17) % 256)
	}
	r.offset += int64(len(buffer))
	return len(buffer), nil
}

func writeDeterministicFile(t *testing.T, path string, size int64) string {
	t.Helper()
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	written, copyErr := io.CopyBuffer(io.MultiWriter(file, digest), io.LimitReader(&deterministicStream{}, size), make([]byte, streamBufferSize))
	closeErr := file.Close()
	if copyErr != nil {
		t.Fatalf("stream deterministic file: %v", copyErr)
	}
	if closeErr != nil {
		t.Fatalf("close deterministic file: %v", closeErr)
	}
	if written != size {
		t.Fatalf("deterministic file size=%d want=%d", written, size)
	}
	return hex.EncodeToString(digest.Sum(nil))
}

func hashFileStreaming(t *testing.T, path string) (string, int64) {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	count, copyErr := io.CopyBuffer(digest, file, make([]byte, streamBufferSize))
	closeErr := file.Close()
	if copyErr != nil {
		t.Fatalf("stream received file: %v", copyErr)
	}
	if closeErr != nil {
		t.Fatalf("close received file: %v", closeErr)
	}
	return hex.EncodeToString(digest.Sum(nil)), count
}

func TestLargeDownloadResumesWithHTTPRange(t *testing.T) {
	cfg := testConfig(t)
	sourcePath := filepath.Join(t.TempDir(), "large-download.bin")
	expectedHash := writeDeterministicFile(t, sourcePath, largeResumeFileSize)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	share, err := store.CreateShare([]string{sourcePath}, "large-download-resume", time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	testServer := httptest.NewServer(mux)
	defer testServer.Close()

	fileURL := testServer.URL + "/share/" + share.Token + "/files/" + share.Files[0].ID
	firstResponse, err := testServer.Client().Get(fileURL)
	if err != nil {
		t.Fatal(err)
	}
	if firstResponse.StatusCode != http.StatusOK {
		_ = firstResponse.Body.Close()
		t.Fatalf("initial download status=%d want=%d", firstResponse.StatusCode, http.StatusOK)
	}
	prefixSize := int64(1024*1024 + 113)
	combinedDigest := sha256.New()
	prefixBytes, copyErr := io.CopyN(combinedDigest, firstResponse.Body, prefixSize)
	closeErr := firstResponse.Body.Close()
	if copyErr != nil {
		t.Fatalf("read interrupted download prefix at offset %d: %v", prefixBytes, copyErr)
	}
	if closeErr != nil {
		t.Fatalf("close interrupted download: %v", closeErr)
	}
	if prefixBytes != prefixSize {
		t.Fatalf("initial prefix bytes=%d want=%d", prefixBytes, prefixSize)
	}

	resumeRequest, err := http.NewRequest(http.MethodGet, fileURL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resumeRequest.Header.Set("Range", fmt.Sprintf("bytes=%d-", prefixBytes))
	resumeResponse, err := testServer.Client().Do(resumeRequest)
	if err != nil {
		t.Fatal(err)
	}
	defer resumeResponse.Body.Close()
	remaining := largeResumeFileSize - prefixBytes
	expectedRange := fmt.Sprintf("bytes %d-%d/%d", prefixBytes, largeResumeFileSize-1, largeResumeFileSize)
	if resumeResponse.StatusCode != http.StatusPartialContent || resumeResponse.Header.Get("Content-Range") != expectedRange || resumeResponse.Header.Get("Accept-Ranges") != "bytes" || resumeResponse.Header.Get("Content-Length") != strconv.FormatInt(remaining, 10) || resumeResponse.ContentLength != remaining {
		t.Fatalf("resume response status=%d content-range=%q accept-ranges=%q content-length=%q parsed-length=%d; want status=206 range=%q remaining=%d", resumeResponse.StatusCode, resumeResponse.Header.Get("Content-Range"), resumeResponse.Header.Get("Accept-Ranges"), resumeResponse.Header.Get("Content-Length"), resumeResponse.ContentLength, expectedRange, remaining)
	}
	resumedBytes, err := io.CopyBuffer(combinedDigest, resumeResponse.Body, make([]byte, streamBufferSize))
	if err != nil {
		t.Fatalf("stream resumed download from offset %d: %v", prefixBytes, err)
	}
	if resumedBytes != remaining || prefixBytes+resumedBytes != largeResumeFileSize {
		t.Fatalf("resumed bytes=%d total=%d want remaining=%d total=%d", resumedBytes, prefixBytes+resumedBytes, remaining, largeResumeFileSize)
	}
	actualHash := hex.EncodeToString(combinedDigest.Sum(nil))
	if actualHash != expectedHash {
		t.Fatalf("resumed download sha256=%s want=%s", actualHash, expectedHash)
	}
}

func TestLargeUploadResumesAfterHTTPServerRebuild(t *testing.T) {
	cfg := testConfig(t)
	sourcePath := filepath.Join(t.TempDir(), "large-upload.bin")
	expectedHash := writeDeterministicFile(t, sourcePath, largeResumeFileSize)
	store, err := NewStore(cfg)
	if err != nil {
		t.Fatal(err)
	}
	receiver, err := store.CreateReceiver(time.Now().UTC())
	if err != nil {
		t.Fatal(err)
	}
	serverOne := newFilesHTTPServer(store)

	const (
		idempotencyKey = "large-upload-resume-key"
		sessionID      = "large-upload-session"
		fileName       = "large-upload.bin"
	)
	upload, status := createUploadOverHTTP(t, serverOne.Client(), serverOne.URL, receiver.Token, fileName, largeResumeFileSize, expectedHash, idempotencyKey, sessionID)
	if status != http.StatusCreated || upload.Status != uploadStatusActive || upload.ReceivedBytes != 0 {
		serverOne.Close()
		t.Fatalf("create upload status=%d upload=%#v", status, upload)
	}
	source, err := os.Open(sourcePath)
	if err != nil {
		serverOne.Close()
		t.Fatal(err)
	}
	firstState, status := uploadChunkOverHTTP(t, serverOne.Client(), serverOne.URL, receiver.Token, upload.ID, source, 0, int64(largeResumeChunkSize), largeResumeFileSize)
	if status != http.StatusOK || firstState.ReceivedBytes != int64(largeResumeChunkSize) || firstState.Status != uploadStatusActive {
		_ = source.Close()
		serverOne.Close()
		t.Fatalf("first upload chunk status=%d received=%d state=%s want status=200 received=%d state=%s", status, firstState.ReceivedBytes, firstState.Status, largeResumeChunkSize, uploadStatusActive)
	}
	serverOne.Close()

	rebuiltStore, err := NewStore(cfg)
	if err != nil {
		_ = source.Close()
		t.Fatal(err)
	}
	serverTwo := newFilesHTTPServer(rebuiltStore)
	defer serverTwo.Close()
	restored := getUploadOverHTTP(t, serverTwo.Client(), serverTwo.URL, receiver.Token, upload.ID)
	if restored.ReceivedBytes != int64(largeResumeChunkSize) || restored.Status != uploadStatusActive || restored.SessionID != sessionID {
		_ = source.Close()
		t.Fatalf("restored upload offset=%d status=%s session=%q want offset=%d status=%s session=%q", restored.ReceivedBytes, restored.Status, restored.SessionID, largeResumeChunkSize, uploadStatusActive, sessionID)
	}
	idempotent, status := createUploadOverHTTP(t, serverTwo.Client(), serverTwo.URL, receiver.Token, fileName, largeResumeFileSize, expectedHash, idempotencyKey, sessionID)
	if status != http.StatusCreated || idempotent.ID != upload.ID || idempotent.ReceivedBytes != int64(largeResumeChunkSize) {
		_ = source.Close()
		t.Fatalf("idempotent create status=%d id=%q offset=%d want status=201 id=%q offset=%d", status, idempotent.ID, idempotent.ReceivedBytes, upload.ID, largeResumeChunkSize)
	}

	state := restored
	for offset := restored.ReceivedBytes; offset < largeResumeFileSize; {
		chunkSize := int64(largeResumeChunkSize)
		if remaining := largeResumeFileSize - offset; remaining < chunkSize {
			chunkSize = remaining
		}
		state, status = uploadChunkOverHTTP(t, serverTwo.Client(), serverTwo.URL, receiver.Token, upload.ID, source, offset, chunkSize, largeResumeFileSize)
		expectedStatus := http.StatusOK
		if offset+chunkSize == largeResumeFileSize {
			expectedStatus = http.StatusCreated
		}
		if status != expectedStatus || state.ReceivedBytes != offset+chunkSize {
			_ = source.Close()
			t.Fatalf("resume chunk offset=%d size=%d status=%d acknowledged=%d want status=%d acknowledged=%d", offset, chunkSize, status, state.ReceivedBytes, expectedStatus, offset+chunkSize)
		}
		offset = state.ReceivedBytes
	}
	if err := source.Close(); err != nil {
		t.Fatal(err)
	}
	if state.Status != uploadStatusDone || state.SessionID != sessionID {
		t.Fatalf("completed upload state=%#v", state)
	}
	receives := rebuiltStore.ListReceives()
	if len(receives) != 1 || receives[0].UploadID != upload.ID || receives[0].SessionID != sessionID || receives[0].Size != largeResumeFileSize || receives[0].SHA256 != expectedHash {
		t.Fatalf("completed receive records=%#v", receives)
	}
	if _, err := os.Stat(rebuiltStore.partPath(upload.ID)); !os.IsNotExist(err) {
		t.Fatalf("upload part file was not finalized: err=%v", err)
	}
	actualHash, actualSize := hashFileStreaming(t, receives[0].Path)
	if actualSize != largeResumeFileSize || actualHash != expectedHash {
		t.Fatalf("received file size=%d sha256=%s want size=%d sha256=%s", actualSize, actualHash, largeResumeFileSize, expectedHash)
	}
}

func newFilesHTTPServer(store *Store) *httptest.Server {
	module := NewWithStore(store, nil)
	mux := http.NewServeMux()
	module.Routes(mux)
	return httptest.NewServer(mux)
}

func createUploadOverHTTP(t *testing.T, client *http.Client, serverURL, token, name string, size int64, expectedHash, idempotencyKey, sessionID string) (Upload, int) {
	t.Helper()
	var body bytes.Buffer
	if err := json.NewEncoder(&body).Encode(map[string]any{"name": name, "size": size, "sha256": expectedHash, "session_id": sessionID}); err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(http.MethodPost, serverURL+"/receive/"+token+"/uploads", &body)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", idempotencyKey)
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var upload Upload
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&upload); err != nil {
		t.Fatalf("decode create upload response status=%d: %v", response.StatusCode, err)
	}
	return upload, response.StatusCode
}

func getUploadOverHTTP(t *testing.T, client *http.Client, serverURL, token, uploadID string) Upload {
	t.Helper()
	response, err := client.Get(serverURL + "/receive/" + token + "/uploads/" + uploadID)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("get upload state status=%d want=%d", response.StatusCode, http.StatusOK)
	}
	var upload Upload
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&upload); err != nil {
		t.Fatal(err)
	}
	return upload
}

func uploadChunkOverHTTP(t *testing.T, client *http.Client, serverURL, token, uploadID string, source *os.File, offset, chunkSize, total int64) (Upload, int) {
	t.Helper()
	request, err := http.NewRequest(http.MethodPut, serverURL+"/receive/"+token+"/uploads/"+uploadID, io.NewSectionReader(source, offset, chunkSize))
	if err != nil {
		t.Fatal(err)
	}
	request.ContentLength = chunkSize
	request.Header.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", offset, offset+chunkSize-1, total))
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var upload Upload
	if err := json.NewDecoder(io.LimitReader(response.Body, 64*1024)).Decode(&upload); err != nil {
		t.Fatalf("decode upload chunk response status=%d offset=%d size=%d: %v", response.StatusCode, offset, chunkSize, err)
	}
	return upload, response.StatusCode
}
