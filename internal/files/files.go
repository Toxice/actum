// Package files implements Ostio's 3-tier file safety inspector, chunked AES-256-GCM
// encryption with bound AAD, SHA-256 verification, and quarantined file inbox/staging store.
package files

import (
	"context"
	"time"

	"github.com/toxice/ostio-cli/internal/errs"
)

const (
	RelayChunkSize = 1 << 20   // 1 MiB (fits safely inside 2 MiB blind relay envelope)
	BlobChunkSize  = 4 << 20   // 4 MiB (for GitHub Releases / S3 Shared Space)
	MaxLocalSize   = 250 << 20 // 250 MiB same-laptop cap
	MaxRelaySize   = 25 << 20  // 25 MiB built-in sealed relay cap
	MaxBlobSize    = 500 << 20 // 500 MiB default Shared Space cap
	DefaultQuota   = 1 << 30   // 1 GiB local quarantine disk cap
	DefaultTTL     = 7 * 24 * time.Hour
)

// Tier classifies a file's inspection level.
type Tier string

const (
	TierStandard Tier = "standard" // UTF-8 text (secret-scanned) or magic-verified passive media
	TierWarning  Tier = "warning"  // binary, script, archive, or extension/magic mismatch
)

// Inspection is the validated metadata produced by Inspector.Inspect.
type Inspection struct {
	SourcePath string // resolved canonical path on disk
	Name       string // sanitized single-segment filename
	Size       int64
	SHA256     string // hex SHA-256 of raw plaintext file
	MediaType  string // real sniffed MIME type (never blindly trusts extension)
	Tier       Tier
	Warning    string // non-empty when Tier == TierWarning
	IsUTF8Text bool
}

// FileRef is the compact, non-payload pointer carried inside a chat Message / Parcel.
type FileRef struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Size        int64    `json:"size"`
	SHA256      string   `json:"sha256"`
	MediaType   string   `json:"media_type"`
	Tier        Tier     `json:"tier"`
	Warning     string   `json:"warning,omitempty"`
	Transport   string   `json:"transport"` // "local" | "relay" | "blob"
	ChunkSize   int      `json:"chunk_size,omitempty"`
	ChunkHashes []string `json:"chunk_hashes,omitempty"` // per-chunk hex SHA-256 (ciphertext for "blob", plaintext for "relay")
	EncKeyB64   string   `json:"enc_key_b64,omitempty"`  // 32-byte AES-256-GCM key (only for "blob"; travels inside HPKE)
	EncSaltB64  string   `json:"enc_salt_b64,omitempty"` // 8-byte random salt combined with 4-byte chunk index -> 12-byte GCM nonce
	BlobURLs    []string `json:"blob_urls,omitempty"`    // per-chunk download refs for "blob"
	StoreHint   string   `json:"store_hint,omitempty"`   // "github" | "s3"
	LocalPath   string   `json:"local_path,omitempty"`   // populated locally on receiver after quarantine write (never sent on wire)
}

// Inspector checks a candidate outgoing file against Tier 1/2/3 policy, symlink targets,
// magic bytes, PEM private-key blocks, and >=8-char secrets in sessionFolder/.env.
type Inspector interface {
	Inspect(path, sessionFolder string) (Inspection, *errs.Error)
}

// PolicyInspector is the standard Inspector.
type PolicyInspector struct {
	MaxSize int64  // 0 = MaxBlobSize
	HubDir  string // ~/.ostio/hub — always hard-blocked
	HomeDir string // user home — ~/.ssh, ~/.aws, ~/.gnupg always hard-blocked
}

// NewPolicyInspector constructs a PolicyInspector for hubDir (defaulting HomeDir to os.UserHomeDir).
func NewPolicyInspector(hubDir string) *PolicyInspector { return newPolicyInspector(hubDir) }

// Inspect validates path against Tier 1/2/3 rules and sessionFolder/.env secrets.
func (p *PolicyInspector) Inspect(path, sessionFolder string) (Inspection, *errs.Error) {
	return p.inspect(path, sessionFolder)
}

// SanitizeFilename strips directory components, control/bidi chars, and path traversal,
// returning a safe single-segment filename (<= 120 runes).
func SanitizeFilename(name string) string { return sanitizeFilename(name) }

// CipherKey holds the per-transfer 32-byte AES-256 key and 8-byte nonce salt.
type CipherKey struct {
	Key  []byte // 32 bytes
	Salt []byte // 8 bytes
}

