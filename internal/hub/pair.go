package hub

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"os/user"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/toxice/ostio-cli/internal/a2a"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/ostiofile"
	"github.com/toxice/ostio-cli/internal/peers"
	"github.com/toxice/ostio-cli/internal/seal"
)

const (
	// PairTTL is how long a one-time pairing code and pending pair stay valid in memory.
	PairTTL = 15 * time.Minute
	// PairCodePrefix is the compact one-time pairing URI prefix.
	PairCodePrefix = "ostio-pair://v1/"
	maxPairPending = 64
)

// PairCode holds a parsed ostio-pair://v1/<invite>.<hub_key> code.
type PairCode struct {
	Invite string
	HubKey string
}

// ParsePairCode validates and splits an ostio-pair://v1/... pairing code.
func ParsePairCode(raw string) (PairCode, *errs.Error) {
	s := strings.TrimSpace(raw)
	rest, ok := strings.CutPrefix(s, PairCodePrefix)
	if !ok {
		return PairCode{}, errs.New("bad_invite", "pairing code must start with "+PairCodePrefix, "paste the full pairing code from your teammate's ostio pair output")
	}
	inv, hk, ok := strings.Cut(rest, ".")
	if !ok || !ourCode.MatchString(inv) || !seal.ValidPublic(hk) {
		return PairCode{}, errs.New("bad_invite", "pairing code is malformed", "copy the entire ostio-pair://v1/... code without edits")
	}
	return PairCode{Invite: inv, HubKey: hk}, nil
}

// PairCheckCode computes the 12-char Crockford Base32 `ostio check v2` code bound to every pairing parameter.
func PairCheckCode(origin, projectName, aliceHubKey, bobHubKey, inviteHash, bobKeyHash, bobSessionHash, aliceKeyHash, aliceSessionHash string) string {
	sum := sha256.Sum256([]byte(strings.Join([]string{
		"ostio check v2",
		strings.ToLower(strings.TrimRight(origin, "/")),
		projectName,
		aliceHubKey,
		bobHubKey,
		inviteHash,
		bobKeyHash,
		bobSessionHash,
		aliceKeyHash,
		aliceSessionHash,
	}, "\n")))
	n := binary.BigEndian.Uint64(sum[:8])
	var b strings.Builder
	for i := range 12 {
		if i > 0 && i%4 == 0 {
			b.WriteByte('-')
		}
		b.WriteByte(checkLetters[n>>59])
		n <<= 5
	}
	return b.String()
}

