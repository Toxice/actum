package files

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/toxice/ostio-cli/internal/disk"
	"github.com/toxice/ostio-cli/internal/errs"
)

var safeTransferID = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)

type transferMeta struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Size      int64     `json:"size"`
	ChunkSize int       `json:"chunk_size,omitempty"`
	Chunks    int       `json:"chunks,omitempty"`
	Kind      string    `json:"kind"` // "local" | "staged" | "received"
	CreatedAt time.Time `json:"created_at"`
}

type quarantineImpl struct {
	dir      string
	maxBytes int64
	ttl      time.Duration
	now      func() time.Time
	mu       sync.Mutex
}

func newQuarantine(cfg QuarantineConfig) (*Quarantine, *errs.Error) {
	if cfg.Dir == "" {
		return nil, errs.New("validation_error", "quarantine directory is required", "pass a valid directory under ~/.ostio/hub/files")
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, errs.New("internal_error", "cannot create quarantine dir: "+err.Error(), "check folder permissions")
	}
	if cfg.MaxBytes <= 0 {
		cfg.MaxBytes = DefaultQuota
	}
	if cfg.TTL <= 0 {
		cfg.TTL = DefaultTTL
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Quarantine{impl: &quarantineImpl{
		dir:      cfg.Dir,
		maxBytes: cfg.MaxBytes,
		ttl:      cfg.TTL,
		now:      nowFn,
	}}, nil
}

func newTransferID() (string, *errs.Error) {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", errs.New("internal_error", "random failure: "+err.Error(), "try again")
	}
	return "tr_" + base64.RawURLEncoding.EncodeToString(b[:]), nil
}

func (q *Quarantine) writeMeta(tDir string, meta transferMeta) *errs.Error {
	b, err := json.Marshal(meta)
	if err != nil {
		return errs.New("internal_error", err.Error(), "")
	}
	if err := disk.Replace(filepath.Join(tDir, ".meta.json"), b, 0o600); err != nil {
		return errs.New("internal_error", "cannot write transfer metadata: "+err.Error(), "check disk space")
	}
	return nil
}

func (q *Quarantine) stageLocal(ins Inspection) (FileRef, *errs.Error) {
	if ins.Size > MaxLocalSize {
		return FileRef{}, errs.New("too_large", "file exceeds local transfer limit", "reduce file size")
	}
	id, e := newTransferID()
	if e != nil {
		return FileRef{}, e
	}
	name := sanitizeFilename(ins.Name)
	tDir := filepath.Join(q.impl.dir, id)
	if err := os.MkdirAll(tDir, 0o700); err != nil {
		return FileRef{}, errs.New("internal_error", err.Error(), "check folder permissions")
	}
	dest := filepath.Join(tDir, name)
	sumHex, n, ce := copyVerified(ins.SourcePath, dest)
	if ce != nil {
		_ = os.RemoveAll(tDir)
		return FileRef{}, ce
	}
	if ins.SHA256 != "" && sumHex != ins.SHA256 {
		_ = os.RemoveAll(tDir)
		return FileRef{}, errs.New("integrity_error", "file changed while staging", "send the file again")
	}
	if e := q.writeMeta(tDir, transferMeta{
		ID: id, Name: name, Size: n, Kind: "local", CreatedAt: q.impl.now().UTC(),
	}); e != nil {
		_ = os.RemoveAll(tDir)
		return FileRef{}, e
	}
	return FileRef{
		ID:        id,
		Name:      name,
		Size:      n,
		SHA256:    sumHex,
		MediaType: ins.MediaType,
		Tier:      ins.Tier,
		Warning:   ins.Warning,
		Transport: "local",
		LocalPath: dest,
	}, nil
}

