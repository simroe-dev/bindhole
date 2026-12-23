// Package auth holds what bindholed accepts as proof of identity: the web
// password, browser sessions and the API token of the CLI.
package auth

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime/debug"
	"strings"
	"sync"

	"golang.org/x/crypto/argon2"
)

// RFC 9106's second recommended option, for machines that cannot spare 2 GiB
// per login.
const (
	hashTime    = 3
	hashMemory  = 64 * 1024 // KiB
	hashThreads = 4
	saltSize    = 16
	keySize     = 32
)

// A typo in the config file must not make a login slow or use up memory.
const (
	maxHashTime   = 64
	maxHashMemory = 1024 * 1024 // KiB
)

// hashing lets one computation run at a time: each takes 64 MiB, so a few
// parallel logins could exhaust a small server.
var hashing sync.Mutex

// The value is not part of the message: it may be a plain-text password.
var errHashFormat = errors.New("not an argon2id hash, expected $argon2id$v=19$m=...,t=...,p=...$salt$key")

// Hash is an argon2id password hash. The zero value means that no password is
// set.
type Hash struct {
	time, memory uint32
	threads      uint8
	salt, key    []byte
}

// NewHash turns a password into what the config file stores.
func NewHash(password string) Hash {
	h := Hash{time: hashTime, memory: hashMemory, threads: hashThreads, salt: make([]byte, saltSize)}
	rand.Read(h.salt) // never returns an error
	h.key = h.derive(password, keySize)
	return h
}

// IsSet reports whether there is a web password; else only the token works.
func (h Hash) IsSet() bool { return len(h.key) > 0 }

// Matches reports whether password is the one that was hashed.
func (h Hash) Matches(password string) bool {
	return h.IsSet() && subtle.ConstantTimeCompare(h.derive(password, len(h.key)), h.key) == 1
}

func (h Hash) derive(password string, size int) []byte {
	hashing.Lock()
	defer hashing.Unlock()
	// Return the memory at once, or what earlier logins used adds up to
	// several times the need of one.
	defer debug.FreeOSMemory()
	return argon2.IDKey([]byte(password), h.salt, h.time, h.memory, h.threads, uint32(size))
}

// String returns the form that the argon2 command prints, or "" without a
// password.
func (h Hash) String() string {
	if !h.IsSet() {
		return ""
	}
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s", argon2.Version,
		h.memory, h.time, h.threads, b64.EncodeToString(h.salt), b64.EncodeToString(h.key))
}

// MarshalText writes the form that String returns, for bindholed's worker, which
// hands the settings to the web UI's process.
func (h Hash) MarshalText() ([]byte, error) { return []byte(h.String()), nil }

// UnmarshalText reads the form that String returns, so that a config struct
// can hold a Hash.
func (h *Hash) UnmarshalText(text []byte) error {
	s := string(text)
	if s == "" {
		*h = Hash{}
		return nil
	}
	parts := strings.Split(s, "$")
	if len(parts) != 6 {
		return errHashFormat
	}
	var parsed Hash
	_, costErr := fmt.Sscanf(parts[3], "m=%d,t=%d,p=%d", &parsed.memory, &parsed.time, &parsed.threads)
	salt, saltErr := base64.RawStdEncoding.DecodeString(parts[4])
	key, keyErr := base64.RawStdEncoding.DecodeString(parts[5])
	parsed.salt, parsed.key = salt, key
	// Sscanf and the decoder let some malformed input pass; a round trip
	// catches all of it, a wrong algorithm included.
	if costErr != nil || saltErr != nil || keyErr != nil || parsed.String() != s {
		return errHashFormat
	}
	if parsed.time < 1 || parsed.time > maxHashTime || parsed.threads < 1 ||
		parsed.memory < 8*uint32(parsed.threads) || parsed.memory > maxHashMemory ||
		len(salt) < 8 || len(key) < 16 {
		return errors.New("argon2id hash with an unusable cost, salt or key length")
	}
	*h = parsed
	return nil
}
