// Package desk makes the icons that start ActumHub: in the Start menu or applications, on the desktop and at
// login. It writes files only: no registry and no administrator rights.
package desk

import (
	_ "embed"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/toxice/actum/internal/errs"
)

//go:embed icon.svg
var picture []byte // of the page; Linux only, the others take the program's own

// Options of Install. Exe "" is this program. Files follow `actum hub`; with none the hub takes its last ones.
type Options struct {
	Exe     string
	Files   []string
	Desktop bool
	AtLogin bool
}

// Folders is every place this package writes to. Desktop is "" where there is none; Icons is used on Linux only.
type Folders struct{ Home, Menu, Desktop, Login, Icons string }

// Find gives the folders. A variable so that no test writes to the real ones.
var Find = system

const (
	menu = iota
	desktop
	login
)

// item is one file we make. A link item is ours only while it is a link.
type item struct {
	path  string
	kind  int
	link  bool
	write func(Options) error
}

func (i item) there() bool {
	info, err := os.Lstat(i.path)
	return err == nil && !info.IsDir() && (!i.link || info.Mode()&fs.ModeSymlink != 0)
}

// Program is the path of this program, links followed. One in the temp folder would be gone later.
func Program() (string, error) {
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return "", failed(err)
	}
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		temp = os.TempDir()
	}
	if rel, err := filepath.Rel(temp, exe); err == nil && filepath.IsLocal(rel) {
		return "", errs.New("validation_error", "this program lies in the temp folder and would be gone later", "install actum first, then run: actum hub --install")
	}
	return exe, nil
}

// Install makes the icon that is always made and those asked for, and lists the files. It removes none.
func Install(o Options) (made []string, err error) {
	if o.Exe == "" {
		if o.Exe, err = Program(); err != nil {
			return nil, err
		}
	}
	files := slices.Clone(o.Files)
	for i := range files {
		if files[i], err = filepath.Abs(files[i]); err != nil {
			return nil, failed(err)
		}
	}
	o.Files = files
	f, err := Find()
	if err != nil {
		return nil, failed(err)
	}
	// a line break would start a new line of its own in the files of Linux and macOS
	for _, p := range append([]string{o.Exe, f.Home}, files...) {
		if strings.ContainsFunc(p, unicode.IsControl) {
			return nil, errs.New("validation_error", "a path holds a control code", "rename the file or folder")
		}
	}
	if o.Desktop && f.Desktop == "" {
		return nil, errs.New("not_found", "there is no desktop folder", "leave out the desktop icon")
	}
	for _, i := range items(f) {
		if i.kind == desktop && !o.Desktop || i.kind == login && !o.AtLogin {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(i.path), 0o755); err != nil {
			return made, failed(err)
		}
		if err := i.write(o); err != nil {
			return made, failed(err)
		}
		made = append(made, i.path)
	}
	return made, nil
}

// Present lists the files of ours that are there.
func Present() (out []string, err error) {
	f, err := Find()
	if err != nil {
		return nil, failed(err)
	}
	for _, i := range items(f) {
		if i.there() {
			out = append(out, i.path)
		}
	}
	return out, nil
}

// Installed says whether the Start-menu (or applications) icon is there.
func Installed() bool {
	f, err := Find()
	return err == nil && items(f)[0].there()
}

// Remove deletes what Install makes, and no folder that others use.
func Remove() error {
	f, err := Find()
	if err != nil {
		return failed(err)
	}
	for _, i := range items(f) {
		if !i.there() {
			continue
		}
		if err := os.Remove(i.path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return failed(err)
		}
	}
	tidy(f)
	return nil
}

func failed(err error) error {
	return errs.New("internal_error", "the icon cannot be made or removed: "+err.Error(), "check that the folder can be written")
}
