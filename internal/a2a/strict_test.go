package a2a

import (
	"strconv"
	"strings"
	"testing"
	"time"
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
