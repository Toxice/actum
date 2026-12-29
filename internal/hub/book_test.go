package hub

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

type clock struct{ t time.Time }

func (c *clock) now() time.Time       { return c.t }
func (c *clock) pass(d time.Duration) { c.t = c.t.Add(d) }
func fingerprint(key string) string   { h := sha256.Sum256([]byte(key)); return hex.EncodeToString(h[:]) }
func code(e *errs.Error) (code string) {
	if e != nil {
		code = e.Code
	}
	return
}

func newBook(t *testing.T) (*Book, *clock, string) {
	t.Helper()
	c, dir := &clock{time.Date(2026, 12, 24, 12, 0, 0, 0, time.UTC)}, filepath.Join(t.TempDir(), "hub")
	b, err := OpenBook(dir, c.now)
	if err != nil {
		t.Fatal(err)
	}
	return b, c, dir
}

func invited(t *testing.T, b *Book, name string) string {
	t.Helper()
	c, e := b.Invite(name)
	if e != nil {
		t.Fatal(e)
	}
	return c
}

// connect runs invite, ask and confirm; the other side's key is "key-"+name.
func connect(t *testing.T, b *Book, name string, perHour int) {
	t.Helper()
	id, _, e := filed(b, invited(t, b, name), "Dana", "", fingerprint("key-"+name), "")
	if e == nil {
		_, e = b.Confirm(id, []string{"cook/plan"}, perHour)
	}
	if e != nil {
		t.Fatal(e)
	}
}

func TestFullPath(t *testing.T) {
	t.Parallel()
	b, _, _ := newBook(t)
	back := strings.Repeat("b", 43)
	id, wait, e := filed(b, invited(t, b, "dana"), "Dana C.", "https://Dana.example.com:8443/", fingerprint("k"), back)
	if e != nil {
		t.Fatal(e)
	}
	if s, ok := b.Status(id, wait); !ok || s != "waiting" {
		t.Fatalf("status %q %v", s, ok)
	}
	for _, bad := range [][2]string{{id, "wrong"}, {id, ""}, {"wrong", wait}} {
		if s, ok := b.Status(bad[0], bad[1]); ok || s != "" {
			t.Fatalf("status of %v: %q %v", bad, s, ok)
		}
	}
	if _, ok := b.Who("k"); ok {
		t.Fatal("known before confirm")
	}
	_, reqs, _ := b.Snapshot()
	if len(reqs) != 1 || reqs[0].WaitHash != "" || reqs[0].BackInvite != back || reqs[0].Name != "dana" || reqs[0].SaidName != "Dana C." {
		t.Fatalf("requests %+v", reqs)
	}
	given := []string{"cook/plan", "cook/buy", "cook/plan"}
	c, e := b.Confirm(id, given, 0)
	if e != nil {
		t.Fatal(e)
	}
	if c.PerHour != 60 || !slices.Equal(c.Allowed, []string{"cook/buy", "cook/plan"}) || c.Address != "https://Dana.example.com:8443" || c.Other || given[0] != "cook/plan" {
		t.Fatalf("connection %+v, given %v", c, given)
	}
	if s, ok := b.Status(id, wait); !ok || s != "confirmed" {
		t.Fatalf("status %q %v", s, ok)
	}
	c.Allowed[0] = "x/y"
	w, ok := b.Who("k")
	if !ok || w.Name != "dana" || w.Allowed[0] != "cook/buy" {
		t.Fatalf("who %+v %v", w, ok)
	}
	w.Allowed[0] = "x/y"
	conns, reqs, _ := b.Snapshot()
	conns[0].Allowed[1] = "x/y"
	if w, _ := b.Who("k"); !slices.Equal(w.Allowed, []string{"cook/buy", "cook/plan"}) {
		t.Fatalf("a caller changed the book: %v", w.Allowed)
	}
	if reqs[0].BackInvite != "" {
		t.Fatal("back invite kept after confirm")
	}
	for _, k := range []string{"", "K", fingerprint("k")} {
		if _, ok := b.Who(k); ok {
			t.Fatalf("Who(%q)", k)
		}
	}
}

