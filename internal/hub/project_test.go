package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/ostiofile"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/relay"
	"github.com/toxice/ostio-cli/internal/seal"
)

func writeProjectDir(t *testing.T, name, relayURL string) (*ostiofile.Manifest, string) {
	t.Helper()
	root := t.TempDir()
	af := "ostiofile 1\n" +
		`project "` + name + `" { description = "Test project" }` + "\n" +
		`transport { relay = "` + relayURL + `" }` + "\n" +
		`slot "backend" { description = "Backend work" }` + "\n" +
		`slot "reviewer" { description = "Review work" }` + "\n" +
		`role "teammate" {` + "\n" +
		`  sessions = ["backend", "reviewer"]` + "\n" +
		`  per_hour = 120` + "\n" +
		"}\n"
	if err := os.WriteFile(filepath.Join(root, "Ostiofile"), []byte(af), 0o644); err != nil {
		t.Fatal(err)
	}
	m, es := ostiofile.Load(filepath.Join(root, "Ostiofile"), ostiofile.Options{AllowInsecureLocalRelay: true})
	if len(es) > 0 || m == nil {
		t.Fatalf("ostiofile.Load: %v", es)
	}
	return m, root
}

func startTestRelay(t *testing.T) (*relay.Server, *httptest.Server) {
	t.Helper()
	var srv *relay.Server
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv.Handler().ServeHTTP(w, r)
	}))
	var e *errs.Error
	srv, e = relay.NewServer(relay.ServerConfig{
		PublicURL:   ts.URL,
		PollTimeout: time.Second,
		SendTimeout: 3 * time.Second,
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
	return srv, ts
}

func newTestHub(t *testing.T) *Hub {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "hub")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	key, err := seal.LoadKey(filepath.Join(dir, "hub_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	h := &Hub{
		dir:  dir,
		seal: key,
		now:  time.Now,
	}
	h.book, err = OpenBook(dir, h.now)
	if err != nil {
		t.Fatal(err)
	}
	h.activity, err = OpenActivity(dir)
	if err != nil {
		t.Fatal(err)
	}
	h.talks, err = OpenTalks(dir, h.now, func(context.Context, Push, string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = h.UnmountProject()
		h.talks.Close()
	})
	return h
}

func TestBookProjectScopingAndSyncRole(t *testing.T) {
	dir := t.TempDir()
	b, err := OpenBook(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}

	// Same peer name "bob" in two different projects must not collide.
	if e := b.AddProjectConnection(Connection{
		Name: "bob", Project: "proj_a", Role: "teammate",
		KeyHash: hash("key_a"), SessionHash: hash("sess_a"),
		PerHour: 120,
	}); e != nil {
		t.Fatalf("add proj_a bob: %v", e)
	}
	if e := b.AddProjectConnection(Connection{
		Name: "bob", Project: "proj_b", Role: "reviewer",
		KeyHash: hash("key_b"), SessionHash: hash("sess_b"),
		PerHour: 60,
	}); e != nil {
		t.Fatalf("add proj_b bob: %v", e)
	}

	// A lower limit that the user set for proj_a bob stays when the role gets a higher one, and proj_b is left alone.
	lower := 40
	if e := b.UpdateProject("proj_a", "bob", &lower, nil); e != nil {
		t.Fatal(e)
	}
	if e := b.SyncRole("proj_a", "teammate", 200); e != nil {
		t.Fatal(e)
	}
	if got := b.ConnectionsFor("proj_a"); len(got) != 1 || got[0].PerHour != 40 || got[0].MaxPerHour != 40 {
		t.Errorf("proj_a = %+v, want the limit 40", got)
	}
	if e := b.SyncRole("proj_a", "teammate", 30); e != nil {
		t.Fatal(e)
	}
	if got := b.ConnectionsFor("proj_a")[0].PerHour; got != 30 {
		t.Errorf("a role lower than the user's limit gives %d, want 30", got)
	}
	if got := b.ConnectionsFor("proj_b")[0].PerHour; got != 60 {
		t.Errorf("proj_b = %d, want 60", got)
	}
}

func TestMountProjectRelayAndCrossProjectIsolation(t *testing.T) {
	_, relayTS := startTestRelay(t)
	h := newTestHub(t)

	mA, _ := writeProjectDir(t, "proj-a", relayTS.URL)
	mB, _ := writeProjectDir(t, "proj-b", relayTS.URL)

	keyA, sessA := token(), token()
	keyB, sessB := token(), token()

	if e := h.book.AddProjectConnection(Connection{
		Name: "bob", Project: mA.ID, Role: "teammate",
		KeyHash: hash(keyA), SessionHash: hash(sessA),
		PerHour: 120,
	}); e != nil {
		t.Fatal(e)
	}
	if e := h.book.AddProjectConnection(Connection{
		Name: "bob", Project: mB.ID, Role: "teammate",
		KeyHash: hash(keyB), SessionHash: hash(sessB),
		PerHour: 120,
	}); e != nil {
		t.Fatal(e)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Mount Project A.
	if e := h.MountProject(ctx, mA); e != nil {
		t.Fatalf("MountProject A: %v", e)
	}
	// Mounting Project B while A is active must fail with project_already_active.
	if e := h.MountProject(ctx, mB); e == nil || e.Code != "project_already_active" {
		t.Fatalf("second MountProject = %v, want project_already_active", e)
	}

	// Wait for relay mailbox to connect.
	deadline := time.Now().Add(3 * time.Second)
	for h.ActiveProject().RelayState != relay.StateConnected {
		if time.Now().After(deadline) {
			t.Fatalf("relay mailbox never connected: %+v", h.ActiveProject())
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Over the blind relay, Project A's bob gets in, and Project B's bob does not while A is mounted.
	rClient := relay.NewClient()
	fetch := func(sessionKey string) sealedReply {
		env, ak, err := seal.Request(h.seal.Public(), "/sessions", seal.Head{Key: sessionKey, Time: time.Now().Unix(), Version: a2aVersion, Extensions: sessionsURI}, []byte(emptyFetch))
		if err != nil {
			t.Fatal(err)
		}
		ans, e := rClient.Send(ctx, relayTS.URL, h.seal.Public(), "/sessions", env)
		if e != nil {
			t.Fatalf("relay Send: %v", e)
		}
		plain, err := seal.OpenAnswer(ak, ans)
		if err != nil {
			t.Fatalf("OpenAnswer: %v", err)
		}
		var rep sealedReply
		if err := json.Unmarshal(plain, &rep); err != nil {
			t.Fatalf("unmarshal sealedReply: %v", err)
		}
		return rep
	}
	if rep := fetch(sessA); rep.Status != http.StatusOK || !strings.Contains(string(rep.Body), `"sessions"`) {
		t.Fatalf("proj_a bob = %d %s", rep.Status, rep.Body)
	}
	for _, key := range []string{sessB, keyA, keyB} {
		if rep := fetch(key); rep.Status != http.StatusUnauthorized {
			t.Fatalf("another key = %d, want 401", rep.Status)
		}
	}

	// Unmount Project A cleanly detaches the relay without wiping saved permissions.
	if e := h.UnmountProject(); e != nil {
		t.Fatal(e)
	}
	if h.ActiveProject().Active {
		t.Fatal("project still active after UnmountProject")
	}
	if len(h.book.ConnectionsFor(mA.ID)) != 1 {
		t.Errorf("UnmountProject lost saved permissions for proj_a")
	}
}

func TestProjectSessionAutoExposureAndHumanApprovalGate(t *testing.T) {
	_, relayTS := startTestRelay(t)
	h := newTestHub(t)

	mA, rootA := writeProjectDir(t, "proj-a", relayTS.URL)
	outside := t.TempDir()

	if e := h.book.AddProjectConnection(Connection{
		Name: "bob", Project: mA.ID, Role: "teammate",
		KeyHash: hash(token()), SessionHash: hash(token()),
		PerHour: 120,
	}); e != nil {
		t.Fatal(e)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if e := h.MountProject(ctx, mA); e != nil {
		t.Fatal(e)
	}

	// Share 3 sessions:
	// 1. "backend" inside rootA -> matches role.sessions AND project root -> AUTO-EXPOSED!
	// 2. "secret_slot" inside rootA -> not in role.sessions -> NOT exposed.
	// 3. "reviewer" outside rootA -> outside project root -> NOT exposed.
	for _, s := range []Session{
		{ID: "claude:1", Name: "backend", Agent: "Claude Code", Folder: rootA},
		{ID: "claude:2", Name: "secret_slot", Agent: "Claude Code", Folder: rootA},
		{ID: "claude:3", Name: "reviewer", Agent: "Claude Code", Folder: outside},
	} {
		if e := h.talks.Share(s); e != nil {
			t.Fatal(e)
		}
	}

	offered := h.talks.Offered("bob")
	if len(offered) != 1 || offered[0].Name != "backend" {
		t.Fatalf("offered to bob = %+v, want only [backend]", offered)
	}

	// First incoming message from bob to auto-exposed "backend" MUST be accepted into held/asked state
	// (preserving first-conversation human approval!).
	if e := h.talks.Receive("bob", Parcel{ID: "msg00001", From: "frontend", To: "backend", Text: "hi from bob"}); e != nil {
		t.Fatalf("Receive to auto-exposed backend: %v", e)
	}
	_, talks := h.talks.Snapshot()
	if len(talks) != 1 || talks[0].State != "asked" {
		t.Fatalf("talk state = %+v, want asked (first-conversation human approval)", talks)
	}
	// Session must not receive the held message until the human approves.
	if msgs := h.talks.Take("claude:1"); len(msgs) != 0 {
		t.Fatalf("session received unapproved message: %+v", msgs)
	}

	// Unlisted slot and outside-root session reject messages from bob with not_found.
	if e := h.talks.Receive("bob", Parcel{ID: "msg00002", From: "frontend", To: "secret_slot", Text: "nope"}); e == nil || e.Code != "not_found" {
		t.Errorf("secret_slot receive = %v, want not_found", e)
	}
	if e := h.talks.Receive("bob", Parcel{ID: "msg00003", From: "frontend", To: "reviewer", Text: "nope"}); e == nil || e.Code != "not_found" {
		t.Errorf("outside-root reviewer receive = %v, want not_found", e)
	}

	// Unmounting Project A immediately revokes auto-exposure.
	if e := h.UnmountProject(); e != nil {
		t.Fatal(e)
	}
	if got := h.talks.Offered("bob"); len(got) != 0 {
		t.Errorf("offered after unmount = %+v, want empty", got)
	}
}

func TestTwoHubsMeetOverBlindRelay(t *testing.T) {
	_, relayTS := startTestRelay(t)
	alice := newTestHub(t)
	bob := newTestHub(t)

	mAlice, rootAlice := writeProjectDir(t, "shared-app", relayTS.URL)
	mBob, rootBob := writeProjectDir(t, "shared-app", relayTS.URL)

	// Pair Alice <-> Bob directly in Book + reach.json via Relay (no direct URL!).
	keyA2B, sessA2B := token(), token()
	keyB2A, sessB2A := token(), token()

	if e := alice.book.AddProjectConnection(Connection{
		Name: "bob", Project: mAlice.ID, Role: "teammate",
		KeyHash: hash(keyB2A), SessionHash: hash(sessB2A), HubKey: bob.seal.Public(),
		PerHour: 120,
	}); e != nil {
		t.Fatal(e)
	}
	if err := peers.Put(alice.dir, peers.Reach{
		Name: "bob", Project: mAlice.ID, Relay: relayTS.URL,
		Key: keyA2B, SessionKey: sessA2B, HubKey: bob.seal.Public(),
	}); err != nil {
		t.Fatal(err)
	}

	if e := bob.book.AddProjectConnection(Connection{
		Name: "alice", Project: mBob.ID, Role: "teammate",
		KeyHash: hash(keyA2B), SessionHash: hash(sessA2B), HubKey: alice.seal.Public(),
		PerHour: 120,
	}); e != nil {
		t.Fatal(e)
	}
	if err := peers.Put(bob.dir, peers.Reach{
		Name: "alice", Project: mBob.ID, Relay: relayTS.URL,
		Key: keyB2A, SessionKey: sessB2A, HubKey: alice.seal.Public(),
	}); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	if e := alice.MountProject(ctx, mAlice); e != nil {
		t.Fatal(e)
	}
	if e := bob.MountProject(ctx, mBob); e != nil {
		t.Fatal(e)
	}

	// Share sessions inside each project root.
	if e := alice.talks.Share(Session{ID: "claude:a1", Name: "backend", Agent: "Claude Code", Folder: rootAlice}); e != nil {
		t.Fatal(e)
	}
	if e := bob.talks.Share(Session{ID: "claude:b1", Name: "reviewer", Agent: "Claude Code", Folder: rootBob}); e != nil {
		t.Fatal(e)
	}

	// Start meet loops on both hubs.
	go alice.meet(ctx)
	go bob.meet(ctx)

	// Wait until Alice discovers Bob's "reviewer" session purely through the blind relay!
	deadline := time.Now().Add(5 * time.Second)
	for {
		remote := alice.talks.Remote()
		if slices.ContainsFunc(remote["bob"], func(s RemoteSession) bool { return s.Name == "reviewer" }) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("Alice never saw Bob's reviewer session over blind relay; remote=%+v", remote)
		}
		time.Sleep(50 * time.Millisecond)
	}
}
