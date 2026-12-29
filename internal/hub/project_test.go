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

	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/ostiofile"
	"github.com/toxice/actum/internal/peers"
	"github.com/toxice/actum/internal/relay"
	"github.com/toxice/actum/internal/seal"
)

const testEchoAct = `server "repo" {
  description = "Repo helper"
  a2a {
    actions = [search, diff]
    version = "1.0.0"
  }
}

action "search" {
  description = "Searches the repo."
  input { text: str "Query" }
  output = str
  do { "found:{input.text}" }
}

action "diff" {
  description = "Shows diff."
  input { text: str "Ref" }
  output = str
  do { "diff:{input.text}" }
}
`

func writeProjectDir(t *testing.T, name, relayURL string) (*ostiofile.Manifest, string) {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "tools"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "tools", "repo.act"), []byte(testEchoAct), 0o644); err != nil {
		t.Fatal(err)
	}
	af := "ostiofile 1\n" +
		`project "` + name + `" { description = "Test project" }` + "\n" +
		`transport { relay = "` + relayURL + `" }` + "\n" +
		`load { files = ["./tools/repo.act"] }` + "\n" +
		`slot "backend" { description = "Backend work" }` + "\n" +
		`slot "reviewer" { description = "Review work" }` + "\n" +
		`role "teammate" {` + "\n" +
		`  allow = ["repo/search", "repo/diff"]` + "\n" +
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
	h.tasks, err = OpenTasks(dir, h.now)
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
	h.agents = NewAgents(nil, openFile)
	t.Cleanup(func() {
		_ = h.UnmountProject()
		h.talks.Close()
		h.agents.Close()
		h.tasks.Close(0)
	})
	return h
}

func TestBookProjectScopingSyncRoleAndForgetIsolation(t *testing.T) {
	dir := t.TempDir()
	b, err := OpenBook(dir, time.Now)
	if err != nil {
		t.Fatal(err)
	}

	// Same peer name "bob" in two different projects must not collide.
	if e := b.AddProjectConnection(Connection{
		Name: "bob", Project: "proj_a", Role: "teammate",
		KeyHash: hash("key_a"), SessionHash: hash("sess_a"),
		Allowed: []string{"repo/search", "repo/diff"}, PerHour: 120,
	}); e != nil {
		t.Fatalf("add proj_a bob: %v", e)
	}
	if e := b.AddProjectConnection(Connection{
		Name: "bob", Project: "proj_b", Role: "reviewer",
		KeyHash: hash("key_b"), SessionHash: hash("sess_b"),
		Allowed: []string{"repo/search"}, PerHour: 60,
	}); e != nil {
		t.Fatalf("add proj_b bob: %v", e)
	}

	// Local downgrade on proj_a bob: deny repo/diff and cap PerHour to 40.
	allowDown := []string{"repo/search"}
	limDown := 40
	if e := b.UpdateProject("proj_a", "bob", &allowDown, &limDown, nil); e != nil {
		t.Fatal(e)
	}

	// SyncRole adds ci/status and raises role per_hour to 200:
	// proj_a bob should gain ci/status, keep repo/diff denied, and keep PerHour capped at 40!
	affected, e := b.SyncRole("proj_a", "teammate", []string{"repo/search", "repo/diff", "ci/status"}, 200)
	if e != nil || !slices.Equal(affected, []string{"bob"}) {
		t.Fatalf("SyncRole = %v, %v", affected, e)
	}
	connsA := b.ConnectionsFor("proj_a")
	if len(connsA) != 1 {
		t.Fatalf("connsA = %+v", connsA)
	}
	if !slices.Equal(connsA[0].Allowed, []string{"ci/status", "repo/search"}) {
		t.Errorf("Allowed = %v, want [ci/status repo/search] (repo/diff stayed denied)", connsA[0].Allowed)
	}
	if connsA[0].PerHour != 40 || connsA[0].MaxPerHour != 40 {
		t.Errorf("PerHour=%d MaxPerHour=%d, want 40/40", connsA[0].PerHour, connsA[0].MaxPerHour)
	}

	// Book.Forget on legacy ("") MUST NOT wipe proj_a or proj_b Allowed entries!
	if e := b.Forget("repo", nil); e != nil {
		t.Fatal(e)
	}
	if got := b.ConnectionsFor("proj_b")[0].Allowed; !slices.Equal(got, []string{"repo/search"}) {
		t.Errorf("Forget wiped inactive project proj_b Allowed: %v", got)
	}
	if got := b.ConnectionsFor("proj_a")[0].Allowed; !slices.Equal(got, []string{"ci/status", "repo/search"}) {
		t.Errorf("Forget wiped inactive project proj_a Allowed: %v", got)
	}
}