func TestBadInvite(t *testing.T) {
	t.Parallel()
	b, c, _ := newBook(t)
	ask := func(code, key string) *errs.Error {
		_, _, e := filed(b, code, "x", "", fingerprint(key), "")
		return e
	}
	used, old := invited(t, b, "used"), invited(t, b, "old")
	if e := ask(used, "1"); e != nil {
		t.Fatal(e)
	}
	replaced := invited(t, b, "again")
	latest := invited(t, b, "again")
	c.pass(24*time.Hour + time.Second)
	want := ask("made-up", "2")
	if code(want) != "bad_invite" {
		t.Fatal(want)
	}
	for _, s := range []string{used, old, replaced, latest, ""} {
		if e := ask(s, "3"); e == nil || *e != *want {
			t.Fatalf("%q: %v, want %v", s, e, want)
		}
	}
}

func TestAskForm(t *testing.T) {
	t.Parallel()
	b, _, _ := newBook(t)
	connect(t, b, "first", 0)
	c := invited(t, b, "dana")
	good := fingerprint("k")
	bad := []struct{ said, address, hash, back string }{
		{strings.Repeat("ד", 101), "", good, ""},
		{"a\x1b[2J", "", good, ""},
		{"a\u202eb", "", good, ""},
		{"a\xff", "", good, ""},
		{"a", "https://e.com/" + strings.Repeat("a", 300), good, ""},
		{"a", "https://" + strings.Repeat("a", 300), good, ""},
		{"a", "http://example.com", good, ""},
		{"a", "http://10.0.0.1:7718", good, ""},
		{"a", "ftp://example.com", good, ""},
		{"a", "example.com", good, ""},
		{"a", "https://", good, ""},
		{"a", "https://:443", good, ""},
		{"a", "https://u:p@example.com", good, ""},
		{"a", "https://example.com/x", good, ""},
		{"a", "https://example.com//", good, ""},
		{"a", "https://example.com?q=1", good, ""},
		{"a", "https://example.com?", good, ""},
		{"a", "https://example.com#f", good, ""},
		{"a", "https://example.com#", good, ""},
		{"a", "https://example.com:", good, ""},
		{"a", "https://example.com:99999", good, ""},
		{"a", "https://exa\"mple.com", good, ""},
		{"a", "", "", ""},
		{"a", "", good[:63], ""},
		{"a", "", strings.ToUpper(good), ""},
		{"a", "", strings.Repeat("g", 64), ""},
		{"a", "", good, "short"},
		{"a", "", good, strings.Repeat("!", 43)},
		{"a", "", fingerprint("key-first"), ""},
	}
	for _, x := range bad {
		if _, _, e := filed(b, c, x.said, x.address, x.hash, x.back); code(e) != "validation_error" {
			t.Fatalf("%q %q %q %q: %v", x.said, x.address, x.hash, x.back, e)
		}
	}
	// none of those used the invite up
	if _, _, e := filed(b, c, strings.Repeat("ד", 100), "http://127.0.0.1:7718/", good, ""); e != nil {
		t.Fatal(e)
	}
	if _, _, e := filed(b, invited(t, b, "eli"), "", "", good, ""); code(e) != "validation_error" {
		t.Fatal("the key of a waiting request was taken again", e)
	}
	for i, a := range []string{"http://localhost", "http://[::1]:80", "https://a-b.example.com"} {
		if _, _, e := filed(b, invited(t, b, "n"+string(rune('a'+i))), "", a, fingerprint(a), ""); e != nil {
			t.Fatal(a, e)
		}
	}
}

func TestNames(t *testing.T) {
	t.Parallel()
	b, _, _ := newBook(t)
	for n, example := range map[string]string{"Dana Cohen": "dana_cohen", "דנה": "dana_cohen", "local": "dana_cohen", "outside": "dana_cohen", "": "dana_cohen",
		strings.Repeat("a", 41): "dana_cohen", "1a": "dana_cohen", "dana_": "example dana", "a__b": "example a_b", "Eli  Levi!": "eli_levi"} {
		_, e := b.Invite(n)
		_, o := b.AddOther(n)
		if code(e) != "bad_name" || code(o) != "bad_name" || !strings.HasSuffix(e.Fix, example) {
			t.Fatalf("%q: %v %v", n, e, o)
		}
	}
	if e := CheckName(strings.Repeat("a", 40)); e != nil {
		t.Fatal(e)
	}
	connect(t, b, "dana", 0)
	if _, _, e := filed(b, invited(t, b, "eli"), "", "", fingerprint("e"), ""); e != nil {
		t.Fatal(e)
	}
	for _, n := range []string{"dana", "eli"} {
		_, e := b.Invite(n)
		_, o := b.AddOther(n)
		if code(e) != "duplicate_name" || code(o) != "duplicate_name" {
			t.Fatalf("%q: %v %v", n, e, o)
		}
	}
	// a name taken by AddOther ends its unused invite, or two connections would share it
	c := invited(t, b, "bot")
	key, e := b.AddOther("bot")
	if e != nil {
		t.Fatal(e)
	}
	if w, ok := b.Who(key); !ok || !w.Other || w.PerHour != 60 || len(w.Allowed) != 0 {
		t.Fatalf("%+v %v", w, ok)
	}
	if _, _, e := filed(b, c, "", "", fingerprint("b"), ""); code(e) != "bad_invite" {
		t.Fatal(e)
	}
}

