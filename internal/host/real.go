package host

import (
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
	"github.com/toxice/ostio-cli/internal/relay"
)

// Real is the host that touches the machine.
type Real struct {
	dataDir     string
	progDir     string // folder of the running .act file, used for Ostiofile project scoping
	dotenv      map[string]string
	store       *fileStore
	relaySender relay.Sender

	mcpMu    sync.Mutex
	mcpConns map[string]*mcpConn

	grpcMu    sync.Mutex
	grpcConns map[string]*grpcConn
	grpcSeq   uint64
}

// NewReal makes the real host. dataDir holds store.json; dotenv holds the values of the .env file.
func NewReal(dataDir string, dotenv map[string]string) Host {
	return &Real{dataDir: dataDir, dotenv: dotenv, store: &fileStore{dir: dataDir}}
}

// SetRelaySender injects a custom relay.Sender (for in-memory tests).
func (r *Real) SetRelaySender(s relay.Sender) { r.relaySender = s }

// ForDir is the real host of a program in dir: its .env, and its store in OSTIO_DATA_DIR or dir/.ostio.
func ForDir(dir string) (h Host, dataDir string, err error) {
	dotenv, err := LoadDotEnv(filepath.Join(dir, ".env"))
	if err != nil {
		return nil, "", err
	}
	if dataDir = os.Getenv("OSTIO_DATA_DIR"); dataDir == "" {
		dataDir = disk.DataDir(dir)
	}
	absDir, _ := filepath.Abs(dir)
	return &Real{dataDir: dataDir, progDir: absDir, dotenv: dotenv, store: &fileStore{dir: dataDir}}, dataDir, nil
}

func (r *Real) Store() Store   { return r.store }
func (r *Real) Now() time.Time { return time.Now() }

func (r *Real) UUID() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic("no random numbers available: " + err.Error()) // guard() turns this into internal_error
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

// Getenv reads the process environment first, then .env.
func (r *Real) Getenv(name string) (string, bool) {
	if v, ok := os.LookupEnv(name); ok {
		return v, true
	}
	v, ok := r.dotenv[name]
	return v, ok
}

func tooLarge(what string) *errs.Error {
	return errs.New("too_large", what+" is larger than 10 MB", "ask for less data (a page, a range, a filter) so it fits in 10 MB")
}
