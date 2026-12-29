package a2a

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/toxice/ostio-cli/internal/value"
)

// A body is judged before anything is counted against its sender, so its cost must grow with its size only.
func TestManyKeysAreQuick(t *testing.T) {
	var b strings.Builder
	b.WriteString(`{`)
	for i := 0; b.Len() < 1<<20-20; i++ {
		b.WriteString(`"` + strconv.FormatInt(int64(i), 36) + `":1,`)
	}
	keys := b.String() + `"z_":1}`
	for name, body := range map[string]string{"envelope": keys, "data": `{"data":` + keys + `}`} {
		start := time.Now()
		if !OneReading([]byte(body)) {
			t.Error(name)
		}
		OneContent(json.RawMessage(body), true)
		MessageFrom03(json.RawMessage(body), false)
		if _, err := value.Unmarshal([]byte(body)); err != nil {
			t.Error(name, err)
		}
		if took := time.Since(start); took > 5*time.Second { // it was 11 s; the race detector makes it a few times slower
			t.Error(name, took)
		}
	}
}

// Keys are one key where Go would read them as one: by Unicode's simple folding.
func TestOneReadingFolds(t *testing.T) {
	for body, want := range map[string]bool{
		`{"a":1,"A":2}`: false, "{\"k\":1,\"\u212a\":2}": false, "{\"s\":1,\"\u017f\":2}": false, "{\"\u03c3\":1,\"\u03c2\":2}": false,
		"{\"ta\u017fkId\":1}": false, "{\"\u212aind\":1}": false, `{"Method":1}`: false, `{"data":{"a":1,"A":2,"Text":3}}`: true,
		"{\"i\":1,\"\u0130\":2}": true, `{"a":1,"b":{"a":1},"text":"x"}`: true,
	} {
		if OneReading([]byte(body)) != want {
			t.Errorf("%s: want %v", body, want)
		}
	}
}

// flaky answers SendMessage with a working task, then each GetTask as the next of polls says: a status, "drop",
// "cut" (a broken answer), else the finished task.
func flaky(t *testing.T, retryAfter string, polls ...string) (url string, sent, asked *int) {
	var mu sync.Mutex
	sent, asked = new(int), new(int)
	var s *httptest.Server
	s = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			json.NewEncoder(w).Encode(map[string]any{"supportedInterfaces": []map[string]string{{"url": s.URL, "protocolBinding": "JSONRPC", "protocolVersion": "1.0"}}})
			return
		}
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		if strings.Contains(string(b), "SendMessage") {
			*sent++
			io.WriteString(w, `{"jsonrpc":"2.0","id":"1","result":`+work+`}`)
			return
		}
		how := "done"
		if *asked < len(polls) {
			how = polls[*asked]
		}
		*asked++
		switch how {
		case "done":
			io.WriteString(w, `{"jsonrpc":"2.0","id":"1","result":`+strings.TrimSuffix(strings.TrimPrefix(done, `{"task":`), `}`)+`}`)
		case "drop", "cut":
			conn, buf, _ := w.(http.Hijacker).Hijack()
			if how == "cut" {
				buf.WriteString("HTTP/1.1 200 OK\r\nContent-Length: 100\r\n\r\n{")
				buf.Flush()
			}
			conn.Close()
		default:
			status, _ := strconv.Atoi(how)
			w.Header().Set("Retry-After", retryAfter)
			w.WriteHeader(status)
		}
	}))
	t.Cleanup(s.Close)
	return s.URL, sent, asked
}

func shortPauses(t *testing.T, first, most time.Duration) {
	a, b := firstPoll, maxPoll
	firstPoll, maxPoll = first, most
	t.Cleanup(func() { firstPoll, maxPoll = a, b })
}

func askAt(ctx context.Context, url string) (any, error) {
	return Ask(ctx, noRedirect, Request{URL: url, Text: "hi", Allow: allow})
}

// Not parallel: it changes the pauses.
func TestPollingGoesOn(t *testing.T) {
	shortPauses(t, time.Millisecond, 5*time.Millisecond)
	for _, polls := range [][]string{
		{"429", "502", "503", "504"}, {"drop", "cut", "drop", "cut"},
		{"503", "503", "503", "503"}, // one more in a row would end it
	} {
		url, sent, asked := flaky(t, "3600", polls...)
		if v, err := askAt(t.Context(), url); err != nil || v != "done" || *sent != 1 || *asked != len(polls)+1 {
			t.Error(polls, v, err, *sent, *asked)
		}
	}
	for _, c := range []struct {
		polls []string
		asked int
	}{
		{[]string{"503", "503", "503", "503", "503"}, 5},
		{[]string{"drop", "cut", "429", "502", "504"}, 5},
		{[]string{"500"}, 1}, {[]string{"404"}, 1}, {[]string{"401"}, 1},
	} {
		url, sent, asked := flaky(t, "", c.polls...)
		if v, err := askAt(t.Context(), url); err == nil || *sent != 1 || *asked != c.asked {
			t.Error(c.polls, v, err, *sent, *asked)
		}
	}
	url, _, _ := flaky(t, "", "503", "503", "503", "503", "503")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Millisecond)
	defer cancel()
	if _, err := askAt(ctx, url); !errors.Is(err, context.DeadlineExceeded) {
		t.Error(err)
	}
}

// endsAt cancels the context right as the answer with that status is there.
type endsAt struct {
	status int
	cancel context.CancelFunc
}

func (d endsAt) Do(req *http.Request) (*http.Response, error) {
	resp, err := noRedirect.Do(req)
	if err == nil && resp.StatusCode == d.status {
		b, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		resp.Body = io.NopCloser(strings.NewReader(string(b)))
		d.cancel()
	}
	return resp, err
}

// Not parallel: it changes the pauses.
func TestPollingEndsWithTheContext(t *testing.T) {
	shortPauses(t, time.Millisecond, time.Millisecond)
	url, _, _ := flaky(t, "", "503")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	if _, err := Ask(ctx, endsAt{503, cancel}, Request{URL: url, Text: "hi", Allow: allow}); !errors.Is(err, context.Canceled) {
		t.Error(err)
	}
}

// Not parallel: it changes the pauses.
func TestPollingWaitsAsAsked(t *testing.T) {
	shortPauses(t, time.Millisecond, 1100*time.Millisecond)
	for _, after := range []string{"1", "99999999999999999999"} {
		url, _, _ := flaky(t, after, "429")
		start := time.Now()
		if _, err := askAt(t.Context(), url); err != nil {
			t.Fatal(err)
		}
		if took := time.Since(start); took < time.Second || took > 3*time.Second {
			t.Error(after, took)
		}
	}
}
