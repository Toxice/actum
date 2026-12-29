// Package seal makes envelopes that only one hub can open, and answers that only that hub can have made. The tunnel
// between two hubs ends TLS itself, so what they say to each other must not depend on it.
//
//	request   version (1 byte) | enc (32) | length of the sealed head (2) | sealed head | sealed body
//	answer    nonce (12) | AES-256-GCM of the text, with a key that comes from the request
//
// The request is HPKE (RFC 9180) in base mode; the key of the answer is exported from it, as in RFC 9458.
package seal

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/hpke"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"

	"github.com/toxice/ostio-cli/internal/disk"
)

// ContentType is that of a request and of its answer.
const ContentType = "application/vnd.ostio.sealed"

const (
	version = 1
	encSize = 32
	tagSize = 16
	maxHead = 1<<10 + tagSize
)

var (
	ErrNotSealed = errors.New("this is not sealed for this hub")
	ErrTooLarge  = errors.New("the body is too large")
)

var (
	kem  = hpke.DHKEM(ecdh.X25519())
	text = base64.RawURLEncoding.Strict() // one spelling for each key
)

// Head is what the receiver needs before it reads the body.
type Head struct {
	Key        string `json:"key,omitempty"`
	Time       int64  `json:"time"` // Unix seconds
	Version    string `json:"a2a_version,omitempty"`
	Extensions string `json:"a2a_extensions,omitempty"`
}

// Key is the private key of a hub.
type Key struct{ private hpke.PrivateKey }

type keyFile struct {
	Private string `json:"private"`
}

// LoadKey reads the key in path, and makes one when there is no file. A damaged file is an error: with a new key
// nobody who is connected would find this hub again.
func LoadKey(path string) (*Key, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		k, err := kem.GenerateKey()
		if err != nil {
			return nil, err
		}
		raw, err := k.Bytes()
		if err != nil {
			return nil, err
		}
		if data, err = json.Marshal(keyFile{text.EncodeToString(raw)}); err != nil {
			return nil, err
		}
		return &Key{k}, disk.Replace(path, data, 0o600)
	}
	if err != nil {
		return nil, err
	}
	var f keyFile
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, errors.New("it is damaged") // the text of err could hold a part of the key
	}
	raw, err := text.DecodeString(f.Private)
	if err != nil {
		return nil, errors.New("it is damaged")
	}
	k, err := kem.NewPrivateKey(raw)
	if err != nil {
		return nil, errors.New("it is damaged")
	}
	return &Key{k}, nil
}

// Public is the public half as it stands in a link: 43 characters.
func (k *Key) Public() string { return text.EncodeToString(k.private.PublicKey().Bytes()) }

func parsePublic(s string) (hpke.PublicKey, error) {
	raw, err := text.DecodeString(s)
	if err != nil {
		return nil, err
	}
	return kem.NewPublicKey(raw)
}

// ValidPublic says whether s can be the public half of a key.
func ValidPublic(s string) bool {
	_, err := parsePublic(s)
	return err == nil
}

func info(route string) []byte { return []byte("ostio sealed v1\n" + route) }

const answerContext = "ostio sealed v1 answer"

// Request seals head and body for the hub with the public key hubKey. answerKey opens its answer.
func Request(hubKey, route string, head Head, body []byte) (data, answerKey []byte, err error) {
	pub, err := parsePublic(hubKey)
	if err != nil {
		return nil, nil, err
	}
	h, err := json.Marshal(head)
	if err != nil {
		return nil, nil, err
	}
	if len(h)+tagSize > maxHead {
		return nil, nil, errors.New("the head is too long")
	}
	enc, s, err := hpke.NewSender(pub, hpke.HKDFSHA256(), hpke.AES256GCM(), info(route))
	if err != nil {
		return nil, nil, err
	}
	sealedHead, err := s.Seal(nil, h)
	if err != nil {
		return nil, nil, err
	}
	sealedBody, err := s.Seal(nil, body)
	if err != nil {
		return nil, nil, err
	}
	if answerKey, err = s.Export(answerContext, 32); err != nil {
		return nil, nil, err
	}
	data = binary.BigEndian.AppendUint16(append([]byte{version}, enc...), uint16(len(sealedHead)))
	return append(append(data, sealedHead...), sealedBody...), answerKey, nil
}

// Opened is a request whose head was opened.
type Opened struct {
	Head      Head
	ID        string // different for each request
	AnswerKey []byte
	r         *hpke.Recipient
}

// Open reads the head of a request for route, and nothing after it. An error of r that is not its end is given back.
func (k *Key) Open(route string, r io.Reader) (*Opened, error) {
	read := func(b []byte) error {
		_, err := io.ReadFull(r, b)
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return ErrNotSealed
		}
		return err
	}
	var start [1 + encSize + 2]byte
	if err := read(start[:]); err != nil {
		return nil, err
	}
	enc, n := start[1:1+encSize], int(binary.BigEndian.Uint16(start[1+encSize:]))
	if start[0] != version || n > maxHead {
		return nil, ErrNotSealed
	}
	head := make([]byte, n)
	if err := read(head); err != nil {
		return nil, err
	}
	rec, err := hpke.NewRecipient(enc, k.private, hpke.HKDFSHA256(), hpke.AES256GCM(), info(route))
	if err != nil {
		return nil, ErrNotSealed
	}
	plain, err := rec.Open(nil, head)
	if err != nil {
		return nil, ErrNotSealed
	}
	o := &Opened{ID: text.EncodeToString(enc), r: rec}
	if json.Unmarshal(plain, &o.Head) != nil {
		return nil, ErrNotSealed
	}
	if o.AnswerKey, err = rec.Export(answerContext, 32); err != nil {
		return nil, err
	}
	return o, nil
}

// Body reads the rest of the request from r, at most most bytes of text. It can be called once.
func (o *Opened) Body(r io.Reader, most int64) ([]byte, error) {
	var b bytes.Buffer
	n, err := b.ReadFrom(io.LimitReader(r, most+tagSize+1))
	if err != nil {
		return nil, err
	}
	if n > most+tagSize {
		return nil, ErrTooLarge
	}
	plain, err := o.r.Open(nil, b.Bytes())
	if err != nil {
		return nil, ErrNotSealed
	}
	return plain, nil
}

func gcm(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	// the nonce is random and comes first: a request that is repeated after a restart gets a second answer with
	// the same key
	return cipher.NewGCMWithRandomNonce(block)
}

// Answer seals plain as the answer to the request that answerKey, from Opened, belongs to.
func Answer(answerKey, plain []byte) []byte {
	g, err := gcm(answerKey)
	if err != nil {
		panic(err) // the key has 32 bytes
	}
	return g.Seal(nil, nil, plain, nil)
}

// OpenAnswer opens an answer with the key that Request gave.
func OpenAnswer(answerKey, data []byte) ([]byte, error) {
	g, err := gcm(answerKey)
	if err != nil {
		return nil, err
	}
	plain, err := g.Open(nil, nil, data, nil)
	if err != nil {
		return nil, ErrNotSealed
	}
	return plain, nil
}
