package seal

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

const route = "/sessions"

func newKey(t testing.TB) *Key {
	t.Helper()
	k, err := LoadKey(filepath.Join(t.TempDir(), "hub_key.json"))
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func request(t testing.TB, k *Key, body []byte) (data, answerKey []byte) {
	t.Helper()
	data, answerKey, err := Request(k.Public(), route, Head{Key: "secret-key", Time: 1766750000, Version: "1.0", Extensions: "x"}, body)
	if err != nil {
		t.Fatal(err)
	}
	return data, answerKey
}

// open is the whole of a request.
func open(k *Key, route string, data []byte) (*Opened, []byte, error) {
	r := bytes.NewReader(data)
	o, err := k.Open(route, r)
	if err != nil {
		return nil, nil, err
	}
	body, err := o.Body(r, 1<<20)
	return o, body, err
}

func TestRoundTrip(t *testing.T) {
	t.Parallel()
	k := newKey(t)
	for _, body := range [][]byte{{}, []byte(`{"a":1}`), bytes.Repeat([]byte("x"), 1<<20)} {
		data, answerKey := request(t, k, body)
		if len(body) > 0 && bytes.Contains(data, body[:min(len(body), 7)]) || bytes.Contains(data, []byte("secret-key")) {
			t.Fatal("the text can be read")
		}
		o, got, err := open(k, route, data)
		if err != nil || !bytes.Equal(got, body) || o.Head != (Head{"secret-key", 1766750000, "1.0", "x"}) || !bytes.Equal(o.AnswerKey, answerKey) {
			t.Fatal(len(body), err)
		}
		plain, err := OpenAnswer(answerKey, Answer(o.AnswerKey, []byte("yes")))
		if err != nil || string(plain) != "yes" {
			t.Fatal(string(plain), err)
		}
	}
	a, _ := request(t, k, nil)
	b, _ := request(t, k, nil)
	x, _, _ := open(k, route, a)
	y, _, _ := open(k, route, b)
	if x.ID == y.ID || x.ID == "" {
		t.Error("two requests have one id")
	}
}

func TestChangedByte(t *testing.T) {
	t.Parallel()
	k := newKey(t)
	data, answerKey := request(t, k, []byte("body"))
	for i := range data {
		bad := bytes.Clone(data)
		bad[i] ^= 1
		if _, _, err := open(k, route, bad); err == nil {
			t.Errorf("byte %d of a request can be changed", i)
		}
		if _, _, err := open(k, route, data[:i]); err == nil {
			t.Errorf("a request can be cut at %d", i)
		}
	}
	if _, _, err := open(k, route, append(bytes.Clone(data), 0)); err == nil {
		t.Error("a request can be made longer")
	}
	answer := Answer(answerKey, []byte("yes"))
	for i := range answer {
		bad := bytes.Clone(answer)
		bad[i] ^= 1
		if _, err := OpenAnswer(answerKey, bad); err == nil {
			t.Errorf("byte %d of an answer can be changed", i)
		}
		if _, err := OpenAnswer(answerKey, answer[:i]); err == nil {
			t.Errorf("an answer can be cut at %d", i)
		}
	}
}

func TestOtherRouteHubAndBody(t *testing.T) {
	t.Parallel()
	k, other := newKey(t), newKey(t)
	one, oneKey := request(t, k, []byte("one!"))
	two, twoKey := request(t, k, []byte("two!"))
	if _, _, err := open(k, "/connect", one); !errors.Is(err, ErrNotSealed) {
		t.Error("another route:", err)
	}
	if _, _, err := open(other, route, one); !errors.Is(err, ErrNotSealed) {
		t.Error("another hub:", err)
	}
	if _, err := OpenAnswer(twoKey, Answer(oneKey, []byte("yes"))); err == nil {
		t.Error("the answer to another request opens")
	}
	tail := len("one!") + 16
	mixed := append(bytes.Clone(one[:len(one)-tail]), two[len(two)-tail:]...)
	if _, _, err := open(k, route, mixed); err == nil {
		t.Error("the body of another request opens")
	}
}

// stop fails the test when it is read.
type stop struct{ t *testing.T }

func (s stop) Read([]byte) (int, error) {
	s.t.Error("read past the head")
	return 0, io.EOF
}

func TestOpenReadsOnlyTheHead(t *testing.T) {
	t.Parallel()
	k := newKey(t)
	data, _ := request(t, k, []byte("body"))
	head := data[:len(data)-len("body")-16]
	if o, err := k.Open(route, io.MultiReader(bytes.NewReader(head), stop{t})); err != nil || o.Head.Key != "secret-key" {
		t.Fatal(err)
	}
	// 1 version, 32 enc, then the length of the head
	long := append(bytes.Clone(data[:33]), 0x04, 0x11) // 1041
	if _, err := k.Open(route, io.MultiReader(bytes.NewReader(long), stop{t})); !errors.Is(err, ErrNotSealed) {
		t.Error("a long head:", err)
	}
	if _, _, err := Request(k.Public(), route, Head{Extensions: string(bytes.Repeat([]byte("x"), 1100))}, nil); err == nil {
		t.Error("a head that nobody would open is sealed")
	}
}

func TestTooLarge(t *testing.T) {
	t.Parallel()
	k := newKey(t)
	data, _ := request(t, k, []byte("12345"))
	for most, want := range map[int64]error{5: nil, 4: ErrTooLarge} {
		r := bytes.NewReader(data)
		o, err := k.Open(route, r)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := o.Body(r, most); !errors.Is(err, want) {
			t.Error(most, err)
		}
	}
}

func TestAnswerNonce(t *testing.T) {
	t.Parallel()
	_, key := request(t, newKey(t), nil)
	if bytes.Equal(Answer(key, []byte("a"))[:12], Answer(key, []byte("a"))[:12]) {
		t.Error("two answers have one nonce")
	}
}

func TestLoadKey(t *testing.T) {
	t.Parallel()
	path := filepath.Join(t.TempDir(), "hub_key.json")
	one, err := LoadKey(path)
	if err != nil || len(one.Public()) != 43 || !ValidPublic(one.Public()) {
		t.Fatal(err)
	}
	if two, err := LoadKey(path); err != nil || two.Public() != one.Public() {
		t.Fatal("another key after a restart", err)
	}
	for _, bad := range []string{"", "{", "{}", `{"private":"AAAA"}`, "null"} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := LoadKey(path); err == nil {
			t.Errorf("%q is taken as a key", bad)
		}
		if now, _ := os.ReadFile(path); string(now) != bad {
			t.Errorf("%q was written over", bad)
		}
	}
	for _, bad := range []string{"", "short", one.Public() + "A", one.Public()[:42] + "=", one.Public()[:42] + "."} {
		if ValidPublic(bad) {
			t.Errorf("%q is a key", bad)
		}
	}
	// a point that gives the same secret to everybody
	if _, _, err := Request("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA", route, Head{}, nil); err == nil {
		t.Error("sealed to a key that hides nothing")
	}
}

func FuzzOpen(f *testing.F) {
	k := newKey(f)
	data, answerKey := request(f, k, []byte("body"))
	f.Add(data)
	f.Add(data[:40])
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, b []byte) {
		if _, _, err := open(k, route, b); err == nil && !bytes.Equal(b, data) {
			t.Error("something else opens")
		}
		_, _ = OpenAnswer(answerKey, b)
	})
}
