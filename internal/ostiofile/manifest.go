package ostiofile

import "github.com/toxice/ostio-cli/internal/errs"

// Manifest is a File and where it lies.
type Manifest struct {
	File   *File
	Path   string // absolute path of the Ostiofile, under Root
	Root   string // canonical (symlinks resolved) folder of the Ostiofile
	ID     string // project_id: the first 16 hex digits of sha256(Root); Root is lowercased on Windows
	Digest string // "sha256:<hex>" over Canonical
}

// Load reads the Ostiofile at path (at most MaxSize) and parses it. The Manifest is nil when there is any error.
func Load(path string, opt Options) (*Manifest, []*errs.Error) {
	return load(path, opt)
}
