package hub

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/files"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/relay"
	"github.com/toxice/ostio-cli/internal/seal"
)

func TestLocalFileTransferTier1Tier2Tier3(t *testing.T) {
	h := newTestHub(t)
	folder := t.TempDir()

	if e := h.talks.Share(Session{ID: "claude:alice", Agent: "Claude Code", Name: "backend", Folder: folder}); e != nil {
		t.Fatal(e)
	}
	if e := h.talks.Share(Session{ID: "claude:bob", Agent: "Claude Code", Name: "frontend", Folder: folder}); e != nil {
		t.Fatal(e)
	}
	// Approve initial conversation so Tier 1 can flow freely when open.
	r0, e := h.talks.Send("claude:alice", "frontend", "hello")
	if e != nil {
		t.Fatal(e)
	}
	if e := h.talks.Answer(r0.Talk, "allow", []string{r0.Message}); e != nil {
		t.Fatal(e)
	}
	// Mark frontend as not asking so open messages go straight to waiting.
	h.talks.Mark("claude:bob", "idle", false)
	if e := h.talks.Ack("claude:bob", []string{r0.Message}); e != nil {
		t.Fatal(e)
	}

	// 1. Tier 3 (.env) hard-blocked.
	envFile := filepath.Join(folder, ".env")
	if err := os.WriteFile(envFile, []byte("SECRET_TOKEN=supersecret123456\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, e := h.SendWithFiles(context.Background(), "claude:alice", "frontend", "check env", []string{envFile}, ""); e == nil {
		t.Fatalf("expected Tier 3 .env file to be hard-blocked")
	}

	// 2. Tier 1 (code file) stages locally into quarantine and delivers.
	codeFile := filepath.Join(folder, "api.go")
	codeBody := []byte("package api\nfunc Hello() string { return \"hi\" }\n")
	if err := os.WriteFile(codeFile, codeBody, 0o644); err != nil {
		t.Fatal(err)
	}
	rec, e := h.SendWithFiles(context.Background(), "claude:alice", "frontend", "review api.go", []string{codeFile}, "")
	if e != nil {
		t.Fatalf("SendWithFiles Tier 1: %v", e)
	}
	if rec.State != "waiting" {
		t.Fatalf("expected Tier 1 local open talk state=waiting, got %+v", rec)
	}
	msgs := h.talks.Take("claude:bob")
	if len(msgs) != 1 || len(msgs[0].Attachments) != 1 {
		t.Fatalf("expected 1 message with 1 attachment, got %+v", msgs)
	}
	att := msgs[0].Attachments[0]
	if att.Name != "api.go" || att.Transport != "local" || att.LocalPath == "" {
		t.Fatalf("unexpected local attachment: %+v", att)
	}
	gotBytes, err := os.ReadFile(att.LocalPath)
	if err != nil || !bytes.Equal(gotBytes, codeBody) {
		t.Fatalf("quarantined file mismatch: err=%v len=%d", err, len(gotBytes))
	}
	// Frame should mention the attachment and its quarantined path.
	framed := Frame("frontend", msgs, map[string]string{"backend": "Claude Code"}, "")
	if !strings.Contains(framed, "api.go") || !strings.Contains(framed, att.LocalPath) {
		t.Fatalf("Frame missing attachment info:\n%s", framed)
	}

	// 3. A script goes through as well: between their own sessions the user answers for what is sent (ADR 0019).
	scriptFile := filepath.Join(folder, "deploy.sh")
	if err := os.WriteFile(scriptFile, []byte("#!/bin/sh\necho hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	rec2, e := h.SendWithFiles(context.Background(), "claude:alice", "frontend", "run script?", []string{scriptFile}, "")
	if e != nil {
		t.Fatalf("SendWithFiles Tier 2: %v", e)
	}
	if rec2.State != "waiting" {
		t.Fatalf("expected Tier 2 local send to go through, got %+v", rec2)
	}
}

func TestRemoteNativeFileTransferOverBlindRelayAndIsolation(t *testing.T) {
	// Wrap relay server to count /files requests before and after receiver approval.
	var filesCalls atomic.Int32
	var srv *relay.Server
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("route") == "/files" {
			filesCalls.Add(1)
		}
		srv.Handler().ServeHTTP(w, r)
	}))
	var e *errs.Error
	srv, e = relay.NewServer(relay.ServerConfig{
		PublicURL:   ts.URL,
		PollTimeout: time.Second,
		SendTimeout: 5 * time.Second,
		OnlineGrace: time.Second,
		RatePerMin:  2000,
	})
	if e != nil {
		ts.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() {
		srv.Close()
		ts.Close()
	})

	alice := newTestHub(t)
	bob := newTestHub(t)
	eve := newTestHub(t)

	mAlice, rootAlice := writeProjectDir(t, "files-demo", ts.URL)
	mBob, rootBob := writeProjectDir(t, "files-demo", ts.URL)
	mEve, _ := writeProjectDir(t, "files-demo", ts.URL)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if e := alice.MountProject(ctx, mAlice); e != nil {
		t.Fatal(e)
	}
	defer alice.UnmountProject()
	if e := bob.MountProject(ctx, mBob); e != nil {
		t.Fatal(e)
	}
	defer bob.UnmountProject()
	if e := eve.MountProject(ctx, mEve); e != nil {
		t.Fatal(e)
	}
	defer eve.UnmountProject()

	waitRelayConnected(t, alice)
	waitRelayConnected(t, bob)
	waitRelayConnected(t, eve)

	// Pair Alice <-> Bob and Alice <-> Eve (Eve must NOT be able to pull Bob's transfer!).
	pairHubsForProject(t, alice, "bob", mAlice.ID, bob, "alice", mBob.ID, ts.URL)
	pairHubsForProject(t, alice, "eve", mAlice.ID, eve, "alice", mEve.ID, ts.URL)

	if e := alice.talks.Share(Session{ID: "claude:a1", Agent: "Claude Code", Name: "backend", Folder: rootAlice}); e != nil {
		t.Fatal(e)
	}
	if e := bob.talks.Share(Session{ID: "claude:b1", Agent: "Claude Code", Name: "reviewer", Folder: rootBob}); e != nil {
		t.Fatal(e)
	}
	bob.talks.Mark("claude:b1", "idle", false)

	// Let Bob announce his offered sessions to Alice (as meet loop does).
	alice.talks.SetRemote("bob", bob.talks.Offered("alice"))
	bob.talks.SetRemote("alice", alice.talks.Offered("bob"))

	// Create a 2.3 MiB multi-chunk PDF-like file (valid PDF header -> Tier 1 standard).
	srcPath := filepath.Join(rootAlice, "design.pdf")
	payload := make([]byte, 2*files.RelayChunkSize+300*1024)
	copy(payload, []byte("%PDF-1.7\n%"))
	if _, err := rand.Read(payload[10:]); err != nil {
		t.Fatal(err)
	}
	wantSum := sha256.Sum256(payload)
	wantHex := hex.EncodeToString(wantSum[:])
	if err := os.WriteFile(srcPath, payload, 0o644); err != nil {
		t.Fatal(err)
	}

	// Step 1: Alice's agent sends file -> MUST pause for sender human transport choice.
	rec, e := alice.SendWithFiles(ctx, "claude:a1", "bob/reviewer", "please review design.pdf", []string{srcPath}, "")
	if e != nil {
		t.Fatalf("SendWithFiles remote: %v", e)
	}
	if rec.State != "choose_transport" || rec.PendingSend == "" {
		t.Fatalf("expected choose_transport receipt, got %+v", rec)
	}
	st := alice.state()
	if len(st.PendingSends) != 1 || !st.PendingSends[0].CanNative || st.PendingSends[0].ID != rec.PendingSend {
		t.Fatalf("expected 1 PendingSend in State, got %+v", st.PendingSends)
	}

	// Step 2: Alice's human chooses native Ostio transfer with Remember=true.
	rec2, e := alice.ChoosePendingSend(ctx, rec.PendingSend, SendChoice{Mode: "native", Remember: true})
	if e != nil {
		t.Fatalf("ChoosePendingSend native: %v", e)
	}
	if rec2.State != "waiting" && rec2.State != "held" {
		t.Fatalf("unexpected state after choose: %+v", rec2)
	}

	// Deliver Alice's outgoing parcel to Bob over the real A2A wire (just like meet.go does).
	out := alice.talks.Outgoing("bob")
	if len(out) != 1 || len(out[0].Attachments) != 1 {
		t.Fatalf("expected 1 outgoing parcel with 1 attachment, got %+v", out)
	}
	transferID := out[0].Attachments[0].ID
	rBob, e := peers.FindProject(alice.dir, mAlice.ID, "bob")
	if e != nil {
		t.Fatal(e)
	}
	var res json.RawMessage
	hb := alice.ask(ctx, rBob, "SendMessage", messageForm{messageOf(out[0], "ROLE_USER", contextID(alice.seal.Public(), out[0].From, rBob.HubKey, out[0].To))}, 5*time.Second, &res)
	if !hb.ok {
		t.Fatalf("SendMessage with FileRef over blind relay failed: %+v", hb)
	}

	// Step 3: Verify ZERO /files calls happened before Bob presses y!
	if got := filesCalls.Load(); got != 0 {
		t.Fatalf("expected 0 /files calls before receiver approval, got %d", got)
	}
	_, bobTalks := bob.talks.Snapshot()
	if len(bobTalks) != 1 || len(bobTalks[0].Messages) != 1 {
		t.Fatalf("expected 1 held message on Bob, got %+v", bobTalks)
	}
	heldMsg := bobTalks[0].Messages[0]
	if heldMsg.State != "held" || len(heldMsg.Attachments) != 1 || heldMsg.Attachments[0].LocalPath != "" {
		t.Fatalf("expected held message with empty LocalPath before approval, got %+v", heldMsg)
	}

	// Step 4: Recipient isolation — Eve tries to pull Bob's transferID from Alice's /files -> MUST be refused (404)!
	rAliceFromEve, e := peers.FindProject(eve.dir, mEve.ID, "alice")
	if e != nil {
		t.Fatal(e)
	}
	badBody, _ := json.Marshal(map[string]any{"op": "get_chunk", "transfer_id": transferID, "index": 0})
	eveReply, sealed, err := eve.toSealedPeer(ctx, http.DefaultClient, rAliceFromEve, "/files", seal.Head{Key: rAliceFromEve.SessionKey}, badBody, 4<<20)
	if err != nil || !sealed || eveReply.Status != http.StatusNotFound {
		t.Fatalf("expected Eve to receive sealed 404 on Bob's transfer, got status=%d sealed=%v err=%v body=%s", eveReply.Status, sealed, err, string(eveReply.Body))
	}

	// Step 5: Bob's human approves (allow) -> downloads 3 chunks over sealed /files, verifies SHA-256, populates LocalPath!
	if e := bob.AnswerTalk(ctx, bobTalks[0].ID, "allow", []string{heldMsg.ID}); e != nil {
		t.Fatalf("Bob AnswerTalk allow: %v", e)
	}
	if got := filesCalls.Load(); got < 3 {
		t.Fatalf("expected >=3 sealed /files chunk calls after approval, got %d", got)
	}
	bobMsgs := bob.talks.Take("claude:b1")
	if len(bobMsgs) != 1 || len(bobMsgs[0].Attachments) != 1 {
		t.Fatalf("expected 1 waiting message for Bob's agent, got %+v", bobMsgs)
	}
	gotPath := bobMsgs[0].Attachments[0].LocalPath
	if gotPath == "" {
		t.Fatalf("expected populated LocalPath after Bob approval")
	}
	gotData, err := os.ReadFile(gotPath)
	if err != nil {
		t.Fatal(err)
	}
	gotSum := sha256.Sum256(gotData)
	if hex.EncodeToString(gotSum[:]) != wantHex {
		t.Fatalf("downloaded file SHA-256 mismatch: got %x want %s", gotSum, wantHex)
	}

	// Step 6: Remembered Tier 1 auto-sends without prompting, while Tier 2 STILL prompts!
	smallTxt := filepath.Join(rootAlice, "notes.txt")
	_ = os.WriteFile(smallTxt, []byte("second tier 1 file\n"), 0o644)
	rec3, e := alice.SendWithFiles(ctx, "claude:a1", "bob/reviewer", "notes", []string{smallTxt}, "")
	if e != nil {
		t.Fatalf("second Tier 1 send with Remember=true: %v", e)
	}
	if rec3.State == "choose_transport" || rec3.PendingSend != "" {
		t.Fatalf("expected remembered Tier 1 send to auto-stage without prompting, got %+v", rec3)
	}

	// Now send a Tier 2 binary (.zip) — MUST prompt choose_transport despite Remember=true!
	zipPath := filepath.Join(rootAlice, "bundle.zip")
	_ = os.WriteFile(zipPath, []byte("PK\x03\x04dummy zip bytes"), 0o644)
	rec4, e := alice.SendWithFiles(ctx, "claude:a1", "bob/reviewer", "archive", []string{zipPath}, "")
	if e != nil {
		t.Fatalf("Tier 2 send: %v", e)
	}
	if rec4.State != "choose_transport" || rec4.PendingSend == "" {
		t.Fatalf("expected Tier 2 send to ALWAYS prompt choose_transport even when Remember=true, got %+v", rec4)
	}
}