func TestConfirmRefuseUpdateRemove(t *testing.T) {
	t.Parallel()
	b, _, _ := newBook(t)
	id, wait, e := filed(b, invited(t, b, "dana"), "", "", fingerprint("k"), strings.Repeat("b", 43))
	if e != nil {
		t.Fatal(e)
	}
	for _, a := range []string{"cook", "cook/plan/x", "Cook/plan", "cook/"} {
		if _, e := b.Confirm(id, []string{a}, 0); code(e) != "validation_error" {
			t.Fatal(a, e)
		}
	}
	for _, n := range []int{-1, 10001} {
		if _, e := b.Confirm(id, nil, n); code(e) != "validation_error" {
			t.Fatal(n, e)
		}
	}
	if e := b.Refuse(id); e != nil {
		t.Fatal(e)
	}
	if s, ok := b.Status(id, wait); !ok || s != "refused" {
		t.Fatal(s, ok)
	}
	_, reqs, _ := b.Snapshot()
	if reqs[0].BackInvite != "" {
		t.Fatal("back invite kept after refuse")
	}
	_, c := b.Confirm(id, nil, 0)
	if code(c) != "not_found" || code(b.Refuse(id)) != "not_found" || code(b.Refuse("no")) != "not_found" {
		t.Fatal("acted on a request that is not waiting", c)
	}

	connect(t, b, "eli", 10000)
	paused, resumed, zero, five := true, false, 0, 5
	allowed := []string{"b/y", "a/x"}
	if code(b.Update("eli", &allowed, &zero, &paused)) != "validation_error" {
		t.Fatal("a limit of 0")
	}
	if _, ok := b.Who("key-eli"); !ok {
		t.Fatal("a refused update took effect")
	}
	if e := b.Update("eli", &allowed, &five, &paused); e != nil {
		t.Fatal(e)
	}
	if _, ok := b.Who("key-eli"); ok {
		t.Fatal("known while paused")
	}
	if _, _, ok := b.Take("eli"); ok {
		t.Fatal("took while paused")
	}
	if e := b.Update("eli", nil, nil, &resumed); e != nil {
		t.Fatal(e)
	}
	if w, ok := b.Who("key-eli"); !ok || w.PerHour != 5 || !slices.Equal(w.Allowed, []string{"a/x", "b/y"}) {
		t.Fatalf("%+v %v", w, ok)
	}
	if e := b.Remove("eli"); e != nil {
		t.Fatal(e)
	}
	if _, ok := b.Who("key-eli"); ok {
		t.Fatal("known after remove")
	}
	if _, _, ok := b.Take("eli"); ok || code(b.Remove("eli")) != "not_found" || code(b.Update("eli", nil, nil, &paused)) != "not_found" {
		t.Fatal("a removed connection is still there")
	}
}

