package host

import (
	"os"
	"path/filepath"

	"github.com/toxice/actum/internal/errs"
)

func (r *Real) ReadFile(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, fsErr(err, path)
	}
	if st.IsDir() {
		return nil, errs.New("not_found", path+" is a folder, not a file", "use fs.list for a folder")
	}
	if st.Size() > MaxBody {
		return nil, tooLarge("file " + filepath.Base(path))
	}
	b, err := os.ReadFile(path)
	return b, fsErr(err, path)
}

func (r *Real) WriteFile(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fsErr(err, path)
	}
	return fsErr(os.WriteFile(path, b, 0o644), path)
}

func (r *Real) ListDir(path string) ([]string, error) {
	es, err := os.ReadDir(path)
	if err != nil {
		return nil, fsErr(err, path)
	}
	out := make([]string, len(es))
	for i, e := range es {
		out[i] = e.Name()
	}
	return out, nil
}

func (r *Real) Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func fsErr(err error, path string) error {
	if err == nil {
		return nil
	}
	if os.IsNotExist(err) {
		return errs.New("not_found", path+" does not exist", "check the path, or test it first with fs.exists")
	}
	return errs.New("internal_error", "file error: "+err.Error(), "check that the path is a readable file or folder")
}
