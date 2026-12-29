package files_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/files"
)

// Minimal valid 1x1 PNG header + body bytes for magic-byte testing.
var validPNG = []byte{
	0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A,
	0x00, 0x00, 0x00, 0x0D, 0x49, 0x48, 0x44, 0x52,
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1F, 0x15, 0xC4, 0x89,
}

var validPDF = []byte("%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")
var validZIP = []byte{'P', 'K', 0x03, 0x04, 0x14, 0x00, 0x00, 0x00, 0x00, 0x00}
var validPE = []byte{'M', 'Z', 0x90, 0x00, 0x03, 0x00, 0x00, 0x00}

func writeFile(t *testing.T, dir, rel string, data []byte) string {
	t.Helper()
	p := filepath.Join(dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPolicyInspectorTier1Standard(t *testing.T) {
	work := t.TempDir()
	hubDir := filepath.Join(t.TempDir(), "hub")
	ins := files.NewPolicyInspector(hubDir)

	// UTF-8 code/text files pass as TierStandard.
	goFile := writeFile(t, work, "main.go", []byte("package main\nfunc main() {}\n"))
	got, e := ins.Inspect(goFile, work)
	if e != nil || got.Tier != files.TierStandard || !got.IsUTF8Text || got.Name != "main.go" || len(got.SHA256) != 64 {
		t.Fatalf("main.go = %+v, %v", got, e)
	}

	// SVG must be treated as plain text (never inline image/svg+xml).
	svgFile := writeFile(t, work, "icon.svg", []byte(`<svg xmlns="http://www.w3.org/2000/svg"><circle r="5"/></svg>`))
	got, e = ins.Inspect(svgFile, work)
	if e != nil || got.Tier != files.TierStandard || !strings.HasPrefix(got.MediaType, "text/plain") {
		t.Fatalf("icon.svg = %+v, %v", got, e)
	}

	// Magic-verified PNG and PDF pass as TierStandard.
	pngFile := writeFile(t, work, "shot.png", validPNG)
	got, e = ins.Inspect(pngFile, work)
	if e != nil || got.Tier != files.TierStandard || got.MediaType != "image/png" {
		t.Fatalf("shot.png = %+v, %v", got, e)
	}

	pdfFile := writeFile(t, work, "spec.pdf", validPDF)
	got, e = ins.Inspect(pdfFile, work)
	if e != nil || got.Tier != files.TierStandard || got.MediaType != "application/pdf" {
		t.Fatalf("spec.pdf = %+v, %v", got, e)
	}

	// .env.example without real secrets is allowed.
	exFile := writeFile(t, work, ".env.example", []byte("API_KEY=replace_me\n"))
	got, e = ins.Inspect(exFile, work)
	if e != nil || got.Tier != files.TierStandard {
		t.Fatalf(".env.example = %+v, %v", got, e)
	}
}

func TestPolicyInspectorTier2WarningsAndSpoofing(t *testing.T) {
	work := t.TempDir()
	ins := files.NewPolicyInspector(filepath.Join(t.TempDir(), "hub"))

	cases := []struct {
		name string
		rel  string
		data []byte
	}{
		{"zip archive", "bundle.zip", validZIP},
		{"windows exe", "tool.exe", validPE},
		{"shell script", "deploy.sh", []byte("#!/bin/sh\necho hi\n")},
		{"powershell script", "run.ps1", []byte("Write-Host hi\n")},
		{"spoofed exe as png", "screenshot.png", validPE},
		{"spoofed zip as pdf", "report.pdf", validZIP},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writeFile(t, work, tc.rel, tc.data)
			got, e := ins.Inspect(p, work)
			if e != nil {
				t.Fatalf("unexpected hard block: %v", e)
			}
			if got.Tier != files.TierWarning || got.Warning == "" {
				t.Errorf("got Tier=%q Warning=%q, want TierWarning with reason", got.Tier, got.Warning)
			}
		})
	}
}

