package desk

// Not tried on a Mac: nobody had one.

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
)

const appName = "ActumHub.app"

func system() (f Folders, err error) {
	if f.Home, err = os.UserHomeDir(); err != nil {
		return f, err
	}
	f.Menu = filepath.Join(f.Home, "Applications")
	f.Desktop = filepath.Join(f.Home, "Desktop")
	f.Login = filepath.Join(f.Home, "Library", "LaunchAgents")
	return f, nil
}

// shell quotes one word for sh.
func shell(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

func text(s string) string {
	var b strings.Builder
	_ = xml.EscapeText(&b, []byte(s)) // a Builder takes all
	return b.String()
}

const header = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
`

func items(f Folders) []item {
	app := filepath.Join(f.Menu, appName)
	file := func(path string, kind int, mode os.FileMode, content func(Options) string) item {
		return item{path: path, kind: kind, write: func(o Options) error { return os.WriteFile(path, []byte(content(o)), mode) }}
	}
	alias := filepath.Join(f.Desktop, appName)
	agent := filepath.Join(f.Login, "com.actum.hub.plist")
	return []item{
		file(filepath.Join(app, "Contents", "Info.plist"), menu, 0o644, func(Options) string {
			return header + "<key>CFBundleExecutable</key><string>ActumHub</string>\n<key>CFBundleIdentifier</key><string>com.actum.hub.app</string>\n" +
				"<key>CFBundleName</key><string>ActumHub</string>\n<key>CFBundlePackageType</key><string>APPL</string>\n</dict>\n</plist>\n"
		}),
		// an app has no terminal of its own, and the user needs one to stop the hub
		file(filepath.Join(app, "Contents", "MacOS", "ActumHub"), menu, 0o755, func(Options) string {
			return "#!/bin/sh\nexec open -a Terminal \"$(dirname \"$0\")/../Resources/hub.command\"\n"
		}),
		file(filepath.Join(app, "Contents", "Resources", "hub.command"), menu, 0o755, func(o Options) string {
			words := []string{shell(o.Exe), "'hub'"}
			for _, p := range o.Files {
				words = append(words, shell(p))
			}
			return "#!/bin/sh\ncd " + shell(f.Home) + " && exec " + strings.Join(words, " ") + "\n"
		}),
		{path: alias, kind: desktop, link: true, write: func(Options) error {
			if to, err := os.Readlink(alias); err == nil && to == app {
				return nil
			}
			if info, err := os.Lstat(alias); err == nil && info.Mode()&os.ModeSymlink != 0 {
				if err := os.Remove(alias); err != nil {
					return err
				}
			}
			return os.Symlink(app, alias) // fails on a real file or folder of that name, which stays
		}},
		file(agent, login, 0o644, func(o Options) string {
			var args strings.Builder
			for _, a := range append([]string{o.Exe, "hub", "--no-browser"}, o.Files...) {
				args.WriteString("<string>" + text(a) + "</string>\n")
			}
			return header + "<key>Label</key><string>com.actum.hub</string>\n<key>ProgramArguments</key>\n<array>\n" + args.String() +
				"</array>\n<key>WorkingDirectory</key><string>" + text(f.Home) + "</string>\n<key>RunAtLoad</key><true/>\n</dict>\n</plist>\n"
		}),
	}
}

// tidy removes the folders of our app once they are empty.
func tidy(f Folders) {
	app := filepath.Join(f.Menu, appName)
	for _, p := range []string{"Contents/MacOS", "Contents/Resources", "Contents", ""} {
		_ = os.Remove(filepath.Join(app, p)) // only an empty folder goes
	}
}
