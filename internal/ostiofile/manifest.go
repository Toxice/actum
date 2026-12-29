package ostiofile

import "github.com/toxice/ostio-cli/internal/errs"

// Manifest is a File resolved against disk: every .act file it reaches, found, checked and hashed.
type Manifest struct {
	File   *File
	Path   string // absolute path of the Ostiofile, under Root
	Root   string // canonical (symlinks resolved) folder of the Ostiofile
	ID     string // project_id: the first 16 hex digits of sha256(Root); Root is lowercased on Windows
	Acts   []Act  // sorted by Rel
	Digest string // "sha256:<hex>" over Canonical and the sorted (Rel, SHA256) of Acts
}

// Act is one .act file the project reaches: listed, found in a listed folder, or used by one of those.
type Act struct {
	Rel         string   // slash path relative to Root
	SHA256      string   // hex digest of the raw bytes
	Agent       string   // server name; "" for a library file that only other files use
	Offers      []string // a2a action names, sorted
	Permissions []string // what its actions can reach, sorted text for a person ("net api.x.com")
}

// Load reads the Ostiofile at path (at most MaxSize), parses it and resolves load.files under Root. It refuses
// absolute paths, "..", and links that leave Root, for listed files and for every file they use. Each agent file
// must pass program.Load and check.Check; each role.allow entry must name an action an agent offers over a2a.
// Warnings never fail the load. The Manifest is nil when there is any error.
func Load(path string, opt Options) (*Manifest, []*errs.Error) {
	return load(path, opt)
}