func TestRemoteGitHubCreateRepoAndZeroTokenReceiver(t *testing.T) {
	// Mock GitHub API supporting repo creation, release creation, chunk upload, and public zero-token download.
	var mu sync.Mutex
	createdRepos := map[string]bool{}
	assets := map[string][]byte{}
	var ghSrv *httptest.Server
	ghSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/user/repos":
			if r.Header.Get("Authorization") != "Bearer ghp_sender_secret" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			var body struct {
				Name    string `json:"name"`
				Private bool   `json:"private"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			full := "alice/" + body.Name
			createdRepos[full] = body.Private
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"full_name": full, "private": body.Private})

		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/releases/tags/ostio-drops"):
			http.Error(w, "not found", http.StatusNotFound)

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/releases"):
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":         101,
				"upload_url": ghSrv.URL + "/upload/101{?name,label}",
			})

		case r.Method == http.MethodPost && strings.Contains(r.URL.Path, "/releases/101/assets"):
			name := r.URL.Query().Get("name")
			data, _ := io.ReadAll(r.Body)
			assets[name] = data
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":                   len(assets),
				"name":                 name,
				"url":                  ghSrv.URL + "/api/assets/" + name,
				"browser_download_url": ghSrv.URL + "/raw/" + name,
			})

		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/raw/"):
			// Public encrypted-only download MUST work with ZERO Authorization header!
			if r.Header.Get("Authorization") != "" {
				http.Error(w, "expected zero-token public download", http.StatusBadRequest)
				return
			}
			name := strings.TrimPrefix(r.URL.Path, "/raw/")
			data, ok := assets[name]
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(data)

		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	alice := newTestHub(t)
	bob := newTestHub(t)

	// Point both hubs' GitHubStore factory to mock ghSrv.
	ghFactory := func(p files.StorageProfile) (files.BlobStore, *errs.Error) {
		return files.NewGitHubStore(files.GitHubConfig{
			Name:       p.Name,
			Repo:       p.Repo,
			Tag:        p.Tag,
			Private:    p.Private,
			Token:      p.Token,
			APIBase:    ghSrv.URL,
			UploadBase: ghSrv.URL,
		})
	}
	alice.SetBlobStoreFactory(ghFactory)
	bob.SetBlobStoreFactory(ghFactory)

	folderA := t.TempDir()
	folderB := t.TempDir()
	if e := alice.talks.Share(Session{ID: "claude:a1", Agent: "Claude Code", Name: "backend", Folder: folderA}); e != nil {
		t.Fatal(e)
	}
	if e := bob.talks.Share(Session{ID: "claude:b1", Agent: "Claude Code", Name: "reviewer", Folder: folderB}); e != nil {
		t.Fatal(e)
	}
	bob.talks.Mark("claude:b1", "idle", false)
	if e := alice.talks.Tick("bob", []string{"claude:a1"}); e != nil {
		t.Fatal(e)
	}
	if e := bob.talks.Tick("alice", []string{"claude:b1"}); e != nil {
		t.Fatal(e)
	}
	alice.talks.SetRemote("bob", bob.talks.Offered("alice"))
	bob.talks.SetRemote("alice", alice.talks.Offered("bob"))

	// Write test PNG file (magic-verified Tier 1).
	pngPath := filepath.Join(folderA, "diagram.png")
	pngData := append([]byte{0x89, 0x50, 0x4E, 0x47, 0x0D, 0x0A, 0x1A, 0x0A}, bytes.Repeat([]byte("img"), 5000)...)
	if err := os.WriteFile(pngPath, pngData, 0o644); err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	rec, e := alice.SendWithFiles(ctx, "claude:a1", "bob/reviewer", "new architecture diagram", []string{pngPath}, "")
	if e != nil || rec.State != "choose_transport" {
		t.Fatalf("SendWithFiles: rec=%+v err=%v", rec, e)
	}

	// Alice chooses: Create a new public encrypted-only GitHub drop repo!
	_, e = alice.ChoosePendingSend(ctx, rec.PendingSend, SendChoice{
		Mode:       "github",
		Repo:       "ostio-drops-encrypted",
		CreateRepo: true,
		Private:    false,
		Token:      "ghp_sender_secret",
	})
	if e != nil {
		t.Fatalf("ChoosePendingSend github create_repo: %v", e)
	}

	// Verify repo was created and uploaded asset bytes are encrypted (NOT plaintext PNG!).
	mu.Lock()
	if _, ok := createdRepos["alice/ostio-drops-encrypted"]; !ok {
		mu.Unlock()
		t.Fatalf("expected repo alice/ostio-drops-encrypted to be created, got %v", createdRepos)
	}
	if len(assets) == 0 {
		mu.Unlock()
		t.Fatalf("expected encrypted chunk asset uploaded to GitHub release")
	}
	for name, blob := range assets {
		if bytes.Contains(blob, []byte("imgimgimg")) {
			mu.Unlock()
			t.Fatalf("asset %s contains unencrypted plaintext!", name)
		}
	}
	mu.Unlock()

	// Verify storage profile was saved and is redacted in StorageOverview!
	ov, e := alice.StorageOverview("")
	if e != nil || len(ov.Profiles) != 1 || ov.Profiles[0].Repo != "alice/ostio-drops-encrypted" || ov.Profiles[0].Token != "" {
		t.Fatalf("unexpected StorageOverview: %+v err=%v", ov, e)
	}

	// Deliver Alice's parcel to Bob. Bob has ZERO GitHub credentials configured!
	out := alice.talks.Outgoing("bob")
	if len(out) != 1 || len(out[0].Attachments) != 1 {
		t.Fatalf("expected 1 outgoing blob parcel, got %+v", out)
	}
	if e := bob.talks.Receive("alice", out[0]); e != nil {
		t.Fatalf("bob Receive: %v", e)
	}
	_, bobTalks := bob.talks.Snapshot()
	if len(bobTalks) != 1 || len(bobTalks[0].Messages) != 1 || bobTalks[0].Messages[0].State != "held" {
		t.Fatalf("expected 1 held message on Bob, got %+v", bobTalks)
	}

	// Bob presses y -> downloads ciphertext from public GitHub release with zero token, decrypts, verifies SHA-256!
	if e := bob.AnswerTalk(ctx, bobTalks[0].ID, "allow", []string{bobTalks[0].Messages[0].ID}); e != nil {
		t.Fatalf("bob AnswerTalk allow blob: %v", e)
	}
	msgs := bob.talks.Take("claude:b1")
	if len(msgs) != 1 || len(msgs[0].Attachments) != 1 || msgs[0].Attachments[0].LocalPath == "" {
		t.Fatalf("expected delivered attachment on Bob, got %+v", msgs)
	}
	gotBytes, err := os.ReadFile(msgs[0].Attachments[0].LocalPath)
	if err != nil || !bytes.Equal(gotBytes, pngData) {
		t.Fatalf("decrypted blob mismatch: err=%v len=%d want=%d", err, len(gotBytes), len(pngData))
	}
}

// pairHubsForProject wires two test hubs as mutually paired project peers over relayURL.
func pairHubsForProject(t *testing.T, a *Hub, nameOfB, projA string, b *Hub, nameOfA, projB, relayURL string) {
	t.Helper()
	keyAB, sessAB := token(), token()
	keyBA, sessBA := token(), token()

	if e := a.book.AddProjectConnection(Connection{
		Project:     projA,
		Name:        nameOfB,
		Role:        "teammate",
		Address:     relayURL,
		HubKey:      b.seal.Public(),
		KeyHash:     hash(keyBA),
		SessionHash: hash(sessBA),
		Allowed:     []string{"repo/search", "repo/diff"},
		PerHour:     120,
		Since:       time.Now(),
	}); e != nil {
		t.Fatal(e)
	}
	if e := b.book.AddProjectConnection(Connection{
		Project:     projB,
		Name:        nameOfA,
		Role:        "teammate",
		Address:     relayURL,
		HubKey:      a.seal.Public(),
		KeyHash:     hash(keyAB),
		SessionHash: hash(sessAB),
		Allowed:     []string{"repo/search", "repo/diff"},
		PerHour:     120,
		Since:       time.Now(),
	}); e != nil {
		t.Fatal(e)
	}
	if err := peers.Put(a.dir, peers.Reach{
		Project:    projA,
		Name:       nameOfB,
		Relay:      relayURL,
		HubKey:     b.seal.Public(),
		Key:        keyAB,
		SessionKey: sessAB,
	}); err != nil {
		t.Fatal(err)
	}
	if err := peers.Put(b.dir, peers.Reach{
		Project:    projB,
		Name:       nameOfA,
		Relay:      relayURL,
		HubKey:     a.seal.Public(),
		Key:        keyBA,
		SessionKey: sessBA,
	}); err != nil {
		t.Fatal(err)
	}
	a.refreshAutoExpose()
	b.refreshAutoExpose()
}