func (q *Quarantine) stageRelay(ins Inspection, chunkSize int) (FileRef, *errs.Error) {
	if chunkSize <= 0 {
		chunkSize = RelayChunkSize
	}
	if ins.Size > MaxRelaySize {
		return FileRef{}, errs.New("too_large",
			fmt.Sprintf("file is %d bytes, over native relay limit (%d bytes)", ins.Size, MaxRelaySize),
			"send via a GitHub repo or Shared Space instead")
	}
	id, e := newTransferID()
	if e != nil {
		return FileRef{}, e
	}
	name := sanitizeFilename(ins.Name)
	tDir := filepath.Join(q.impl.dir, id)
	if err := os.MkdirAll(tDir, 0o700); err != nil {
		return FileRef{}, errs.New("internal_error", err.Error(), "check folder permissions")
	}
	staged := filepath.Join(tDir, "payload.bin")
	sumHex, n, ce := copyVerified(ins.SourcePath, staged)
	if ce != nil {
		_ = os.RemoveAll(tDir)
		return FileRef{}, ce
	}
	if ins.SHA256 != "" && sumHex != ins.SHA256 {
		_ = os.RemoveAll(tDir)
		return FileRef{}, errs.New("integrity_error", "file changed while staging", "send the file again")
	}

	hashes, he := computeChunkHashes(staged, chunkSize)
	if he != nil {
		_ = os.RemoveAll(tDir)
		return FileRef{}, he
	}
	if e := q.writeMeta(tDir, transferMeta{
		ID: id, Name: name, Size: n, ChunkSize: chunkSize, Chunks: len(hashes),
		Kind: "staged", CreatedAt: q.impl.now().UTC(),
	}); e != nil {
		_ = os.RemoveAll(tDir)
		return FileRef{}, e
	}
	return FileRef{
		ID:          id,
		Name:        name,
		Size:        n,
		SHA256:      sumHex,
		MediaType:   ins.MediaType,
		Tier:        ins.Tier,
		Warning:     ins.Warning,
		Transport:   "relay",
		ChunkSize:   chunkSize,
		ChunkHashes: hashes,
	}, nil
}

func (q *Quarantine) readStagedChunk(transferID string, index int) ([]byte, *errs.Error) {
	if !safeTransferID.MatchString(transferID) || index < 0 {
		return nil, errs.New("not_found", "unknown transfer or chunk", "check transfer id")
	}
	tDir := filepath.Join(q.impl.dir, transferID)
	metaBytes, err := os.ReadFile(filepath.Join(tDir, ".meta.json"))
	if err != nil {
		return nil, errs.New("not_found", "staged transfer not found", "the transfer may have expired")
	}
	var meta transferMeta
	if json.Unmarshal(metaBytes, &meta) != nil || meta.Kind != "staged" || index >= meta.Chunks || meta.ChunkSize <= 0 {
		return nil, errs.New("not_found", "staged chunk out of range", "check chunk index")
	}
	f, err := os.Open(filepath.Join(tDir, "payload.bin"))
	if err != nil {
		return nil, errs.New("not_found", "staged file missing", "ask the sender to re-send")
	}
	defer f.Close()

	offset := int64(index) * int64(meta.ChunkSize)
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return nil, errs.New("internal_error", err.Error(), "")
	}
	buf := make([]byte, meta.ChunkSize)
	n, err := io.ReadFull(f, buf)
	if err != nil && err != io.EOF && err != io.ErrUnexpectedEOF {
		return nil, errs.New("internal_error", err.Error(), "")
	}
	return buf[:n], nil
}

func (q *Quarantine) stageAndUploadBlob(ctx context.Context, ins Inspection, store BlobStore, chunkSize int) (FileRef, *errs.Error) {
	if store == nil {
		return FileRef{}, errs.New("validation_error", "blob store is required", "configure a GitHub or S3 storage backend first")
	}
	if chunkSize <= 0 {
		chunkSize = BlobChunkSize
	}
	if ins.Size > MaxBlobSize {
		return FileRef{}, errs.New("too_large", "file exceeds Shared Space limit", "share a smaller file")
	}
	id, e := newTransferID()
	if e != nil {
		return FileRef{}, e
	}
	ck, e := generateCipherKey()
	if e != nil {
		return FileRef{}, e
	}

	f, err := os.Open(ins.SourcePath)
	if err != nil {
		return FileRef{}, errs.New("not_found", "cannot open "+ins.SourcePath+": "+err.Error(), "check file permissions")
	}
	defer f.Close()

	fullHash := sha256.New()
	var chunkHashes []string
	var blobURLs []string
	var total int64
	buf := make([]byte, chunkSize)

	for idx := 0; ; idx++ {
		if err := ctx.Err(); err != nil {
			_ = store.DeleteTransfer(context.Background(), id)
			return FileRef{}, errs.New("cancelled", err.Error(), "try sending again")
		}
		n, rerr := io.ReadFull(f, buf)
		if rerr == io.EOF && idx > 0 {
			break
		}
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			_ = store.DeleteTransfer(context.Background(), id)
			return FileRef{}, errs.New("internal_error", rerr.Error(), "try again")
		}
		plain := buf[:n]
		fullHash.Write(plain)
		total += int64(n)

		ct, ce := encryptChunk(ck, id, idx, plain)
		if ce != nil {
			_ = store.DeleteTransfer(context.Background(), id)
			return FileRef{}, ce
		}
		csum := sha256.Sum256(ct)
		refURL, pe := store.PutChunk(ctx, id, idx, ct)
		if pe != nil {
			_ = store.DeleteTransfer(context.Background(), id)
			return FileRef{}, pe
		}
		chunkHashes = append(chunkHashes, hex.EncodeToString(csum[:]))
		blobURLs = append(blobURLs, refURL)

		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
	}

	gotFull := hex.EncodeToString(fullHash.Sum(nil))
	if ins.SHA256 != "" && gotFull != ins.SHA256 {
		_ = store.DeleteTransfer(context.Background(), id)
		return FileRef{}, errs.New("integrity_error", "file changed during upload", "send the file again")
	}

	return FileRef{
		ID:          id,
		Name:        sanitizeFilename(ins.Name),
		Size:        total,
		SHA256:      gotFull,
		MediaType:   ins.MediaType,
		Tier:        ins.Tier,
		Warning:     ins.Warning,
		Transport:   "blob",
		ChunkSize:   chunkSize,
		ChunkHashes: chunkHashes,
		EncKeyB64:   ck.KeyB64(),
		EncSaltB64:  ck.SaltB64(),
		BlobURLs:    blobURLs,
		StoreHint:   store.Kind(),
	}, nil
}

