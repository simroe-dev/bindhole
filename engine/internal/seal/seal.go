// Package seal seals the messages between the servers of a cluster with their keys, and reads
// and writes the join string that a new server starts with.
package seal

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/crypto/nacl/box"
)

const (
	keySize   = 32
	nonceSize = 24
	prefix    = "bindhole-join:" // of a join string
)

// Keys is the key pair of a server. Only the public half leaves it.
type Keys struct {
	Public  []byte `json:"public"`
	Private []byte `json:"private"`
}

// NewKeys returns a fresh pair, as each server and each join has its own.
func NewKeys() (Keys, error) {
	public, private, err := box.GenerateKey(rand.Reader)
	if err != nil {
		return Keys{}, fmt.Errorf("make keys: %w", err)
	}
	return Keys{Public: public[:], Private: private[:]}, nil
}

// Seal returns plain as only the holder of the private key of to can read it, who also learns
// that it comes from k.
func (k Keys) Seal(to, plain []byte) ([]byte, error) {
	peer, own, err := k.pair(to)
	if err != nil {
		return nil, err
	}
	var nonce [nonceSize]byte
	rand.Read(nonce[:]) // never returns an error
	return box.Seal(nonce[:], plain, &nonce, peer, own), nil
}

// Open reads what from sealed for k.
func (k Keys) Open(from, sealed []byte) ([]byte, error) {
	peer, own, err := k.pair(from)
	if err != nil {
		return nil, err
	}
	var nonce [nonceSize]byte
	if n := copy(nonce[:], sealed); n == nonceSize {
		if plain, ok := box.Open(nil, sealed[n:], &nonce, peer, own); ok {
			return plain, nil
		}
	}
	return nil, errors.New("the message is not from that server, or not for this one")
}

// pair turns the public key of another server and the own private one into the form of box.
func (k Keys) pair(other []byte) (peer, own *[keySize]byte, err error) {
	if len(other) != keySize || len(k.Private) != keySize {
		return nil, nil, errors.New("a key of a server does not have 32 bytes")
	}
	return (*[keySize]byte)(other), (*[keySize]byte)(k.Private), nil
}

// NewToken returns the secret that lets one new server join.
func NewToken() string { return rand.Text() }

// TokenHash is what is kept of a token, so that the state does not give it away.
func TokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// CertHash names a TLS certificate, so that the other servers can trust a self-signed one.
func CertHash(der []byte) []byte {
	sum := sha256.Sum256(der)
	return sum[:]
}

// Invite is what a join string holds.
type Invite struct {
	URL   string `json:"u"`           // of the inviting server
	Key   []byte `json:"k"`           // its public key
	Token string `json:"t"`           // that lets the new server in
	Cert  []byte `json:"c,omitempty"` // of its TLS certificate, see CertHash
}

// String writes the invite as one word, to be copied to the new server.
func (i Invite) String() string {
	data, _ := json.Marshal(i) // cannot fail for text and bytes
	return prefix + base64.RawURLEncoding.EncodeToString(data)
}

// ParseInvite reads what Invite.String wrote.
func ParseInvite(text string) (Invite, error) {
	bad := errors.New("this is not a join string of bindhole")
	encoded, ok := strings.CutPrefix(strings.TrimSpace(text), prefix)
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if !ok || err != nil {
		return Invite{}, bad
	}
	var invite Invite
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&invite); err != nil {
		return Invite{}, bad
	}
	if len(invite.Key) != keySize || invite.Token == "" ||
		len(invite.Cert) != 0 && len(invite.Cert) != sha256.Size {
		return Invite{}, bad
	}
	if invite.URL, err = CheckURL(invite.URL); err != nil {
		return Invite{}, fmt.Errorf("%w: %w", bad, err)
	}
	return invite, nil
}

// CheckURL returns the address of a server without a trailing slash. Only https is allowed,
// and nothing but a host and port, so that a join string cannot send a server elsewhere.
func CheckURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	bare := err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil &&
		u.Opaque == "" && (u.Path == "" || u.Path == "/") && u.RawQuery == "" && u.Fragment == ""
	if !bare {
		return "", fmt.Errorf("%q is not an address like https://ns1.example.com:8443", raw)
	}
	return "https://" + u.Host, nil
}