func TestTake(t *testing.T) {
	t.Parallel()
	b, c, _ := newBook(t)
	connect(t, b, "dana", 0)
	for i := range 60 {
		if left, _, ok := b.Take("dana"); !ok || left != 59-i {
			t.Fatal(i, left, ok)
		}
		c.pass(time.Second)
	}
	if left, retry, ok := b.Take("dana"); ok || left != 0 || retry != time.Hour-60*time.Second {
		t.Fatal(left, retry, ok)
	}
	if _, _, used := b.Snapshot(); used["dana"] != 60 {
		t.Fatal(used)
	}
	// a lowered limit waits until enough calls have left the hour
	two := 2
	if e := b.Update("dana", nil, &two, nil); e != nil {
		t.Fatal(e)
	}
	if _, retry, ok := b.Take("dana"); ok || retry != time.Hour-2*time.Second {
		t.Fatal(retry, ok)
	}
	c.pass(time.Hour)
	if _, _, used := b.Snapshot(); used["dana"] != 0 {
		t.Fatal(used)
	}
	if left, _, ok := b.Take("dana"); !ok || left != 1 {
		t.Fatal(left, ok)
	}
	if _, _, ok := b.Take("nobody"); ok {
		t.Fatal("unknown name")
	}
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() { b.Take("dana"); b.Snapshot(); b.Who("key-dana") })
	}
	wg.Wait()
	if _, _, used := b.Snapshot(); used["dana"] != 2 {
		t.Fatal(used)
	}
}

func TestForgetAndSevenDays(t *testing.T) {
	t.Parallel()
	b, c, _ := newBook(t)
	connect(t, b, "dana", 0)
	all := []string{"cook/buy", "cook/plan", "cooker/plan", "shop/plan"}
	if e := b.Update("dana", &all, nil, nil); e != nil {
		t.Fatal(e)
	}
	if e := b.Forget("cook", []string{"buy"}); e != nil {
		t.Fatal(e)
	}
	if w, _ := b.Who("key-dana"); !slices.Equal(w.Allowed, []string{"cook/buy", "cooker/plan", "shop/plan"}) {
		t.Fatal(w.Allowed)
	}
	id, wait, e := filed(b, invited(t, b, "eli"), "", "", fingerprint("e"), "")
	if e != nil {
		t.Fatal(e)
	}
	c.pass(7*24*time.Hour + time.Second)
	if _, ok := b.Status(id, wait); ok {
		t.Fatal("status after 7 days")
	}
	if _, reqs, _ := b.Snapshot(); len(reqs) != 0 {
		t.Fatal(reqs)
	}
	if _, e := b.Confirm(id, nil, 0); code(e) != "not_found" {
		t.Fatal(e)
	}
	invited(t, b, "eli")
}

func TestStored(t *testing.T) {
	t.Parallel()
	b, c, dir := newBook(t)
	other, e := b.AddOther("bot")
	if e != nil {
		t.Fatal(e)
	}
	unused := invited(t, b, "later")
	spent, back := invited(t, b, "dana"), strings.Repeat("b", 43)
	id, wait, e := filed(b, spent, "Dana", "https://d.example.com", fingerprint("k"), back)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "hub.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{other, unused, spent, wait} {
		if strings.Contains(string(data), secret) {
			t.Fatalf("readable in hub.json: %s", data)
		}
	}
	for _, field := range []string{`"key_hash"`, `"wait_hash"`, `"said_name"`, `"back_invite"`, `"per_hour"`, `"code_hash"`} {
		if !strings.Contains(string(data), field) {
			t.Fatalf("no %s in %s", field, data)
		}
	}
	b, err = OpenBook(dir, c.now)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := b.Who(other); !ok {
		t.Fatal("key lost")
	}
	if s, ok := b.Status(id, wait); !ok || s != "waiting" {
		t.Fatal(s, ok)
	}
	conns, reqs, _ := b.Snapshot()
	if len(conns) != 1 || !conns[0].Since.Equal(c.t) || len(reqs) != 1 || reqs[0].BackInvite != back {
		t.Fatalf("%+v %+v", conns, reqs)
	}
	if _, _, e := filed(b, unused, "", "", fingerprint("l"), ""); e != nil {
		t.Fatal(e)
	}

	// a change that cannot be saved does not happen
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	paused := true
	_, ce := b.Confirm(id, nil, 0)
	if code(ce) != "internal_error" || code(b.Update("bot", nil, nil, &paused)) != "internal_error" || code(b.Remove("bot")) != "internal_error" {
		t.Fatal("saved onto a folder", ce)
	}
	if _, ok := b.Who(other); !ok {
		t.Fatal("unsaved change took effect")
	}
	if _, ok := b.Who("k"); ok {
		t.Fatal("unsaved confirm took effect")
	}
}

func TestDamaged(t *testing.T) {
	t.Parallel()
	for _, s := range []string{"", "{", "null", "[]"} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "hub.json"), []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := OpenBook(dir, time.Now); err == nil {
			t.Fatalf("%q opened", s)
		}
	}
}
