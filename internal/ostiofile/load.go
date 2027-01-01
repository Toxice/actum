package ostiofile

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/toxice/ostio-cli/internal/errs"
)

func load(path string, opt Options) (*Manifest, []*errs.Error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, []*errs.Error{errs.New("not_found", "cannot resolve "+path+": "+err.Error(), "check that the Ostiofile path is valid")}
	}
	st, err := os.Stat(abs)
	if err != nil {
		return nil, []*errs.Error{errs.New("not_found", "cannot read "+path+": "+err.Error(), "run from a repository containing an Ostiofile, or pass -f path/to/Ostiofile")}
	}
	if st.IsDir() {
		return nil, []*errs.Error{errs.New("not_found", path+" is a directory, not an Ostiofile", "pass the path to the Ostiofile itself")}
	}
	if st.Size() > MaxSize {
		return nil, []*errs.Error{errs.New("too_large", fmt.Sprintf("Ostiofile is %d bytes (limit %d)", st.Size(), MaxSize),
			"keep the Ostiofile small: it names only sessions and roles")}
	}
	src, err := os.ReadFile(abs)
	if err != nil {
		return nil, []*errs.Error{errs.New("not_found", "cannot read "+path+": "+err.Error(), "check file permissions")}
	}

	root, err := filepath.EvalSymlinks(filepath.Dir(abs))
	if err != nil {
		return nil, []*errs.Error{errs.New("not_found", "cannot resolve project root: "+err.Error(), "check the Ostiofile directory")}
	}
	root = filepath.Clean(root)
	if realFile, err := filepath.EvalSymlinks(abs); err == nil {
		if _, ok := relWithin(root, realFile); !ok {
			return nil, []*errs.Error{errs.New("path_escape", "Ostiofile symlink resolves outside its project directory",
				"keep the Ostiofile inside the repository root")}
		}
	}

	f, pes := parse(filepath.Base(abs), src, opt)
	if len(pes) > 0 {
		return nil, pes
	}

	return &Manifest{
		File:   f,
		Path:   filepath.Join(root, filepath.Base(abs)),
		Root:   root,
		ID:     projectID(root),
		Digest: computeDigest(f),
	}, nil
}

func projectID(canonicalRoot string) string {
	key := canonicalRoot
	if runtime.GOOS == "windows" {
		key = strings.ToLower(key)
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])[:16]
}

// computeDigest keeps the form of the versions that also hashed .act files, so an approval of a project that never
// had one still counts.
func computeDigest(f *File) string {
	h := sha256.New()
	canon := f.Canonical()
	fmt.Fprintf(h, "ostiofile-digest-v1\nostiofile %d\n", len(canon))
	h.Write(canon)
	h.Write([]byte("\n"))
	return "sha256:" + hex.EncodeToString(h.Sum(nil))
}

func relWithin(root, candidate string) (string, bool) {
	r, err := filepath.Rel(root, filepath.Clean(candidate))
	if err != nil || r == "." || r == ".." || filepath.IsAbs(r) {
		return "", false
	}
	if strings.HasPrefix(r, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(r), true
}