// PairInvite is returned to the inviter CLI by PairCreate.
type PairInvite struct {
	ID        string    `json:"id"`
	Code      string    `json:"code"`
	Project   string    `json:"project"`
	Role      string    `json:"role"`
	As        string    `json:"as,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// PairView is the non-secret status of an in-flight pairing (inviter or joiner side).
type PairView struct {
	ID        string    `json:"id"`
	Side      string    `json:"side"`  // "inviter" or "joiner"
	State     string    `json:"state"` // "waiting_peer", "waiting_confirm", "waiting_other", "committed", "refused", "expired"
	Project   string    `json:"project"`
	Role      string    `json:"role"`
	PeerName  string    `json:"peer_name,omitempty"`
	SaidName  string    `json:"said_name,omitempty"`
	Check     string    `json:"check,omitempty"`
	Allowed   []string  `json:"allowed,omitempty"`
	Sessions  []string  `json:"sessions,omitempty"`
	ExpiresAt time.Time `json:"expires_at"`
}

// --- in-memory pairing state (zero disk persistence until mutual commit) ---

type pairInviteRec struct {
	id          string
	codeHash    string
	projectID   string
	projectName string
	origin      string
	mode        string
	role        ostiofile.Role
	asName      string
	expiresAt   time.Time
	used        bool
}

type inviterPair struct {
	id               string
	waitHash         string
	projectID        string
	projectName      string
	origin           string
	mode             string
	role             ostiofile.Role
	localName        string
	saidName         string
	bobHubKey        string
	bobKeyHash       string
	bobSessionHash   string
	aliceKey         string // plaintext key Alice will send to Bob (stored in Alice's reach.json ONLY on mutual commit)
	aliceSession     string // plaintext session key Alice will send to Bob
	aliceKeyHash     string
	aliceSessionHash string
	check            string
	expiresAt        time.Time

	aliceConfirmed bool
	bobConfirmed   bool
	refused        bool
	committed      bool
}

type joinerPair struct {
	id               string
	remotePairID     string
	waitToken        string
	projectID        string
	projectName      string
	origin           string
	mode             string
	role             ostiofile.Role
	localName        string
	aliceHubKey      string
	aliceKeyHash     string
	aliceSessionHash string
	bobKey           string // plaintext key Bob will send to Alice (stored in Bob's reach.json ONLY on mutual commit)
	bobSession       string // plaintext session key Bob will send to Alice
	bobKeyHash       string
	bobSessionHash   string
	check            string
	expiresAt        time.Time

	decided   bool
	committed bool
	refused   bool
}

type pairStore struct {
	mu       sync.Mutex
	invites  map[string]*pairInviteRec
	inviters map[string]*inviterPair
	joiners  map[string]*joinerPair
}

func (h *Hub) pairs() *pairStore {
	h.pairOnce.Do(func() {
		h.pairSt = &pairStore{
			invites:  map[string]*pairInviteRec{},
			inviters: map[string]*inviterPair{},
			joiners:  map[string]*joinerPair{},
		}
	})
	return h.pairSt
}

func (ps *pairStore) sweepLocked(now time.Time) {
	for id, inv := range ps.invites {
		if now.After(inv.expiresAt) {
			delete(ps.invites, id)
		}
	}
	for id, ip := range ps.inviters {
		if now.After(ip.expiresAt) && !ip.committed {
			delete(ps.inviters, id)
		}
	}
	for id, jp := range ps.joiners {
		if now.After(jp.expiresAt) && !jp.committed {
			delete(ps.joiners, id)
		}
	}
}

func projectOrigin(m *ostiofile.Manifest) (origin, mode string, e *errs.Error) {
	if m == nil || m.File == nil {
		return "", "", errs.New("no_active_project", "no Ostiofile project is active on this hub", "run ostio up in your project folder first")
	}
	mode = m.File.Transport.Mode
	if mode == ostiofile.ModeRelay {
		return m.File.Transport.Relay, mode, nil
	}
	return m.File.Transport.URL, mode, nil
}

func findRole(m *ostiofile.Manifest, roleName string) (ostiofile.Role, *errs.Error) {
	var names []string
	for _, r := range m.File.Roles {
		names = append(names, r.Name)
		if r.Name == roleName {
			return r, nil
		}
	}
	slices.Sort(names)
	return ostiofile.Role{}, errs.New("unknown_role",
		"role "+strconv.Quote(roleName)+" is not declared in Ostiofile",
		"use one of: "+strings.Join(names, ", "))
}

func (h *Hub) displayName() string {
	if h.myName != "" {
		return h.myName
	}
	if u, err := user.Current(); err == nil && u.Username != "" {
		name := u.Username
		if _, after, ok := strings.Cut(name, `\`); ok && after != "" {
			name = after
		}
		return name
	}
	return "teammate"
}

func (h *Hub) checkProjectNameFree(projectID, name string) *errs.Error {
	if e := CheckName(name); e != nil {
		return e
	}
	for _, c := range h.book.ConnectionsFor(projectID) {
		if c.Name == name {
			return errs.New("duplicate_name", "the name "+strconv.Quote(name)+" is already paired in this project",
				"choose another --as name, or run ostio unpair "+name+" first")
		}
	}
	return nil
}

// --- Inviter side ---

// PairCreate generates a 15-minute single-use pairing code bound to the active project and role.
func (h *Hub) PairCreate(roleName, asName string) (PairInvite, *errs.Error) {
	m := h.activeManifest()
	origin, mode, e := projectOrigin(m)
	if e != nil {
		return PairInvite{}, e
	}
	role, e := findRole(m, roleName)
	if e != nil {
		return PairInvite{}, e
	}
	if asName != "" {
		if e := h.checkProjectNameFree(m.ID, asName); e != nil {
			return PairInvite{}, e
		}
	}

	now := h.now()
	invCode := token()
	id := token()[:16]
	exp := now.Add(PairTTL)

	ps := h.pairs()
	ps.mu.Lock()
	ps.sweepLocked(now)
	if len(ps.invites) >= maxPairPending {
		ps.mu.Unlock()
		return PairInvite{}, errs.New("too_many_requests", "too many pending pairing codes", "wait for existing codes to expire")
	}
	ps.invites[id] = &pairInviteRec{
		id:          id,
		codeHash:    hash(invCode),
		projectID:   m.ID,
		projectName: m.File.Project.Name,
		origin:      origin,
		mode:        mode,
		role:        role,
		asName:      asName,
		expiresAt:   exp,
	}
	ps.mu.Unlock()

	return PairInvite{
		ID:        id,
		Code:      PairCodePrefix + invCode + "." + h.seal.Public(),
		Project:   m.File.Project.Name,
		Role:      role.Name,
		As:        asName,
		ExpiresAt: exp,
	}, nil
}

// PairWatch returns the current status of an inviter pairing (from waiting_peer through committed/refused).
func (h *Hub) PairWatch(id string) (PairView, *errs.Error) {
	now := h.now()
	ps := h.pairs()
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.sweepLocked(now)

	if ip, ok := ps.inviters[id]; ok {
		return ip.view(now), nil
	}
	if inv, ok := ps.invites[id]; ok {
		state := "waiting_peer"
		if now.After(inv.expiresAt) {
			state = "expired"
		}
		return PairView{
			ID:        inv.id,
			Side:      "inviter",
			State:     state,
			Project:   inv.projectName,
			Role:      inv.role.Name,
			PeerName:  inv.asName,
			Allowed:   slices.Clone(inv.role.Allow),
			Sessions:  slices.Clone(inv.role.Sessions),
			ExpiresAt: inv.expiresAt,
		}, nil
	}
	return PairView{}, errs.New("not_found", "no pairing with this id is active", "start a new pairing with: ostio pair --role <role>")
}

func (ip *inviterPair) view(now time.Time) PairView {
	st := "waiting_confirm"
	switch {
	case ip.committed:
		st = "committed"
	case ip.refused:
		st = "refused"
	case now.After(ip.expiresAt):
		st = "expired"
	case ip.aliceConfirmed && !ip.bobConfirmed:
		st = "waiting_other"
	}
	return PairView{
		ID:        ip.id,
		Side:      "inviter",
		State:     st,
		Project:   ip.projectName,
		Role:      ip.role.Name,
		PeerName:  ip.localName,
		SaidName:  ip.saidName,
		Check:     ip.check,
		Allowed:   slices.Clone(ip.role.Allow),
		Sessions:  slices.Clone(ip.role.Sessions),
		ExpiresAt: ip.expiresAt,
	}
}

// PairConfirmInviter records Alice's confirm or refuse decision.
// Persistent state is written ONLY when BOTH Alice and Bob have confirmed.
func (h *Hub) PairConfirmInviter(id, localName string, confirm bool) (PairView, *errs.Error) {
	now := h.now()
	ps := h.pairs()
	ps.mu.Lock()
	ps.sweepLocked(now)
	ip, ok := ps.inviters[id]
	if !ok {
		// If Alice cancelled before Bob even proposed, delete the open invite cleanly.
		if inv, invOK := ps.invites[id]; invOK && !confirm {
			delete(ps.invites, id)
			ps.mu.Unlock()
			return PairView{ID: id, Side: "inviter", State: "refused", Project: inv.projectName, Role: inv.role.Name, ExpiresAt: inv.expiresAt}, nil
		}
		ps.mu.Unlock()
		return PairView{}, errs.New("not_found", "no pending pairing with this id", "start a new pairing with: ostio pair --role <role>")
	}
	if now.After(ip.expiresAt) {
		delete(ps.inviters, id)
		ps.mu.Unlock()
		return PairView{ID: id, Side: "inviter", State: "expired", Project: ip.projectName, Role: ip.role.Name}, nil
	}
	if ip.refused {
		v := ip.view(now)
		ps.mu.Unlock()
		return v, nil
	}
	if ip.committed {
		v := ip.view(now)
		ps.mu.Unlock()
		return v, nil
	}
	if !confirm {
		ip.refused = true
		ip.aliceKey, ip.aliceSession = "", ""
		v := ip.view(now)
		ps.mu.Unlock()
		return v, nil
	}

	name := strings.TrimSpace(localName)
	if name == "" {
		name = ip.localName
	}
	if e := h.checkProjectNameFree(ip.projectID, name); e != nil {
		ps.mu.Unlock()
		return PairView{}, e
	}
	ip.localName = name
	ip.aliceConfirmed = true

	shouldCommit := ip.aliceConfirmed && ip.bobConfirmed && !ip.committed
	var commitCopy inviterPair
	if shouldCommit {
		commitCopy = *ip
	}
	v := ip.view(now)
	ps.mu.Unlock()

	if shouldCommit {
		if e := h.commitInviter(&commitCopy); e != nil {
			return PairView{}, e
		}
		ps.mu.Lock()
		if cur, ok := ps.inviters[id]; ok {
			cur.committed = true
			cur.aliceKey, cur.aliceSession = "", ""
			v = cur.view(h.now())
		}
		ps.mu.Unlock()
	}
	return v, nil
}

func (h *Hub) commitInviter(ip *inviterPair) *errs.Error {
	perHourVal := ip.role.PerHour
	if perHourVal == 0 {
		perHourVal = ostiofile.DefaultPerHour
	}
	c := Connection{
		Name:        ip.localName,
		Project:     ip.projectID,
		Role:        ip.role.Name,
		KeyHash:     ip.bobKeyHash,
		SessionHash: ip.bobSessionHash,
		HubKey:      ip.bobHubKey,
		Allowed:     slices.Clone(ip.role.Allow),
		PerHour:     perHourVal,
		Since:       h.now(),
	}
	if ip.mode == ostiofile.ModeDirect {
		c.Address = ip.origin
	}
	if e := h.book.AddProjectConnection(c); e != nil {
		return e
	}
	r := peers.Reach{
		Name:       ip.localName,
		Project:    ip.projectID,
		Key:        ip.aliceKey,
		SessionKey: ip.aliceSession,
		HubKey:     ip.bobHubKey,
	}
	if ip.mode == ostiofile.ModeRelay {
		r.Relay = ip.origin
	} else {
		r.URL = ip.origin
	}
	if err := peers.Put(h.dir, r); err != nil {
		// Roll back Book entry so hub.json and reach.json never diverge!
		_ = h.book.RemoveProject(ip.projectID, ip.localName)
		return asError(err)
	}
	h.refreshAutoExpose()
	h.wakeMeet()
	return nil
}

// --- Wire forms for /pair/propose, /pair/commit, /pair/status ---

type pairProposeWire struct {
	Invite         string `json:"invite"`
	Project        string `json:"project"`
	BobHubKey      string `json:"bob_hub_key"`
	BobKeyHash     string `json:"bob_key_hash"`
	BobSessionHash string `json:"bob_session_hash"`
	SaidName       string `json:"said_name"`
}

type pairProposeRespWire struct {
	PairID           string `json:"pair_id"`
	Wait             string `json:"wait"`
	AliceKeyHash     string `json:"alice_key_hash"`
	AliceSessionHash string `json:"alice_session_hash"`
}

type pairCommitWire struct {
	PairID   string `json:"pair_id"`
	Wait     string `json:"wait"`
	Decision string `json:"decision"` // "confirm" or "refuse"
}

type pairStatusWire struct {
	PairID string `json:"pair_id"`
	Wait   string `json:"wait"`
}

type pairStateRespWire struct {
	State string `json:"state"` // "waiting", "committed", "refused"
}

// --- Door sealed handlers (Inviter receives Bob's proposals & commits) ---

func (d *door) pairPropose(_ *http.Request, c *sealedCall) sealedReply {
	d.joins.Lock()
	defer d.joins.Unlock()
	if retry := d.wait(); retry > 0 {
		return sayBusy(retry)
	}
	if !json.Valid(c.body) {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	var f pairProposeWire
	if err := json.Unmarshal(c.body, &f); err != nil {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	if !ourCode.MatchString(f.Invite) || !seal.ValidPublic(f.BobHubKey) ||
		!hexHash.MatchString(f.BobKeyHash) || !hexHash.MatchString(f.BobSessionHash) ||
		f.BobKeyHash == f.BobSessionHash {
		d.failed = append(d.failed, d.now())
		return sayError(http.StatusBadRequest, "validation_error")
	}
	if f.BobHubKey == d.seal.Public() {
		return sayError(http.StatusBadRequest, "self_pair")
	}
	if !utf8.ValidString(f.SaidName) || utf8.RuneCountInString(f.SaidName) > 100 ||
		strings.ContainsFunc(f.SaidName, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Bidi_Control, r) }) {
		return sayError(http.StatusBadRequest, "validation_error")
	}

	m := d.activeManifest()
	if m == nil {
		return sayError(http.StatusServiceUnavailable, "no_active_project")
	}

	now := d.now()
	invHash := hash(f.Invite)
	ps := d.pairs()
	ps.mu.Lock()
	ps.sweepLocked(now)

	var matched *pairInviteRec
	for _, inv := range ps.invites {
		if !inv.used && same(inv.codeHash, invHash) {
			matched = inv
			break
		}
	}
	if matched == nil || now.After(matched.expiresAt) || matched.projectID != m.ID {
		ps.mu.Unlock()
		d.failed = append(d.failed, now)
		return sayError(http.StatusForbidden, "bad_invite")
	}
	if f.Project != matched.projectName {
		ps.mu.Unlock()
		d.failed = append(d.failed, now)
		return sayError(http.StatusConflict, "project_mismatch")
	}

	// Single-use: consume the invite right now before releasing the lock.
	matched.used = true
	delete(ps.invites, matched.id)

	aliceKey := token()
	aliceSession := token()
	aliceKeyHash := hash(aliceKey)
	aliceSessionHash := hash(aliceSession)
	waitTok := token()
	check := PairCheckCode(matched.origin, matched.projectName, d.seal.Public(), f.BobHubKey, invHash,
		f.BobKeyHash, f.BobSessionHash, aliceKeyHash, aliceSessionHash)

	ip := &inviterPair{
		id:               matched.id,
		waitHash:         hash(waitTok),
		projectID:        matched.projectID,
		projectName:      matched.projectName,
		origin:           matched.origin,
		mode:             matched.mode,
		role:             matched.role,
		localName:        matched.asName,
		saidName:         f.SaidName,
		bobHubKey:        f.BobHubKey,
		bobKeyHash:       f.BobKeyHash,
		bobSessionHash:   f.BobSessionHash,
		aliceKey:         aliceKey,
		aliceSession:     aliceSession,
		aliceKeyHash:     aliceKeyHash,
		aliceSessionHash: aliceSessionHash,
		check:            check,
		expiresAt:        matched.expiresAt,
	}
	ps.inviters[ip.id] = ip
	ps.mu.Unlock()

	return say(http.StatusAccepted, pairProposeRespWire{
		PairID:           ip.id,
		Wait:             waitTok,
		AliceKeyHash:     aliceKeyHash,
		AliceSessionHash: aliceSessionHash,
	})
}

func (d *door) pairCommit(_ *http.Request, c *sealedCall) sealedReply {
	if !json.Valid(c.body) {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	var f pairCommitWire
	if err := json.Unmarshal(c.body, &f); err != nil || f.PairID == "" || f.Wait == "" {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	if f.Decision != "confirm" && f.Decision != "refuse" {
		return sayError(http.StatusBadRequest, "validation_error")
	}

	now := d.now()
	wHash := hash(f.Wait)
	ps := d.pairs()
	ps.mu.Lock()
	ps.sweepLocked(now)
	ip, ok := ps.inviters[f.PairID]
	if !ok || !same(ip.waitHash, wHash) {
		ps.mu.Unlock()
		return sayError(http.StatusNotFound, "not_found")
	}
	if now.After(ip.expiresAt) {
		delete(ps.inviters, f.PairID)
		ps.mu.Unlock()
		return say(http.StatusOK, pairStateRespWire{State: "refused"})
	}
	if f.Decision == "refuse" {
		ip.refused = true
		ip.aliceKey, ip.aliceSession = "", ""
		ps.mu.Unlock()
		return say(http.StatusOK, pairStateRespWire{State: "refused"})
	}
	if ip.refused {
		ps.mu.Unlock()
		return say(http.StatusOK, pairStateRespWire{State: "refused"})
	}
	if ip.committed {
		ps.mu.Unlock()
		return say(http.StatusOK, pairStateRespWire{State: "committed"})
	}

	ip.bobConfirmed = true
	shouldCommit := ip.aliceConfirmed && ip.bobConfirmed && !ip.committed
	var commitCopy inviterPair
	if shouldCommit {
		commitCopy = *ip
	}
	ps.mu.Unlock()

	if shouldCommit {
		if e := d.commitInviter(&commitCopy); e != nil {
			return sayError(http.StatusConflict, e.Code)
		}
		ps.mu.Lock()
		if cur, ok := ps.inviters[f.PairID]; ok {
			cur.committed = true
			cur.aliceKey, cur.aliceSession = "", ""
		}
		ps.mu.Unlock()
		return say(http.StatusOK, pairStateRespWire{State: "committed"})
	}
	return say(http.StatusOK, pairStateRespWire{State: "waiting"})
}

func (d *door) pairStatus(_ *http.Request, c *sealedCall) sealedReply {
	if !json.Valid(c.body) {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	var f pairStatusWire
	if err := json.Unmarshal(c.body, &f); err != nil || f.PairID == "" || f.Wait == "" {
		return sayError(http.StatusBadRequest, "bad_request")
	}
	now := d.now()
	wHash := hash(f.Wait)
	ps := d.pairs()
	ps.mu.Lock()
	defer ps.mu.Unlock()
	ps.sweepLocked(now)
	ip, ok := ps.inviters[f.PairID]
	if !ok || !same(ip.waitHash, wHash) {
		return sayError(http.StatusNotFound, "not_found")
	}
	switch {
	case ip.committed:
		return say(http.StatusOK, pairStateRespWire{State: "committed"})
	case ip.refused || now.After(ip.expiresAt):
		return say(http.StatusOK, pairStateRespWire{State: "refused"})
	default:
		return say(http.StatusOK, pairStateRespWire{State: "waiting"})
	}
}

// --- Joiner side (Bob initiates /pair/propose, confirms/refuses /pair/commit, polls /pair/status) ---

// PairPropose sends a sealed /pair/propose to the inviter's hub and returns the shared 12-char check code.
// Nothing is saved to disk until BOTH humans confirm.
func (h *Hub) PairPropose(ctx context.Context, rawCode, asName, roleName string) (PairView, *errs.Error) {
	pc, e := ParsePairCode(rawCode)
	if e != nil {
		return PairView{}, e
	}
	if pc.HubKey == h.seal.Public() {
		return PairView{}, errs.New("self_pair", "cannot pair a hub with itself", "run ostio pair on your teammate's machine")
	}
	m := h.activeManifest()
	origin, mode, e := projectOrigin(m)
	if e != nil {
		return PairView{}, e
	}
	role, e := findRole(m, roleName)
	if e != nil {
		return PairView{}, e
	}
	if e := h.checkProjectNameFree(m.ID, asName); e != nil {
		return PairView{}, e
	}

	bobKey := token()
	bobSession := token()
	bobKeyHash := hash(bobKey)
	bobSessionHash := hash(bobSession)
	invHash := hash(pc.Invite)

	wireReq := pairProposeWire{
		Invite:         pc.Invite,
		Project:        m.File.Project.Name,
		BobHubKey:      h.seal.Public(),
		BobKeyHash:     bobKeyHash,
		BobSessionHash: bobSessionHash,
		SaidName:       h.displayName(),
	}
	rawBody, err := json.Marshal(wireReq)
	if err != nil {
		return PairView{}, asError(err)
	}

	rep, sealed, err := h.sendPairSealed(ctx, mode, origin, pc.HubKey, "/pair/propose", rawBody)
	if err != nil {
		return PairView{}, asError(err)
	}
	if !sealed {
		return PairView{}, pairUnsealedErr(rep)
	}
	if mins, off := h.clockOff(rep); off {
		return PairView{}, wrongClock(mins)
	}
	if rep.Status != http.StatusAccepted {
		return PairView{}, pairWireErr(rep)
	}

	var resp pairProposeRespWire
	if err := json.Unmarshal(rep.Body, &resp); err != nil || resp.PairID == "" || resp.Wait == "" ||
		!hexHash.MatchString(resp.AliceKeyHash) || !hexHash.MatchString(resp.AliceSessionHash) ||
		resp.AliceKeyHash == resp.AliceSessionHash {
		return PairView{}, errs.New("bad_response", "inviter returned malformed pairing response", "check that both machines run the same Ostio version")
	}

	check := PairCheckCode(origin, m.File.Project.Name, pc.HubKey, h.seal.Public(), invHash,
		bobKeyHash, bobSessionHash, resp.AliceKeyHash, resp.AliceSessionHash)
	now := h.now()
	exp := now.Add(PairTTL)
	localID := token()[:16]

	jp := &joinerPair{
		id:               localID,
		remotePairID:     resp.PairID,
		waitToken:        resp.Wait,
		projectID:        m.ID,
		projectName:      m.File.Project.Name,
		origin:           origin,
		mode:             mode,
		role:             role,
		localName:        asName,
		aliceHubKey:      pc.HubKey,
		aliceKeyHash:     resp.AliceKeyHash,
		aliceSessionHash: resp.AliceSessionHash,
		bobKey:           bobKey,
		bobSession:       bobSession,
		bobKeyHash:       bobKeyHash,
		bobSessionHash:   bobSessionHash,
		check:            check,
		expiresAt:        exp,
	}

	ps := h.pairs()
	ps.mu.Lock()
	ps.sweepLocked(now)
	ps.joiners[localID] = jp
	ps.mu.Unlock()

	return jp.view(now), nil
}

func (jp *joinerPair) view(now time.Time) PairView {
	st := "waiting_confirm"
	switch {
	case jp.committed:
		st = "committed"
	case jp.refused:
		st = "refused"
	case now.After(jp.expiresAt):
		st = "expired"
	case jp.decided:
		st = "waiting_other"
	}
	return PairView{
		ID:        jp.id,
		Side:      "joiner",
		State:     st,
		Project:   jp.projectName,
		Role:      jp.role.Name,
		PeerName:  jp.localName,
		Check:     jp.check,
		Allowed:   slices.Clone(jp.role.Allow),
		Sessions:  slices.Clone(jp.role.Sessions),
		ExpiresAt: jp.expiresAt,
	}
}

// PairConfirmJoiner sends Bob's confirm or refuse decision to Alice via sealed POST /pair/commit.
// If Alice already confirmed, Bob atomically commits Alice to hub.json + reach.json immediately.
func (h *Hub) PairConfirmJoiner(ctx context.Context, id string, confirm bool) (PairView, *errs.Error) {
	now := h.now()
	ps := h.pairs()
	ps.mu.Lock()
	ps.sweepLocked(now)
	jp, ok := ps.joiners[id]
	if !ok {
		ps.mu.Unlock()
		return PairView{}, errs.New("not_found", "no pending pairing with this id", "run ostio pair <code> --as <name> --role <role> again")
	}
	copyJP := *jp
	ps.mu.Unlock()

	decision := "refuse"
	if confirm {
		decision = "confirm"
	}
	rawBody, _ := json.Marshal(pairCommitWire{PairID: copyJP.remotePairID, Wait: copyJP.waitToken, Decision: decision})
	rep, sealed, err := h.sendPairSealed(ctx, copyJP.mode, copyJP.origin, copyJP.aliceHubKey, "/pair/commit", rawBody)
	if !confirm {
		// Always discard locally on refuse even if the network call fails.
		ps.mu.Lock()
		if cur, ok := ps.joiners[id]; ok {
			cur.decided, cur.refused = true, true
			cur.bobKey, cur.bobSession = "", ""
		}
		v := copyJP.view(h.now())
		v.State = "refused"
		ps.mu.Unlock()
		return v, nil
	}
	if err != nil {
		return PairView{}, asError(err)
	}
	if !sealed {
		return PairView{}, pairUnsealedErr(rep)
	}
	if rep.Status != http.StatusOK {
		return PairView{}, pairWireErr(rep)
	}
	var stResp pairStateRespWire
	if json.Unmarshal(rep.Body, &stResp) != nil {
		return PairView{}, errs.New("bad_response", "malformed commit reply from inviter", "try pairing again")
	}

	return h.applyJoinerState(id, stResp.State)
}

// PairPollJoiner polls Alice via sealed POST /pair/status and atomically commits when Alice reports "committed".
func (h *Hub) PairPollJoiner(ctx context.Context, id string) (PairView, *errs.Error) {
	now := h.now()
	ps := h.pairs()
	ps.mu.Lock()
	ps.sweepLocked(now)
	jp, ok := ps.joiners[id]
	if !ok {
		ps.mu.Unlock()
		return PairView{}, errs.New("not_found", "no pending pairing with this id", "run ostio pair again")
	}
	if jp.committed || jp.refused {
		v := jp.view(now)
		ps.mu.Unlock()
		return v, nil
	}
	copyJP := *jp
	ps.mu.Unlock()

	rawBody, _ := json.Marshal(pairStatusWire{PairID: copyJP.remotePairID, Wait: copyJP.waitToken})
	rep, sealed, err := h.sendPairSealed(ctx, copyJP.mode, copyJP.origin, copyJP.aliceHubKey, "/pair/status", rawBody)
	if err != nil {
		return PairView{}, asError(err)
	}
	if !sealed {
		return PairView{}, pairUnsealedErr(rep)
	}
	if rep.Status == http.StatusNotFound {
		return h.applyJoinerState(id, "refused")
	}
	if rep.Status != http.StatusOK {
		return PairView{}, pairWireErr(rep)
	}
	var stResp pairStateRespWire
	if json.Unmarshal(rep.Body, &stResp) != nil {
		return PairView{}, errs.New("bad_response", "malformed status reply from inviter", "try pairing again")
	}
	return h.applyJoinerState(id, stResp.State)
}

func (h *Hub) applyJoinerState(id, remoteState string) (PairView, *errs.Error) {
	ps := h.pairs()
	ps.mu.Lock()
	jp, ok := ps.joiners[id]
	if !ok {
		ps.mu.Unlock()
		return PairView{}, errs.New("not_found", "pending pairing expired", "run ostio pair again")
	}
	jp.decided = true
	switch remoteState {
	case "committed":
		if jp.committed {
			v := jp.view(h.now())
			ps.mu.Unlock()
			return v, nil
		}
		copyJP := *jp
		ps.mu.Unlock()
		if e := h.commitJoiner(&copyJP); e != nil {
			return PairView{}, e
		}
		ps.mu.Lock()
		if cur, ok := ps.joiners[id]; ok {
			cur.committed = true
			cur.bobKey, cur.bobSession = "", ""
			v := cur.view(h.now())
			ps.mu.Unlock()
			return v, nil
		}
		ps.mu.Unlock()
		copyJP.committed = true
		return copyJP.view(h.now()), nil

	case "refused":
		jp.refused = true
		jp.bobKey, jp.bobSession = "", ""
		v := jp.view(h.now())
		ps.mu.Unlock()
		return v, nil

	default:
		v := jp.view(h.now())
		ps.mu.Unlock()
		return v, nil
	}
}

func (h *Hub) commitJoiner(jp *joinerPair) *errs.Error {
	perHourVal := jp.role.PerHour
	if perHourVal == 0 {
		perHourVal = ostiofile.DefaultPerHour
	}
	c := Connection{
		Name:        jp.localName,
		Project:     jp.projectID,
		Role:        jp.role.Name,
		KeyHash:     jp.aliceKeyHash,
		SessionHash: jp.aliceSessionHash,
		HubKey:      jp.aliceHubKey,
		Allowed:     slices.Clone(jp.role.Allow),
		PerHour:     perHourVal,
		Since:       h.now(),
	}
	if jp.mode == ostiofile.ModeDirect {
		c.Address = jp.origin
	}
	if e := h.book.AddProjectConnection(c); e != nil {
		return e
	}
	r := peers.Reach{
		Name:       jp.localName,
		Project:    jp.projectID,
		Key:        jp.bobKey,
		SessionKey: jp.bobSession,
		HubKey:     jp.aliceHubKey,
	}
	if jp.mode == ostiofile.ModeRelay {
		r.Relay = jp.origin
	} else {
		r.URL = jp.origin
	}
	if err := peers.Put(h.dir, r); err != nil {
		_ = h.book.RemoveProject(jp.projectID, jp.localName)
		return asError(err)
	}
	h.refreshAutoExpose()
	h.wakeMeet()
	return nil
}

// UnpairProject revokes a teammate's access for the active Ostiofile project, removing both inbound
// hub.json and outbound reach.json records scoped to the active project_id.
func (h *Hub) UnpairProject(name string) *errs.Error {
	pid := h.activeProjectID()
	if pid == "" {
		return errs.New("no_active_project", "no Ostiofile project is active on this hub", "run ostio up in the project folder first")
	}
	if e := CheckName(name); e != nil {
		return e
	}
	if e := h.book.RemoveProject(pid, name); e != nil {
		return e
	}
	if err := peers.DropProject(h.dir, pid, name); err != nil {
		return asError(err)
	}
	h.refreshAutoExpose()
	h.wakeMeet()
	return nil
}

func (h *Hub) sendPairSealed(ctx context.Context, mode, origin, peerHubKey, route string, body []byte) (sealedReply, bool, error) {
	if mode == ostiofile.ModeRelay {
		return h.toSealedViaRelay(ctx, origin, route, peerHubKey, seal.Head{}, body)
	}
	return h.toSealed(ctx, a2a.NoRedirect, origin, route, peerHubKey, seal.Head{}, body, connectBody)
}

func pairUnsealedErr(rep sealedReply) *errs.Error {
	if rep.Status == http.StatusServiceUnavailable {
		return errs.New("peer_offline", "teammate's hub is offline on the relay", "ask your teammate to keep ostio up running while pairing")
	}
	return errs.New("not_sealed", "could not reach teammate's hub over sealed transport", "verify both machines are running ostio up with the same relay")
}

func pairWireErr(rep sealedReply) *errs.Error {
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rep.Body, &body)
	switch body.Error.Code {
	case "bad_invite":
		return errs.New("bad_invite", "this pairing code is invalid, expired, or already used", "ask your teammate to generate a fresh code with ostio pair")
	case "project_mismatch":
		return errs.New("project_mismatch", "the pairing code is for a different project name", "make sure both machines are running ostio up in the same repository")
	case "no_active_project":
		return errs.New("no_active_project", "teammate does not have this project mounted", "ask your teammate to run ostio up first")
	case "too_many_requests":
		return errs.New("too_many_requests", "too many pairing attempts", "wait a moment and try again")
	default:
		code := body.Error.Code
		if code == "" {
			code = "pair_failed"
		}
		return errs.New(code, "pairing request was rejected ("+code+")", "generate a new pairing code and try again")
	}
}
