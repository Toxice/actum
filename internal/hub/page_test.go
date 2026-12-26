package hub

import (
	"encoding/json"
	"image/png"
	"io/fs"
	"path"
	"regexp"
	"strings"
	"testing"
)

func pageText(t *testing.T, name string) string {
	t.Helper()
	data, err := page.ReadFile("page/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func pageNames(t *testing.T) []string {
	t.Helper()
	files, err := fs.ReadDir(page, "page")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		out = append(out, f.Name())
	}
	return out
}

func TestPageIsSafe(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"hub.js", "sw.js"} {
		if found := regexp.MustCompile(`innerHTML|outerHTML|insertAdjacentHTML|document\.write|\beval\b|\bFunction\(`).FindString(pageText(t, name)); found != "" {
			t.Errorf("%s holds %s", name, found)
		}
	}
	inline := regexp.MustCompile(`(?i)<style|\sstyle\s*=|\son[a-z]+\s*=|data:|javascript:`)
	script := regexp.MustCompile(`(?i)<script[^>]*>`)
	other := regexp.MustCompile(`(?i)https?://[^"' )]*|(src|href|action)\s*=\s*["']?//|url\(|@import`)
	for _, name := range pageNames(t) {
		if path.Ext(name) == ".png" {
			continue
		}
		text := pageText(t, name)
		if path.Ext(name) == ".html" {
			if found := inline.FindString(text); found != "" {
				t.Errorf("%s holds %q", name, found)
			}
			for _, tag := range script.FindAllString(text, -1) {
				if !strings.Contains(tag, "src=") {
					t.Errorf("%s has an inline script", name)
				}
			}
		}
		for _, found := range other.FindAllString(text, -1) {
			if found != "http://www.w3.org/2000/svg" { // the name of SVG, never loaded
				t.Errorf("%s loads %q", name, found)
			}
		}
	}
}

func TestManifest(t *testing.T) {
	t.Parallel()
	var m struct {
		Name    string `json:"name"`
		Short   string `json:"short_name"`
		Start   string `json:"start_url"`
		Scope   string `json:"scope"`
		Display string `json:"display"`
		Icons   []struct{ Src, Sizes, Type string }
	}
	if err := json.Unmarshal([]byte(pageText(t, "manifest.webmanifest")), &m); err != nil {
		t.Fatal(err)
	}
	if m.Name != "ActumHub" || m.Short != "ActumHub" || m.Start != "/" || m.Scope != "/" || m.Display != "standalone" || len(m.Icons) != 2 {
		t.Fatalf("%+v", m)
	}
	for i, size := range []int{192, 512} {
		icon := m.Icons[i]
		c, err := png.DecodeConfig(strings.NewReader(pageText(t, icon.Src)))
		if err != nil || c.Width != size || c.Height != size || icon.Type != "image/png" {
			t.Error(icon, c.Width, c.Height, err)
		}
	}
}

func TestWorkerCachesOnlyOffline(t *testing.T) {
	t.Parallel()
	sw := pageText(t, "sw.js")
	if !strings.Contains(sw, `const FILES = ["offline.html"];`) || strings.Count(sw, "addAll(") != 1 || !strings.Contains(sw, "addAll(FILES") ||
		regexp.MustCompile(`\.(add|put)\(`).MatchString(sw) {
		t.Error("sw.js must keep exactly offline.html")
	}
}

func TestPageFiles(t *testing.T) {
	c := newControlRig(t)
	for _, name := range pageNames(t) {
		got := c.ask("GET", "/"+name, "", "X-Actum-Login", "", "Origin", "")
		want := pageTypes[path.Ext(name)]
		if want == "" || got.status != 200 || got.header.Get("Content-Type") != want || got.header.Get("Cache-Control") != "no-cache" {
			t.Error(name, got.status, got.header)
		}
	}
}

// every element hub.js looks up is in index.html: it asks by id only through $("...")
func TestPageIds(t *testing.T) {
	t.Parallel()
	js, html := pageText(t, "hub.js"), pageText(t, "index.html")
	ids := regexp.MustCompile(`\$\("([^"]*)"\)`).FindAllStringSubmatch(js, -1)
	if len(ids) == 0 || strings.Count(js, "getElementById") != 1 {
		t.Fatal("hub.js must look elements up with $")
	}
	for _, m := range ids {
		if !strings.Contains(html, ` id="`+m[1]+`"`) {
			t.Error("index.html has no id", m[1])
		}
	}
}

// the page says the same about a check code, a clock and an old connection as the terminal does
func TestPageShowsTheCheckCode(t *testing.T) {
	t.Parallel()
	js := pageText(t, "hub.js")
	for _, want := range []string{"Check code", "Confirm only if their screen shows the same code.", "No need to compare a code.", "on the phone.",
		"Connect again to talk between sessions: this connection is from an older ActumHub.", "Nothing is sent until that is fixed.", "clock_minutes", ".again", ".check"} {
		if !strings.Contains(js, want) {
			t.Errorf("hub.js lacks %q", want)
		}
	}
}
