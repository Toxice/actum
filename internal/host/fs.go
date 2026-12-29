package host

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	"github.com/toxice/ostio-cli/internal/errs"
)

// device reports a part of path that Windows takes for a device in any folder, such as CON or nul.txt.
func device(path string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	return slices.ContainsFunc(strings.Split(filepath.ToSlash(path), "/"), func(part string) bool {
		base, _, _ := strings.Cut(part, ".")
		if len(part) > 2 { // past the drive letter's colon
			base, _, _ = strings.Cut(base, ":")
		}
		return deviceName.MatchString(strings.TrimRight(base, " "))
	})
}

var deviceName = regexp.MustCompile(`(?i)^(con|prn|aux|nul|conin\$|conout\$|(com|lpt)[0-9¹²³])$`)

// regular refuses what is there and is not a plain file, and device names, before anything is opened.
func regular(path string) (os.FileInfo, error) {
	notFile := errs.New("validation_error", path+" is a device or a pipe, not a file", "name a regular file")
	if device(path) {
		return nil, notFile
	}
	st, err := os.Stat(path)
	switch {
	case err != nil:
		return nil, err
	case st.IsDir():
		return nil, errs.New("not_found", path+" is a folder, not a file", "name a file in it")
	case !st.Mode().IsRegular():
		return nil, notFile
	}
	return st, nil
}

func (r *Real) ReadFile(path string) ([]byte, error) {
	st, err := regular(path)
	if err != nil {
		return nil, fsErr(err, path)
	}
	if st.Size() > MaxBody {
		return nil, tooLarge("file " + filepath.Base(path))
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, fsErr(err, path)
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxBody+1)) // the size may have grown, or never been true
	if err == nil && len(b) > MaxBody {
		return nil, tooLarge("file " + filepath.Base(path))
	}
	return b, fsErr(err, path)
}

func (r *Real) WriteFile(path string, b []byte) error {
	if _, err := regular(path); err != nil && !os.IsNotExist(err) {
		return fsErr(err, path)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fsErr(err, path)
	}
	return fsErr(os.WriteFile(path, b, 0o644), path)
}

func fsErr(err error, path string) error {
	if err == nil {
		return nil
	}
	if e, ok := err.(*errs.Error); ok {
		return e
	}
	if os.IsNotExist(err) {
		return errs.New("not_found", path+" does not exist", "check the path; catch(\"not_found\", value) gives a default")
	}
	return errs.New("internal_error", "file error: "+err.Error(), "check that the path is a file you may open")
}
