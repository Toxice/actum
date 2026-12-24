package desk

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// unquote reads an Exec value back as the Desktop Entry rules say: first the string escapes, then the quoting.
func unquote(t *testing.T, value string) (out []string) {
	t.Helper()
	s := strings.ReplaceAll(value, `\\`, `\`)
	for s != "" {
		if s[0] != '"' {
			t.Fatal("not quoted:", value)
		}
		var arg strings.Builder
		i := 1
		for ; s[i] != '"'; i++ {
			switch {
			case s[i] == '\\':
				i++
			case s[i] == '$' || s[i] == '`':
				t.Fatal("not escaped:", value)
			case s[i] == '%':
				if i++; s[i] != '%' {
					t.Fatal("a field code:", value)
				}
			}
			arg.WriteByte(s[i])
		}
		out = append(out, arg.String())
		s = strings.TrimPrefix(s[i+1:], " ")
	}
	return out
}

func entry(t *testing.T, path string) map[string]string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	info, _ := os.Stat(path)
	if info.Mode()&0o100 == 0 || !strings.HasPrefix(string(data), "[Desktop Entry]\n") {
		t.Fatal(path, info.Mode(), string(data))
	}
	out := map[string]string{}
	for _, line := range strings.Split(string(data), "\n") {
		k, v, _ := strings.Cut(line, "=")
		out[k] = v
	}
	return out
}

func TestDesktopFiles(t *testing.T) {
	f, o := rig(t)
	o.Files = append(o.Files, o.Files[0]+` "q" \n`)
	o.Desktop, o.AtLogin = true, true
	install(t, o)
	for folder, args := range map[string][]string{
		f.Menu:    append([]string{o.Exe, "hub"}, o.Files...),
		f.Desktop: append([]string{o.Exe, "hub"}, o.Files...),
		f.Login:   append([]string{o.Exe, "hub", "--no-browser"}, o.Files...),
	} {
		got := entry(t, filepath.Join(folder, "actumhub.desktop"))
		if have := unquote(t, got["Exec"]); strings.Join(have, "|") != strings.Join(args, "|") {
			t.Errorf("%s: %q want %q", folder, have, args)
		}
		if got["Terminal"] != "true" || got["Type"] != "Application" || got["Name"] != "ActumHub" || got["Path"] != f.Home ||
			got["Icon"] != filepath.Join(f.Icons, "actumhub.svg") {
			t.Error(folder, got)
		}
	}
}

func TestLinuxFolders(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("XDG_CONFIG_HOME", "relative") // the rules say to ignore it
	f, err := system()
	if err != nil {
		t.Fatal(err)
	}
	want := Folders{Home: home, Menu: home + "/.local/share/applications", Login: home + "/.config/autostart", Icons: home + "/.local/share/icons"}
	if f != want {
		t.Fatalf("no desktop yet: %+v", f)
	}
	mk := func(p string) {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mk(home + "/Desktop")
	if f, _ = system(); f.Desktop != home+"/Desktop" {
		t.Fatal(f.Desktop)
	}
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("XDG_DATA_HOME", home+"/data")
	mk(home + "/desk top")
	for line, desktop := range map[string]string{
		`XDG_DESKTOP_DIR="$HOME/desk top"`: home + "/desk top",
		`XDG_DESKTOP_DIR="$HOME/"`:         "", // turned off
	} {
		if err := os.WriteFile(config+"/user-dirs.dirs", []byte("# a comment\n"+line+"\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		f, err = system()
		if err != nil || f.Desktop != desktop || f.Menu != home+"/data/applications" || f.Login != config+"/autostart" {
			t.Fatal(line, f, err)
		}
	}
}

func TestNoDesktopFolder(t *testing.T) {
	f, o := rig(t)
	f.Desktop = ""
	Find = func() (Folders, error) { return f, nil } // rig's cleanup puts the real one back
	o.Desktop = true
	if _, err := Install(o); err == nil || Installed() {
		t.Fatal(err)
	}
}
