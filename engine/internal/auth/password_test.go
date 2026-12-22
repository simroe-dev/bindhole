package auth

import (
	"strings"
	"testing"
)

func parseHash(t *testing.T, s string) Hash {
	t.Helper()
	var h Hash
	if err := h.UnmarshalText([]byte(s)); err != nil {
		t.Fatalf("%s: %v", s, err)
	}
	return h
}

func TestNewHash(t *testing.T) {
	h := NewHash("correct horse")
	if want := "$argon2id$v=19$m=65536,t=3,p=4$"; !strings.HasPrefix(h.String(), want) {
		t.Errorf("hash is %s, want prefix %s", h, want)
	}
	if h.String() == NewHash("correct horse").String() {
		t.Error("two hashes of one password are equal, so the salt is not random")
	}
	h = parseHash(t, h.String())
	if !h.Matches("correct horse") {
		t.Error("the right password does not match")
	}
	for _, wrong := range []string{"", "correct", "correct horse ", "Correct horse"} {
		if h.Matches(wrong) {
			t.Errorf("wrong password %q matches", wrong)
		}
	}
}

// The hashes come from the reference implementation, for example:
// printf %s 'correct horse' | argon2 somesaltsomesalt -id -t 3 -m 16 -p 4 -e
func TestHashFromArgon2Command(t *testing.T) {
	for _, s := range []string{
		"$argon2id$v=19$m=65536,t=3,p=4$c29tZXNhbHRzb21lc2FsdA$7YbYS2w24dSTBgFeLZ/Pp5pFxLjWTXyOMrr1Ld8BcEI",
		"$argon2id$v=19$m=19456,t=2,p=1$c2FsdHNhbHQ$DLVJkmsHIcee/OGE73/Zeg35ycOSGMnj",
	} {
		h := parseHash(t, s)
		if h.String() != s {
			t.Errorf("%s turned into %s", s, h)
		}
		if !h.Matches("correct horse") {
			t.Errorf("%s: the right password does not match", s)
		}
		if h.Matches("wrong horse") {
			t.Errorf("%s: a wrong password matches", s)
		}
	}
}

func TestNoHash(t *testing.T) {
	h := parseHash(t, "")
	if h.IsSet() || h.String() != "" {
		t.Errorf("the empty hash is %q, set: %v", h, h.IsSet())
	}
	if h.Matches("") {
		t.Error("the empty password matches although no password is set")
	}
}

func TestHashRejects(t *testing.T) {
	const salt, key = "c29tZXNhbHRzb21lc2FsdA", "bIKRw3Ua1pluirFy81fnppmR01EnUxY3hLEBwbWxBG8"
	parseHash(t, "$argon2id$v=19$m=64,t=1,p=1$"+salt+"$"+key) // the valid form

	for name, s := range map[string]string{
		"plain password":     "hunter2-hunter2",
		"other algorithm":    "$argon2i$v=19$m=64,t=1,p=1$" + salt + "$" + key,
		"other version":      "$argon2id$v=16$m=64,t=1,p=1$" + salt + "$" + key,
		"no key":             "$argon2id$v=19$m=64,t=1,p=1$" + salt,
		"empty key":          "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$",
		"short key":          "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$AAAA",
		"short salt":         "$argon2id$v=19$m=64,t=1,p=1$AAAA$" + key,
		"broken base64":      "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key[:42] + "!",
		"padded base64":      "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key + "=",
		"text after":         "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key + "\n",
		"text before":        " $argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key,
		"text after cost":    "$argon2id$v=19$m=64,t=1,p=1,x=1$" + salt + "$" + key,
		"no cost":            "$argon2id$v=19$$" + salt + "$" + key,
		"zero passes":        "$argon2id$v=19$m=64,t=0,p=1$" + salt + "$" + key,
		"zero threads":       "$argon2id$v=19$m=64,t=1,p=0$" + salt + "$" + key,
		"too many threads":   "$argon2id$v=19$m=64,t=1,p=256$" + salt + "$" + key,
		"too little memory":  "$argon2id$v=19$m=7,t=1,p=1$" + salt + "$" + key,
		"4 TiB of memory":    "$argon2id$v=19$m=4294967295,t=1,p=1$" + salt + "$" + key,
		"a billion passes":   "$argon2id$v=19$m=64,t=1000000000,p=1$" + salt + "$" + key,
		"number overflow":    "$argon2id$v=19$m=99999999999999999999,t=1,p=1$" + salt + "$" + key,
		"negative parameter": "$argon2id$v=19$m=64,t=-1,p=1$" + salt + "$" + key,
	} {
		h := NewHash("unchanged")
		before := h.String()
		err := h.UnmarshalText([]byte(s))
		if err == nil {
			t.Errorf("%s: %q was accepted", name, s)
			continue
		}
		if h.String() != before {
			t.Errorf("%s: the hash changed in spite of the error", name)
		}
		// Exemption: looks at message text, as it must not repeat a password.
		if strings.Contains(err.Error(), "hunter2") {
			t.Errorf("%s: the error repeats the value: %v", name, err)
		}
	}
}