func TestMountProjectRelayRPCAndCrossProjectIsolation(t *testing.T) {
	_, relayTS := startTestRelay(t)
	h := newTestHub(t)

	mA, _ := writeProjectDir(t, "proj-a", relayTS.URL)
	mB, _ := writeProjectDir(t, "proj-b", relayTS.URL)

	keyA, sessA := token(), token()
	keyB, sessB := token(), token()

	if e := h.book.AddProjectConnection(Connection{
		Name: "bob", Project: mA.ID, Role: "teammate",
		KeyHash: hash(keyA), SessionHash: hash(sessA),
		Allowed: []string{"repo/search"}, PerHour: 120,
	}); e != nil {
		t.Fatal(e)
	}
	if e := h.book.AddProjectConnection(Connection{
		Name: "bob", Project: mB.ID, Role: "teammate",
		KeyHash: hash(keyB), SessionHash: hash(sessB),
		Allowed: []string{"repo/search"}, PerHour: 120,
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

	// 1. Sealed POST /rpc offers over the blind relay succeeds for Project A's bob.
	rClient := relay.NewClient()
	callRPC := func(actionKey string, payload any) sealedReply {
		raw, _ := json.Marshal(payload)
		env, ak, err := seal.Request(h.seal.Public(), "/rpc", seal.Head{Key: actionKey, Time: time.Now().Unix()}, raw)
		if err != nil {
			t.Fatal(err)
		}
		ans, e := rClient.Send(ctx, relayTS.URL, h.seal.Public(), "/rpc", env)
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

	rep := callRPC(keyA, map[string]any{"op": "offers"})
	if rep.Status != http.StatusOK || !strings.Contains(string(rep.Body), `"search"`) {
		t.Fatalf("proj_a offers = %d %s", rep.Status, rep.Body)
	}

	// 2. Sealed POST /rpc send executes repo/search over the blind relay.
	rpcReq := map[string]any{
		"jsonrpc": "2.0", "id": 1, "method": "SendMessage",
		"params": map[string]any{
			"message": map[string]any{
				"messageId": "m1", "role": "ROLE_USER",
				"parts": []map[string]any{{"text": "hello"}},
			},
		},
	}
	sendRep := callRPC(keyA, map[string]any{"op": "send", "agent": "repo", "action": "search", "request": rpcReq})
	if sendRep.Status != http.StatusOK || !strings.Contains(string(sendRep.Body), `"found:hello"`) {
		t.Fatalf("proj_a send = %d %s", sendRep.Status, sendRep.Body)
	}

	// 3. Cross-project isolation: Project B's bob MUST be rejected with 401 while Project A is mounted!
	repB := callRPC(keyB, map[string]any{"op": "offers"})
	if repB.Status != http.StatusUnauthorized {
		t.Fatalf("proj_b bob on mounted proj_a = %d, want 401", repB.Status)
	}

	// 4. Unmount Project A cleanly detaches the relay without wiping saved permissions.
	if e := h.UnmountProject(); e != nil {
		t.Fatal(e)
	}
	if h.ActiveProject().Active {
		t.Fatal("project still active after UnmountProject")
	}
	if len(h.book.ConnectionsFor(mA.ID)) != 1 || len(h.book.ConnectionsFor(mA.ID)[0].Allowed) == 0 {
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
		Allowed: []string{"repo/search"}, PerHour: 120,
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
	// Speed up meet scan for the test.
	oldScan, oldWait := meetScan, fetchWait
	meetScan, fetchWait = 100*time.Millisecond, 500*time.Millisecond
	t.Cleanup(func() { meetScan, fetchWait = oldScan, oldWait })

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
		Allowed: []string{"repo/search"}, PerHour: 120,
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
		Allowed: []string{"repo/search"}, PerHour: 120,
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