// GenerateCipherKey generates a fresh random 32-byte AES-256 key and 8-byte nonce salt.
func GenerateCipherKey() (CipherKey, *errs.Error) { return generateCipherKey() }

// ParseCipherKey decodes base64url-encoded key and salt and validates their lengths.
func ParseCipherKey(keyB64, saltB64 string) (CipherKey, *errs.Error) {
	return parseCipherKey(keyB64, saltB64)
}

// KeyB64 encodes the 32-byte AES key as raw base64url.
func (k CipherKey) KeyB64() string { return encodeB64(k.Key) }

// SaltB64 encodes the 8-byte nonce salt as raw base64url.
func (k CipherKey) SaltB64() string { return encodeB64(k.Salt) }

// EncryptChunk encrypts chunk `index` of `transferID` with AES-256-GCM and bound AAD.
func EncryptChunk(k CipherKey, transferID string, index int, plain []byte) ([]byte, *errs.Error) {
	return encryptChunk(k, transferID, index, plain)
}

// DecryptChunk decrypts and authenticates chunk `index` of `transferID`.
func DecryptChunk(k CipherKey, transferID string, index int, ciphertext []byte) ([]byte, *errs.Error) {
	return decryptChunk(k, transferID, index, ciphertext)
}

// ChunkFetcher pulls one chunk from a peer hub (for relay mode) or external store.
type ChunkFetcher interface {
	FetchChunk(ctx context.Context, transferID string, index int) ([]byte, *errs.Error)
}

// BlobStore is the pluggable Shared Space interface (implemented in F2 by GitHubStore / S3Store).
type BlobStore interface {
	Name() string
	Kind() string // "github" | "s3"
	PutChunk(ctx context.Context, transferID string, index int, ciphertext []byte) (refURL string, err *errs.Error)
	GetChunk(ctx context.Context, refURL string) ([]byte, *errs.Error)
	DeleteTransfer(ctx context.Context, transferID string) *errs.Error
}

// QuarantineConfig configures a Quarantine store.
type QuarantineConfig struct {
	Dir      string
	MaxBytes int64         // default DefaultQuota (1 GiB)
	TTL      time.Duration // default DefaultTTL (7d)
	Now      func() time.Time
}

// Quarantine manages staged outgoing transfers and received incoming files under Dir.
type Quarantine struct {
	impl *quarantineImpl
}

// NewQuarantine validates cfg and constructs a Quarantine store.
func NewQuarantine(cfg QuarantineConfig) (*Quarantine, *errs.Error) { return newQuarantine(cfg) }

// StageLocal copies an inspected file directly into quarantine for a same-laptop transfer.
func (q *Quarantine) StageLocal(ins Inspection) (FileRef, *errs.Error) { return q.stageLocal(ins) }

// StageRelay snapshots an inspected file into relay staging with per-chunk SHA-256s.
func (q *Quarantine) StageRelay(ins Inspection, chunkSize int) (FileRef, *errs.Error) {
	return q.stageRelay(ins, chunkSize)
}

// ReadStagedChunk reads chunk `index` of a staged relay transfer.
func (q *Quarantine) ReadStagedChunk(transferID string, index int) ([]byte, *errs.Error) {
	return q.readStagedChunk(transferID, index)
}

// StageAndUploadBlob chunks, AES-256-GCM encrypts, and uploads an inspected file to store.
func (q *Quarantine) StageAndUploadBlob(ctx context.Context, ins Inspection, store BlobStore, chunkSize int) (FileRef, *errs.Error) {
	return q.stageAndUploadBlob(ctx, ins, store, chunkSize)
}

// ReceiveRelay pulls all chunks via fetch, verifies every chunk hash and full-file SHA-256,
// and atomically writes the file (0600) into quarantine, returning its local path.
func (q *Quarantine) ReceiveRelay(ctx context.Context, ref FileRef, fetch ChunkFetcher) (string, *errs.Error) {
	return q.receiveRelay(ctx, ref, fetch)
}

// ReceiveBlob downloads all ciphertext chunks via store, verifies ciphertext chunk hashes,
// decrypts with ref's CipherKey + bound AAD, verifies full-file SHA-256, and writes 0600 into quarantine.
func (q *Quarantine) ReceiveBlob(ctx context.Context, ref FileRef, store BlobStore) (string, *errs.Error) {
	return q.receiveBlob(ctx, ref, store)
}

// Sweep removes expired transfers (> TTL) and evicts oldest entries if total size exceeds MaxBytes.
func (q *Quarantine) Sweep() error { return q.sweep() }