func TestPolicyInspectorTier3HardBlocks(t *testing.T) {
	home := t.TempDir()
	hubDir := filepath.Join(home, ".ostio", "hub")
	work := t.TempDir()

	ins := &files.PolicyInspector{HubDir: hubDir, HomeDir: home}

	// Put a real .env with an >=8-char secret in sessionFolder.
	secretVal := "sk_live_supersecret_987654321"
	writeFile(t, work, ".env", []byte("STRIPE_KEY="+secretVal+"\nSHORT=abc\n"))

	blocked := []struct {
		name string
		path string
		code string
	}{
		{"dotenv", filepath.Join(work, ".env"), "blocked_file"},
		{"dotenv local", writeFile(t, work, ".env.local", []byte("X=1\n")), "blocked_file"},
		{"pem key", writeFile(t, work, "tls.pem", []byte("abc")), "blocked_file"},
		{"dot key", writeFile(t, work, "server.key", []byte("abc")), "blocked_file"},
		{"ssh id_ed25519", writeFile(t, work, "id_ed25519", []byte("abc")), "blocked_file"},
		{"hub_key.json", writeFile(t, hubDir, "hub_key.json", []byte(`{"private":"x"}`)), "blocked_file"},
		{"file inside ~/.ssh", writeFile(t, home, ".ssh/config", []byte("Host *")), "blocked_file"},
		{"file inside ~/.ostio/hub", writeFile(t, hubDir, "notes.txt", []byte("hi")), "blocked_file"},
		{"PEM private key in notes.txt", writeFile(t, work, "notes.txt", []byte("hello\n-----BEGIN PRIVATE KEY-----\nMIIE...\n")), "secret_leak"},
		{"dotenv secret leaked in log.txt", writeFile(t, work, "log.txt", []byte("token="+secretVal+"\n")), "secret_leak"},
	}

	for _, tc := range blocked {
		t.Run(tc.name, func(t *testing.T) {
			if _, e := ins.Inspect(tc.path, work); e == nil || e.Code != tc.code || e.Fix == "" {
				t.Errorf("Inspect(%s) = %+v, want code %s with Fix", tc.name, e, tc.code)
			}
		})
	}

	// Symlink to blocked file must also be blocked (skip if Windows lacks symlink privilege).
	linkPath := filepath.Join(work, "innocent.txt")
	if err := os.Symlink(filepath.Join(work, ".env"), linkPath); err == nil {
		if _, e := ins.Inspect(linkPath, work); e == nil || e.Code != "blocked_file" {
			t.Errorf("symlink to .env = %+v, want blocked_file", e)
		}
	} else if runtime.GOOS != "windows" {
		t.Fatal(err)
	}
}