func (q *Quarantine) receiveRelay(ctx context.Context, ref FileRef, fetch ChunkFetcher) (string, *errs.Error) {
	if fetch == nil {
		return "", errs.New("validation_error", "chunk fetcher is required", "")
	}
	if !safeTransferID.MatchString(ref.ID) || len(ref.ChunkHashes) == 0 {
		return "", errs.New("validation_error", "malformed relay file reference", "ask the sender to re-send")
	}
	return q.assemble(ctx, ref, func(ctx context.Context, idx int) ([]byte, *errs.Error) {
		chunk, e := fetch.FetchChunk(ctx, ref.ID, idx)
		if e != nil {
			return nil, e
		}
		sum := sha256.Sum256(chunk)
		if hex.EncodeToString(sum[:]) != ref.ChunkHashes[idx] {
			return nil, errs.New("integrity_error", fmt.Sprintf("relay chunk %d hash mismatch", idx), "ask the sender to re-send")
		}
		return chunk, nil
	})
}

func (q *Quarantine) receiveBlob(ctx context.Context, ref FileRef, store BlobStore) (string, *errs.Error) {
	if store == nil {
		return "", errs.New("validation_error", "blob store is required", "configure the matching storage backend first")
	}
	if !safeTransferID.MatchString(ref.ID) || len(ref.ChunkHashes) == 0 || len(ref.BlobURLs) != len(ref.ChunkHashes) {
		return "", errs.New("validation_error", "malformed blob file reference", "ask the sender to re-send")
	}
	ck, e := parseCipherKey(ref.EncKeyB64, ref.EncSaltB64)
	if e != nil {
		return "", e
	}
	return q.assemble(ctx, ref, func(ctx context.Context, idx int) ([]byte, *errs.Error) {
		ct, e := store.GetChunk(ctx, ref.BlobURLs[idx])
		if e != nil {
			return nil, e
		}
		sum := sha256.Sum256(ct)
		if hex.EncodeToString(sum[:]) != ref.ChunkHashes[idx] {
			return nil, errs.New("integrity_error", fmt.Sprintf("encrypted chunk %d hash mismatch", idx), "ask the sender to re-send")
		}
		return decryptChunk(ck, ref.ID, idx, ct)
	})
}

