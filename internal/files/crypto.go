package files

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"fmt"

	"github.com/toxice/ostio-cli/internal/errs"
)

const (
	aesKeyBytes  = 32
	saltBytes    = 8
	gcmNonceSize = 12 // 8-byte salt + 4-byte big-endian chunk index
)

func generateCipherKey() (CipherKey, *errs.Error) {
	key := make([]byte, aesKeyBytes)
	salt := make([]byte, saltBytes)
	if _, err := rand.Read(key); err != nil {
		return CipherKey{}, errs.New("internal_error", "cannot generate file encryption key: "+err.Error(), "try again")
	}
	if _, err := rand.Read(salt); err != nil {
		return CipherKey{}, errs.New("internal_error", "cannot generate nonce salt: "+err.Error(), "try again")
	}
	return CipherKey{Key: key, Salt: salt}, nil
}

func parseCipherKey(keyB64, saltB64 string) (CipherKey, *errs.Error) {
	key, err := base64.RawURLEncoding.Strict().DecodeString(keyB64)
	if err != nil || len(key) != aesKeyBytes {
		return CipherKey{}, errs.New("bad_key", "invalid file encryption key", "ask the sender to re-send the file")
	}
	salt, err := base64.RawURLEncoding.Strict().DecodeString(saltB64)
	if err != nil || len(salt) != saltBytes {
		return CipherKey{}, errs.New("bad_key", "invalid file nonce salt", "ask the sender to re-send the file")
	}
	return CipherKey{Key: key, Salt: salt}, nil
}

func encodeB64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func chunkGCM(k CipherKey, transferID string, index int) (aead cipher.AEAD, nonce, aad []byte, e *errs.Error) {
	if len(k.Key) != aesKeyBytes || len(k.Salt) != saltBytes {
		return nil, nil, nil, errs.New("bad_key", "cipher key or salt has wrong length", "regenerate transfer key")
	}
	if transferID == "" || index < 0 {
		return nil, nil, nil, errs.New("validation_error", "invalid transfer_id or chunk index", "check chunk metadata")
	}
	block, err := aes.NewCipher(k.Key)
	if err != nil {
		return nil, nil, nil, errs.New("internal_error", err.Error(), "")
	}
	aead, err = cipher.NewGCM(block)
	if err != nil {
		return nil, nil, nil, errs.New("internal_error", err.Error(), "")
	}
	nonce = make([]byte, gcmNonceSize)
	copy(nonce[:saltBytes], k.Salt)
	binary.BigEndian.PutUint32(nonce[saltBytes:], uint32(index))
	aad = []byte(fmt.Sprintf("ostio-file-v1\n%s\n%d", transferID, index))
	return aead, nonce, aad, nil
}

func encryptChunk(k CipherKey, transferID string, index int, plain []byte) ([]byte, *errs.Error) {
	aead, nonce, aad, e := chunkGCM(k, transferID, index)
	if e != nil {
		return nil, e
	}
	return aead.Seal(nil, nonce, plain, aad), nil
}

func decryptChunk(k CipherKey, transferID string, index int, ciphertext []byte) ([]byte, *errs.Error) {
	aead, nonce, aad, e := chunkGCM(k, transferID, index)
	if e != nil {
		return nil, e
	}
	plain, err := aead.Open(nil, nonce, ciphertext, aad)
	if err != nil {
		return nil, errs.New("integrity_error",
			fmt.Sprintf("chunk %d failed AES-256-GCM verification", index),
			"the file chunk was tampered with or mismatched; ask the sender to re-send")
	}
	return plain, nil
}