func TestSanitizeFilename(t *testing.T) {
	cases := map[string]string{
		"../../.bashrc":            "bashrc",
		`C:\Windows\System32\a.go`: "a.go",
		"hello\x00world\u202e.txt": "helloworld.txt",
		"   ":                      "file",
		"..":                       "file",
		"report (final).pdf":       "report (final).pdf",
	}
	for in, want := range cases {
		got := files.SanitizeFilename(in)
		if got != want {
			t.Errorf("SanitizeFilename(%q) = %q, want %q", in, got, want)
		}
		if strings.ContainsAny(got, `/\`) || strings.Contains(got, "..") {
			t.Errorf("unsafe filename %q", got)
		}
	}
	longName := strings.Repeat("a", 200) + ".txt"
	if got := files.SanitizeFilename(longName); len([]rune(got)) > 120 || !strings.HasSuffix(got, ".txt") {
		t.Errorf("long filename = %q (len %d)", got, len([]rune(got)))
	}
}

func TestChunkCryptoRoundTripAndAADBinding(t *testing.T) {
	key, e := files.GenerateCipherKey()
	if e != nil {
		t.Fatal(e)
	}
	parsed, e := files.ParseCipherKey(key.KeyB64(), key.SaltB64())
	if e != nil || !bytes.Equal(parsed.Key, key.Key) || !bytes.Equal(parsed.Salt, key.Salt) {
		t.Fatalf("ParseCipherKey mismatch: %+v, %v", parsed, e)
	}

	plain := []byte("sensitive architecture diagram payload")
	ct, e := files.EncryptChunk(key, "tr_1", 0, plain)
	if e != nil {
		t.Fatal(e)
	}
	if bytes.Contains(ct, plain) {
		t.Fatal("ciphertext contains plaintext")
	}
	dec, e := files.DecryptChunk(key, "tr_1", 0, ct)
	if e != nil || !bytes.Equal(dec, plain) {
		t.Fatalf("DecryptChunk = %q, %v", dec, e)
	}

	// Tampered ciphertext fails.
	tampered := bytes.Clone(ct)
	tampered[len(tampered)-1] ^= 0xff
	if _, e := files.DecryptChunk(key, "tr_1", 0, tampered); e == nil {
		t.Error("tampered ciphertext decrypted")
	}
	// Swapped chunk index fails (bound AAD).
	if _, e := files.DecryptChunk(key, "tr_1", 1, ct); e == nil {
		t.Error("chunk reordered across index decrypted")
	}
	// Replayed across different transferID fails (bound AAD).
	if _, e := files.DecryptChunk(key, "tr_2", 0, ct); e == nil {
		t.Error("chunk replayed across transferID decrypted")
	}
}

type fakeFetcher func(ctx context.Context, transferID string, index int) ([]byte, *errs.Error)

func (f fakeFetcher) FetchChunk(ctx context.Context, transferID string, index int) ([]byte, *errs.Error) {
	return f(ctx, transferID, index)
}

type memBlobStore struct {
	mu    sync.Mutex
	blobs map[string][]byte
}

func (m *memBlobStore) Name() string { return "mem" }
func (m *memBlobStore) Kind() string { return "github" }
func (m *memBlobStore) PutChunk(_ context.Context, transferID string, index int, ciphertext []byte) (string, *errs.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.blobs == nil {
		m.blobs = map[string][]byte{}
	}
	ref := fmt.Sprintf("mem://%s/%d", transferID, index)
	m.blobs[ref] = bytes.Clone(ciphertext)
	return ref, nil
}
func (m *memBlobStore) GetChunk(_ context.Context, refURL string) ([]byte, *errs.Error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	b, ok := m.blobs[refURL]
	if !ok {
		return nil, errs.New("not_found", "missing blob "+refURL, "")
	}
	return bytes.Clone(b), nil
}
func (m *memBlobStore) DeleteTransfer(_ context.Context, transferID string) *errs.Error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for k := range m.blobs {
		if strings.HasPrefix(k, "mem://"+transferID+"/") {
			delete(m.blobs, k)
		}
	}
	return nil
}

func TestQuarantineLocalRelayAndBlobRoundTrip(t *testing.T) {
	work := t.TempDir()
	ins := files.NewPolicyInspector(filepath.Join(t.TempDir(), "hub"))

	// Create a ~3.5 chunk payload (chunkSize = 1024 for fast tests).
	payload := bytes.Repeat([]byte("hello-ostio-chunk-data-0123456789\n"), 110) // ~3740 bytes
	src := writeFile(t, work, "report.log", payload)
	info, e := ins.Inspect(src, work)
	if e != nil {
		t.Fatal(e)
	}

	now := time.Date(2026, 12, 27, 21, 0, 0, 0, time.UTC)
	senderQ, e := files.NewQuarantine(files.QuarantineConfig{Dir: filepath.Join(t.TempDir(), "sender"), Now: func() time.Time { return now }})
	if e != nil {
		t.Fatal(e)
	}
	recvQ, e := files.NewQuarantine(files.QuarantineConfig{Dir: filepath.Join(t.TempDir(), "recv"), Now: func() time.Time { return now }})
	if e != nil {
		t.Fatal(e)
	}

	// 1. StageLocal
	localRef, e := senderQ.StageLocal(info)
	if e != nil || localRef.LocalPath == "" || localRef.Transport != "local" {
		t.Fatalf("StageLocal = %+v, %v", localRef, e)
	}
	gotLocal, err := os.ReadFile(localRef.LocalPath)
	if err != nil || !bytes.Equal(gotLocal, payload) {
		t.Fatalf("local copy mismatch: err=%v len=%d", err, len(gotLocal))
	}

	// 2. StageRelay + ReceiveRelay (multi-chunk)
	relayRef, e := senderQ.StageRelay(info, 1024)
	if e != nil || len(relayRef.ChunkHashes) != 4 || relayRef.Transport != "relay" {
		t.Fatalf("StageRelay = %+v, %v", relayRef, e)
	}
	recvPath, e := recvQ.ReceiveRelay(context.Background(), relayRef, fakeFetcher(func(_ context.Context, id string, idx int) ([]byte, *errs.Error) {
		return senderQ.ReadStagedChunk(id, idx)
	}))
	if e != nil {
		t.Fatalf("ReceiveRelay: %v", e)
	}
	gotRelay, err := os.ReadFile(recvPath)
	if err != nil || !bytes.Equal(gotRelay, payload) {
		t.Fatalf("ReceiveRelay content mismatch")
	}

	// Tampered chunk during ReceiveRelay MUST fail and leave no file.
	badPath, e := recvQ.ReceiveRelay(context.Background(), relayRef, fakeFetcher(func(_ context.Context, id string, idx int) ([]byte, *errs.Error) {
		b, err := senderQ.ReadStagedChunk(id, idx)
		if idx == 1 && err == nil {
			b[0] ^= 0xff
		}
		return b, err
	}))
	if e == nil || badPath != "" {
		t.Fatalf("tampered ReceiveRelay succeeded: %q %v", badPath, e)
	}

	// 3. StageAndUploadBlob + ReceiveBlob (zero plaintext on BlobStore!)
	store := &memBlobStore{}
	blobRef, e := senderQ.StageAndUploadBlob(context.Background(), info, store, 1024)
	if e != nil || blobRef.Transport != "blob" || len(blobRef.BlobURLs) != 4 || blobRef.EncKeyB64 == "" {
		t.Fatalf("StageAndUploadBlob = %+v, %v", blobRef, e)
	}
	for url, raw := range store.blobs {
		if bytes.Contains(raw, []byte("hello-ostio-chunk-data")) {
			t.Fatalf("BlobStore %s contains plaintext!", url)
		}
	}
	blobRecvPath, e := recvQ.ReceiveBlob(context.Background(), blobRef, store)
	if e != nil {
		t.Fatalf("ReceiveBlob: %v", e)
	}
	gotBlob, err := os.ReadFile(blobRecvPath)
	if err != nil || !bytes.Equal(gotBlob, payload) {
		t.Fatalf("ReceiveBlob content mismatch")
	}
}

func TestQuarantineSweepTTLAndQuota(t *testing.T) {
	now := time.Date(2026, 12, 27, 21, 0, 0, 0, time.UTC)
	dir := filepath.Join(t.TempDir(), "q")
	q, e := files.NewQuarantine(files.QuarantineConfig{
		Dir:      dir,
		MaxBytes: 5000,
		TTL:      24 * time.Hour,
		Now:      func() time.Time { return now },
	})
	if e != nil {
		t.Fatal(e)
	}
	work := t.TempDir()
	ins := files.NewPolicyInspector(filepath.Join(t.TempDir(), "hub"))

	f1, _ := ins.Inspect(writeFile(t, work, "a.txt", bytes.Repeat([]byte("a"), 3000)), work)
	r1, e := q.StageLocal(f1)
	if e != nil {
		t.Fatal(e)
	}

	// Advance 1 hour and stage a second 3000-byte file -> total 6000 > MaxBytes 5000 -> Sweep evicts older r1.
	now = now.Add(time.Hour)
	f2, _ := ins.Inspect(writeFile(t, work, "b.txt", bytes.Repeat([]byte("b"), 3000)), work)
	r2, e := q.StageLocal(f2)
	if e != nil {
		t.Fatal(e)
	}
	if err := q.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r1.LocalPath); !os.IsNotExist(err) {
		t.Errorf("older r1 was not evicted by quota Sweep")
	}
	if _, err := os.Stat(r2.LocalPath); err != nil {
		t.Errorf("newer r2 was wrongly evicted: %v", err)
	}

	// Advance past TTL -> Sweep removes r2 too.
	now = now.Add(25 * time.Hour)
	if err := q.Sweep(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(r2.LocalPath); !os.IsNotExist(err) {
		t.Errorf("expired r2 was not removed by TTL Sweep")
	}
}