// assemble downloads chunks into a temp file, verifies full-file size + SHA-256, and atomically
// promotes the result into ~/.ostio/hub/files/<id>/<sanitized_name> with 0600 permissions.
func (q *Quarantine) assemble(ctx context.Context, ref FileRef, getPlain func(ctx context.Context, idx int) ([]byte, *errs.Error)) (string, *errs.Error) {
	name := sanitizeFilename(ref.Name)
	tDir := filepath.Join(q.impl.dir, ref.ID)
	if err := os.MkdirAll(tDir, 0o700); err != nil {
		return "", errs.New("internal_error", err.Error(), "check folder permissions")
	}
	tmp, err := os.CreateTemp(tDir, ".incoming-*.tmp")
	if err != nil {
		return "", errs.New("internal_error", err.Error(), "check disk space")
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}

	fullHash := sha256.New()
	var total int64
	for idx := range ref.ChunkHashes {
		if err := ctx.Err(); err != nil {
			cleanup()
			return "", errs.New("cancelled", err.Error(), "try again")
		}
		plain, e := getPlain(ctx, idx)
		if e != nil {
			cleanup()
			return "", e
		}
		if _, err := tmp.Write(plain); err != nil {
			cleanup()
			return "", errs.New("internal_error", err.Error(), "check disk space")
		}
		fullHash.Write(plain)
		total += int64(len(plain))
		if ref.Size > 0 && total > ref.Size {
			cleanup()
			return "", errs.New("integrity_error", "received file exceeded declared size", "ask the sender to re-send")
		}
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return "", errs.New("internal_error", err.Error(), "")
	}
	if err := os.Chmod(tmpName, 0o600); err != nil {
		_ = os.Remove(tmpName)
		return "", errs.New("internal_error", err.Error(), "")
	}

	gotHash := hex.EncodeToString(fullHash.Sum(nil))
	if ref.SHA256 != "" && gotHash != ref.SHA256 {
		_ = os.Remove(tmpName)
		return "", errs.New("integrity_error", "assembled file SHA-256 does not match sender manifest", "ask the sender to re-send")
	}
	if ref.Size > 0 && total != ref.Size {
		_ = os.Remove(tmpName)
		return "", errs.New("integrity_error", "assembled file size does not match sender manifest", "ask the sender to re-send")
	}

	dest := filepath.Join(tDir, name)
	if err := os.Rename(tmpName, dest); err != nil {
		_ = os.Remove(tmpName)
		return "", errs.New("internal_error", err.Error(), "check folder permissions")
	}
	if e := q.writeMeta(tDir, transferMeta{
		ID: ref.ID, Name: name, Size: total, Kind: "received", CreatedAt: q.impl.now().UTC(),
	}); e != nil {
		return "", e
	}
	return dest, nil
}

func (q *Quarantine) sweep() error {
	q.impl.mu.Lock()
	defer q.impl.mu.Unlock()

	entries, err := os.ReadDir(q.impl.dir)
	if err != nil {
		return err
	}
	now := q.impl.now()

	type item struct {
		path    string
		size    int64
		created time.Time
	}
	var kept []item
	var totalBytes int64

	for _, de := range entries {
		if !de.IsDir() {
			continue
		}
		tDir := filepath.Join(q.impl.dir, de.Name())
		var created time.Time
		if b, err := os.ReadFile(filepath.Join(tDir, ".meta.json")); err == nil {
			var m transferMeta
			if json.Unmarshal(b, &m) == nil {
				created = m.CreatedAt
			}
		}
		if created.IsZero() {
			if info, err := de.Info(); err == nil {
				created = info.ModTime()
			}
		}
		if now.Sub(created) > q.impl.ttl {
			_ = os.RemoveAll(tDir)
			continue
		}
		sz := dirSize(tDir)
		totalBytes += sz
		kept = append(kept, item{path: tDir, size: sz, created: created})
	}

	if totalBytes <= q.impl.maxBytes {
		return nil
	}
	// Evict oldest transfers first until under MaxBytes quota.
	slices.SortFunc(kept, func(a, b item) int { return a.created.Compare(b.created) })
	for _, it := range kept {
		if totalBytes <= q.impl.maxBytes {
			break
		}
		_ = os.RemoveAll(it.path)
		totalBytes -= it.size
	}
	return nil
}

func copyVerified(src, dest string) (shaHex string, n int64, e *errs.Error) {
	in, err := os.Open(src)
	if err != nil {
		return "", 0, errs.New("not_found", "cannot open "+src+": "+err.Error(), "check file permissions")
	}
	defer in.Close()

	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return "", 0, errs.New("internal_error", "cannot create "+dest+": "+err.Error(), "check disk space")
	}
	h := sha256.New()
	n, err = io.Copy(io.MultiWriter(out, h), in)
	cerr := out.Close()
	if err != nil || cerr != nil {
		_ = os.Remove(dest)
		return "", 0, errs.New("internal_error", "failed to copy file to quarantine", "check disk space")
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func computeChunkHashes(filePath string, chunkSize int) ([]string, *errs.Error) {
	f, err := os.Open(filePath)
	if err != nil {
		return nil, errs.New("not_found", err.Error(), "")
	}
	defer f.Close()

	buf := make([]byte, chunkSize)
	var hashes []string
	for idx := 0; ; idx++ {
		n, rerr := io.ReadFull(f, buf)
		if rerr == io.EOF && idx > 0 {
			break
		}
		if rerr != nil && rerr != io.EOF && rerr != io.ErrUnexpectedEOF {
			return nil, errs.New("internal_error", rerr.Error(), "")
		}
		sum := sha256.Sum256(buf[:n])
		hashes = append(hashes, hex.EncodeToString(sum[:]))
		if rerr == io.EOF || rerr == io.ErrUnexpectedEOF {
			break
		}
	}
	return hashes, nil
}

func dirSize(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(_ string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
