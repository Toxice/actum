package desk

import (
	"os"
	"path/filepath"
	"strings"
)

const fileName = "actumhub.desktop"

// system follows the XDG rules, which ignore a relative path.
func system() (f Folders, err error) {
	if f.Home, err = os.UserHomeDir(); err != nil {
		return f, err
	}
	xdg := func(name, fallback string) string {
		if p := os.Getenv(name); filepath.IsAbs(p) {
			return p
		}
		return filepath.Join(f.Home, fallback)
	}
	data, config := xdg("XDG_DATA_HOME", ".local/share"), xdg("XDG_CONFIG_HOME", ".config")
	f.Menu, f.Icons, f.Login = filepath.Join(data, "applications"), filepath.Join(data, "icons"), filepath.Join(config, "autostart")
	desk := filepath.Join(f.Home, "Desktop")
	list, _ := os.ReadFile(filepath.Join(config, "user-dirs.dirs")) // without it the usual name
	for _, line := range strings.Split(string(list), "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "XDG_DESKTOP_DIR="); ok {
			v = strings.Trim(v, `"`)
			if rest, ok := strings.CutPrefix(v, "$HOME"); ok {
				v = f.Home + rest
			}
			if filepath.IsAbs(v) {
				desk = filepath.Clean(v)
			}
		}
	}
	// the home folder itself means the desktop is turned off
	if info, err := os.Stat(desk); err == nil && info.IsDir() && desk != filepath.Clean(f.Home) {
		f.Desktop = desk
	}
	return f, nil
}

// value escapes a string value of a desktop file.
func value(s string) string { return strings.ReplaceAll(s, `\`, `\\`) }

var quoted = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "`", "\\`", "$", `\$`, "%", "%%")

// command is an Exec value: each argument quoted, then escaped as any string value is.
func command(args []string) string {
	out := make([]string, len(args))
	for i, a := range args {
		out[i] = `"` + quoted.Replace(a) + `"`
	}
	return value(strings.Join(out, " "))
}

func items(f Folders) []item {
	picturePath := filepath.Join(f.Icons, "actumhub.svg")
	one := func(folder string, kind int) item {
		path := filepath.Join(folder, fileName)
		return item{path: path, kind: kind, write: func(o Options) error {
			args := []string{o.Exe, "hub"}
			if kind == login {
				args = append(args, "--no-browser")
			}
			// a terminal, so that the user can stop the hub; executable, as a desktop asks of its icons
			return os.WriteFile(path, []byte("[Desktop Entry]\nType=Application\nName=ActumHub\nComment=Your agents and their control page\n"+
				"Exec="+command(append(args, o.Files...))+"\nPath="+value(f.Home)+"\nIcon="+value(picturePath)+"\nTerminal=true\n"), 0o755)
		}}
	}
	out := []item{one(f.Menu, menu), {path: picturePath, kind: menu, write: func(Options) error { return os.WriteFile(picturePath, picture, 0o644) }}}
	if f.Desktop != "" {
		out = append(out, one(f.Desktop, desktop))
	}
	return append(out, one(f.Login, login))
}

func tidy(Folders) {}
