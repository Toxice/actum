package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/actum/internal/actumfile"
	"github.com/toxice/actum/internal/errs"
	"github.com/toxice/actum/internal/peers"
	"github.com/toxice/actum/internal/relay"
	"github.com/toxice/actum/internal/seal"
)

func waitRelayConnected(t *testing.T, h *Hub) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for h.ActiveProject().RelayState != relay.StateConnected {
		if time.Now().After(deadline) {
			t.Fatalf("hub never connected to relay: %+v", h.ActiveProject())
		}
		time.Sleep(15 * time.Millisecond)
	}
}

func TestParsePairCodeAndCheckCodeSensitivity(t *testing.T) {
	inv := token()
	h := newTestHub(t)
	raw := PairCodePrefix + inv + "." + h.seal.Public()

	pc, e := ParsePairCode(raw)
	if e != nil || pc.Invite != inv || pc.HubKey != h.seal.Public() {
		t.Fatalf("ParsePairCode = %+v, %v", pc, e)
	}
	for _, bad := range []string{"", "https://example.com", "actum-pair://v1/short.key", "actum-pair://v1/" + inv + ".badkey"} {
		if _, e := ParsePairCode(bad); e == nil || e.Code != "bad_invite" {
			t.Errorf("bad code %q -> %v", bad, e)
		}
	}

	base := PairCheckCode("https://relay.example.com", "payments-api", "alicePub", "bobPub", "invH", "bKH", "bSH", "aKH", "aSH")
	if !regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`).MatchString(base) {
		t.Fatalf("check code format invalid: %q", base)
	}
	// Case-insensitive origin with trailing slash produces identical code.
	sameOrigin := PairCheckCode("HTTPS://RELAY.EXAMPLE.COM/", "payments-api", "alicePub", "bobPub", "invH", "bKH", "bSH", "aKH", "aSH")
	if sameOrigin != base {
		t.Errorf("normalized origin changed check code: %q vs %q", sameOrigin, base)
	}
	// Changing ANY single bound parameter must change the check code.
	variants := []string{
		PairCheckCode("https://evil.example.com", "payments-api", "alicePub", "bobPub", "invH", "bKH", "bSH", "aKH", "aSH"),
		PairCheckCode("https://relay.example.com", "other-api", "alicePub", "bobPub", "invH", "bKH", "bSH", "aKH", "aSH"),
		PairCheckCode("https://relay.example.com", "payments-api", "evePub", "bobPub", "invH", "bKH", "bSH", "aKH", "aSH"),
		PairCheckCode("https://relay.example.com", "payments-api", "alicePub", "evePub", "invH", "bKH", "bSH", "aKH", "aSH"),
		PairCheckCode("https://relay.example.com", "payments-api", "alicePub", "bobPub", "invH2", "bKH", "bSH", "aKH", "aSH"),
		PairCheckCode("https://relay.example.com", "payments-api", "alicePub", "bobPub", "invH", "bKH2", "bSH", "aKH", "aSH"),
		PairCheckCode("https://relay.example.com", "payments-api", "alicePub", "bobPub", "invH", "bKH", "bSH2", "aKH", "aSH"),
		PairCheckCode("https://relay.example.com", "payments-api", "alicePub", "bobPub", "invH", "bKH", "bSH", "aKH2", "aSH"),
		PairCheckCode("https://relay.example.com", "payments-api", "alicePub", "bobPub", "invH", "bKH", "bSH", "aKH", "aSH2"),
	}
	for i, v := range variants {
		if v == base {
			t.Errorf("variant %d produced identical check code %q", i, v)
		}
	}
}

func TestMutualPairingOverBlindRelayBothOrders(t *testing.T) {
	for _, aliceFirst := range []bool{false, true} {
		name := "bob_confirms_first"
		if aliceFirst {
			name = "alice_confirms_first"
		}
		t.Run(name, func(t *testing.T) {
			_, relayTS := startTestRelay(t)
			alice := newTestHub(t)
			bob := newTestHub(t)

			mAlice, _ := writeProjectDir(t, "payments-api", relayTS.URL)
			mBob, _ := writeProjectDir(t, "payments-api", relayTS.URL)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()

			if e := alice.MountProject(ctx, mAlice); e != nil {
				t.Fatal(e)
			}
			if e := bob.MountProject(ctx, mBob); e != nil {
				t.Fatal(e)
			}
			waitRelayConnected(t, alice)
			waitRelayConnected(t, bob)

			// 1. Alice creates one-time pairing code.
			inv, e := alice.PairCreate("teammate", "bob")
			if e != nil || !strings.HasPrefix(inv.Code, PairCodePrefix) {
				t.Fatalf("PairCreate = %+v, %v", inv, e)
			}
			// Before Bob proposes, Alice sees waiting_peer.
			if w, e := alice.PairWatch(inv.ID); e != nil || w.State != "waiting_peer" {
				t.Fatalf("PairWatch before propose = %+v, %v", w, e)
			}

			// 2. Bob proposes over the blind relay.
			bobView, e := bob.PairPropose(ctx, inv.Code, "alice", "teammate")
			if e != nil || bobView.State != "waiting_confirm" || bobView.Check == "" {
				t.Fatalf("PairPropose = %+v, %v", bobView, e)
			}

			// 3. Alice watches and sees the EXACT SAME 12-char check code.
			aliceView, e := alice.PairWatch(inv.ID)
			if e != nil || aliceView.State != "waiting_confirm" {
				t.Fatalf("PairWatch after propose = %+v, %v", aliceView, e)
			}
			if aliceView.Check != bobView.Check {
				t.Fatalf("check code mismatch: alice=%q bob=%q", aliceView.Check, bobView.Check)
			}

			// Zero persistent state written before mutual confirmation!
			if len(alice.book.ConnectionsFor(mAlice.ID)) != 0 || len(bob.book.ConnectionsFor(mBob.ID)) != 0 {
				t.Fatal("persistent connection written before mutual confirmation")
			}

			// 4. Confirm in either order.
			if aliceFirst {
				av, e := alice.PairConfirmInviter(inv.ID, "", true)
				if e != nil || av.State != "waiting_other" {
					t.Fatalf("Alice confirm first = %+v, %v", av, e)
				}
				// Still zero persistent state on Alice until Bob confirms!
				if len(alice.book.ConnectionsFor(mAlice.ID)) != 0 {
					t.Fatal("Alice committed before Bob confirmed!")
				}
				bv, e := bob.PairConfirmJoiner(ctx, bobView.ID, true)
				if e != nil || bv.State != "committed" {
					t.Fatalf("Bob confirm second = %+v, %v", bv, e)
				}
				av2, e := alice.PairWatch(inv.ID)
				if e != nil || av2.State != "committed" {
					t.Fatalf("Alice final watch = %+v, %v", av2, e)
				}
			} else {
				bv, e := bob.PairConfirmJoiner(ctx, bobView.ID, true)
				if e != nil || bv.State != "waiting_other" {
					t.Fatalf("Bob confirm first = %+v, %v", bv, e)
				}
				// Still zero persistent state on Bob until Alice confirms!
				if len(bob.book.ConnectionsFor(mBob.ID)) != 0 {
					t.Fatal("Bob committed before Alice confirmed!")
				}
				av, e := alice.PairConfirmInviter(inv.ID, "", true)
				if e != nil || av.State != "committed" {
					t.Fatalf("Alice confirm second = %+v, %v", av, e)
				}
				bv2, e := bob.PairPollJoiner(ctx, bobView.ID)
				if e != nil || bv2.State != "committed" {
					t.Fatalf("Bob poll after Alice confirm = %+v, %v", bv2, e)
				}
			}

			// 5. Verify both sides have committed hub.json + reach.json AND Bob can immediately call Alice's .act tool over sealed /rpc!
			bobReach, e := peers.FindProject(bob.dir, mBob.ID, "alice")
			if e != nil || bobReach.Relay != relayTS.URL || bobReach.HubKey != alice.seal.Public() {
				t.Fatalf("bob reach = %+v, %v", bobReach, e)
			}
			aliceReach, e := peers.FindProject(alice.dir, mAlice.ID, "bob")
			if e != nil || aliceReach.Relay != relayTS.URL || aliceReach.HubKey != bob.seal.Public() {
				t.Fatalf("alice reach = %+v, %v", aliceReach, e)
			}

			// Real sealed /rpc call from Bob to Alice using the freshly paired action key!
			raw, _ := json.Marshal(map[string]any{"op": "offers"})
			env, ak, err := seal.Request(bobReach.HubKey, "/rpc", seal.Head{Key: bobReach.Key, Time: time.Now().Unix()}, raw)
			if err != nil {
				t.Fatal(err)
			}
			ans, re := relay.NewClient().Send(ctx, bobReach.Relay, bobReach.HubKey, "/rpc", env)
			if re != nil {
				t.Fatalf("Bob /rpc offers to Alice: %v", re)
			}
			plain, err := seal.OpenAnswer(ak, ans)
			if err != nil {
				t.Fatal(err)
			}
			var rep sealedReply
			if err := json.Unmarshal(plain, &rep); err != nil || rep.Status != 200 || !strings.Contains(string(rep.Body), `"search"`) {
				t.Fatalf("offers reply = %d %s (%v)", rep.Status, rep.Body, err)
			}
		})
	}
}

func TestZeroHalfConfirmedStateOnRefusal(t *testing.T) {
	for _, tc := range []struct {
		name         string
		aliceConfirm bool
		bobConfirm   bool
	}{
		{"alice_yes_bob_no", true, false},
		{"bob_yes_alice_no", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, relayTS := startTestRelay(t)
			alice := newTestHub(t)
			bob := newTestHub(t)
			mAlice, _ := writeProjectDir(t, "payments-api", relayTS.URL)
			mBob, _ := writeProjectDir(t, "payments-api", relayTS.URL)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if e := alice.MountProject(ctx, mAlice); e != nil {
				t.Fatal(e)
			}
			if e := bob.MountProject(ctx, mBob); e != nil {
				t.Fatal(e)
			}
			waitRelayConnected(t, alice)
			waitRelayConnected(t, bob)

			inv, e := alice.PairCreate("teammate", "bob")
			if e != nil {
				t.Fatal(e)
			}
			bobView, e := bob.PairPropose(ctx, inv.Code, "alice", "teammate")
			if e != nil {
				t.Fatal(e)
			}

			if tc.aliceConfirm && !tc.bobConfirm {
				if av, e := alice.PairConfirmInviter(inv.ID, "", true); e != nil || av.State != "waiting_other" {
					t.Fatalf("alice yes = %+v, %v", av, e)
				}
				if bv, e := bob.PairConfirmJoiner(ctx, bobView.ID, false); e != nil || bv.State != "refused" {
					t.Fatalf("bob no = %+v, %v", bv, e)
				}
				if av, e := alice.PairWatch(inv.ID); e != nil || av.State != "refused" {
					t.Fatalf("alice watch after bob no = %+v, %v", av, e)
				}
			} else {
				if bv, e := bob.PairConfirmJoiner(ctx, bobView.ID, true); e != nil || bv.State != "waiting_other" {
					t.Fatalf("bob yes = %+v, %v", bv, e)
				}
				if av, e := alice.PairConfirmInviter(inv.ID, "", false); e != nil || av.State != "refused" {
					t.Fatalf("alice no = %+v, %v", av, e)
				}
				if bv, e := bob.PairPollJoiner(ctx, bobView.ID); e != nil || bv.State != "refused" {
					t.Fatalf("bob poll after alice no = %+v, %v", bv, e)
				}
			}

			// ZERO persistent state on EITHER machine!
			if len(alice.book.ConnectionsFor(mAlice.ID)) != 0 {
				t.Errorf("Alice persisted connection despite refusal")
			}
			if len(bob.book.ConnectionsFor(mBob.ID)) != 0 {
				t.Errorf("Bob persisted connection despite refusal")
			}
			if list, _ := peers.List(alice.dir); len(list) != 0 {
				t.Errorf("Alice persisted reach despite refusal: %+v", list)
			}
			if list, _ := peers.List(bob.dir); len(list) != 0 {
				t.Errorf("Bob persisted reach despite refusal: %+v", list)
			}
		})
	}
}

func TestPairingSecurityAndUnpairIsolation(t *testing.T) {
	now := time.Date(2026, 12, 27, 20, 0, 0, 0, time.UTC)
	var clockMu sync.Mutex
	clock := func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}

	var rSrv *relay.Server
	relayTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rSrv.Handler().ServeHTTP(w, r)
	}))
	var e *errs.Error
	rSrv, e = relay.NewServer(relay.ServerConfig{
		PublicURL:   relayTS.URL,
		PollTimeout: time.Second,
		SendTimeout: 3 * time.Second,
		OnlineGrace: time.Second,
		RatePerMin:  2000,
		Now:         clock,
	})
	if e != nil {
		relayTS.Close()
		t.Fatal(e)
	}
	t.Cleanup(func() {
		rSrv.Close()
		relayTS.Close()
	})

	alice := newTestHub(t)
	bob := newTestHub(t)
	alice.now, bob.now = clock, clock

	mAlice, _ := writeProjectDir(t, "payments-api", relayTS.URL)
	mOther, _ := writeProjectDir(t, "other-repo", relayTS.URL)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if e := alice.MountProject(ctx, mAlice); e != nil {
		t.Fatal(e)
	}
	if e := bob.MountProject(ctx, mOther); e != nil {
		t.Fatal(e)
	}
	waitRelayConnected(t, alice)
	waitRelayConnected(t, bob)

	// 1. Project name mismatch rejected.
	inv, e := alice.PairCreate("teammate", "bob")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := bob.PairPropose(ctx, inv.Code, "alice", "teammate"); e == nil || e.Code != "project_mismatch" {
		t.Fatalf("project mismatch = %v, want project_mismatch", e)
	}

	// Switch Bob to matching project.
	_ = bob.UnmountProject()
	mBob, _ := writeProjectDir(t, "payments-api", relayTS.URL)
	if e := bob.MountProject(ctx, mBob); e != nil {
		t.Fatal(e)
	}
	waitRelayConnected(t, bob)

	// 2. Single-use invite: first proposal succeeds, second proposal with same code fails with bad_invite.
	if _, e := bob.PairPropose(ctx, inv.Code, "alice", "teammate"); e != nil {
		t.Fatalf("first propose failed: %v", e)
	}
	if _, e := bob.PairPropose(ctx, inv.Code, "alice2", "teammate"); e == nil || e.Code != "bad_invite" {
		t.Fatalf("replay propose = %v, want bad_invite", e)
	}

	// 3. Expired invite (> 15 min) rejected.
	inv2, e := alice.PairCreate("teammate", "charlie")
	if e != nil {
		t.Fatal(e)
	}
	clockMu.Lock()
	now = now.Add(PairTTL + time.Minute)
	clockMu.Unlock()
	if _, e := bob.PairPropose(ctx, inv2.Code, "alice", "teammate"); e == nil || e.Code != "bad_invite" {
		t.Fatalf("expired propose = %v, want bad_invite", e)
	}

	// 4. UnpairProject revokes active project peer without touching other projects or legacy peers.
	if e := alice.book.AddProjectConnection(Connection{Name: "bob", Project: mAlice.ID, Role: "teammate", KeyHash: hash("k1"), PerHour: 60}); e != nil {
		t.Fatal(e)
	}
	if e := alice.book.AddProjectConnection(Connection{Name: "bob", Project: "other_proj", Role: "teammate", KeyHash: hash("k2"), PerHour: 60}); e != nil {
		t.Fatal(e)
	}
	_ = peers.Put(alice.dir, peers.Reach{Name: "bob", Project: mAlice.ID, Relay: relayTS.URL, Key: "r1"})
	_ = peers.Put(alice.dir, peers.Reach{Name: "bob", Project: "other_proj", Relay: relayTS.URL, Key: "r2"})

	if e := alice.UnpairProject("bob"); e != nil {
		t.Fatalf("UnpairProject: %v", e)
	}
	if len(alice.book.ConnectionsFor(mAlice.ID)) != 0 {
		t.Error("active project bob still in Book")
	}
	if _, e := peers.FindProject(alice.dir, mAlice.ID, "bob"); e == nil {
		t.Error("active project bob still in reach.json")
	}
	if len(alice.book.ConnectionsFor("other_proj")) != 1 {
		t.Error("other_proj bob was touched by UnpairProject")
	}
	if _, e := peers.FindProject(alice.dir, "other_proj", "bob"); e != nil {
		t.Error("other_proj bob reach was touched by UnpairProject")
	}
}

func TestProjectAndPairingControlAPIRoundTrip(t *testing.T) {
	_, relayTS := startTestRelay(t)
	h := newTestHub(t)
	h.key = token()
	h.logins, _ = OpenLogins(h.dir, h.now)

	// Start control HTTP test server.
	ctlTS := httptest.NewServer(h.control())
	t.Cleanup(ctlTS.Close)
	h.port = 0 // override Host check by matching ctlTS host below
	// control() checks r.Host == "127.0.0.1:<port>"; extract real port from ctlTS.URL.
	_, portStr, _ := strings.Cut(strings.TrimPrefix(ctlTS.URL, "http://"), ":")
	for _, r := range portStr {
		h.port = h.port*10 + int(r-'0')
	}
	// Recreate handler with the actual port bound.
	ctlTS.Config.Handler = h.control()

	client := &Client{base: ctlTS.URL, key: h.key, http: ctlTS.Client()}

	m, _ := writeProjectDir(t, "payments-api", relayTS.URL)

	// Mounting an unapproved Actumfile through /api/project/mount MUST be refused with approval_required!
	if _, e := client.MountProject(m.Path, true); e == nil || e.Code != "approval_required" {
		t.Fatalf("unapproved MountProject = %v, want approval_required", e)
	}

	// Approve in projects.json, then mount via Client.
	if e := actumfile.NewGate(actumfile.NewFileStore(h.dir), h.now).Approve(m, m.Digest); e != nil {
		t.Fatal(e)
	}
	st, e := client.MountProject(m.Path, true)
	if e != nil || !st.Active || st.Name != "payments-api" {
		t.Fatalf("MountProject = %+v, %v", st, e)
	}

	// Status via Client.
	ov, e := client.ProjectStatus()
	if e != nil || !ov.Active || ov.Name != "payments-api" || len(ov.Agents) != 1 {
		t.Fatalf("ProjectStatus = %+v, %v", ov, e)
	}

	// PairCreate + PairWatch + cancel via Client.
	inv, e := client.PairCreate("teammate", "bob")
	if e != nil || inv.Code == "" {
		t.Fatalf("PairCreate = %+v, %v", inv, e)
	}
	v, e := client.PairWatch(inv.ID)
	if e != nil || v.State != "waiting_peer" {
		t.Fatalf("PairWatch = %+v, %v", v, e)
	}
	if _, e := client.PairConfirmInviter(inv.ID, "", false); e != nil {
		t.Fatalf("cancel open invite = %v", e)
	}

	// Unmount via Client.
	if e := client.UnmountProject(); e != nil {
		t.Fatalf("UnmountProject = %v", e)
	}
	ov2, e := client.ProjectStatus()
	if e != nil || ov2.Active {
		t.Fatalf("status after unmount = %+v, %v", ov2, e)
	}
}
