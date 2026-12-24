package seal

import (
	"bytes"
	"slices"
	"testing"
)

func keys(t *testing.T) Keys {
	t.Helper()
	k, err := NewKeys()
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func TestSealOpensForTheAddresseeOnly(t *testing.T) {
	sender, receiver, stranger := keys(t), keys(t), keys(t)
	plain := []byte("hello from ns1")
	sealed, err := sender.Seal(receiver.Public, plain)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := receiver.Open(sender.Public, sealed); err != nil || !bytes.Equal(got, plain) {
		t.Fatalf("opened %q, %v", got, err)
	}
	changed := slices.Clone(sealed)
	changed[len(changed)-1] ^= 1
	for name, tc := range map[string]struct {
		by     Keys
		from   []byte
		sealed []byte
	}{
		"a third server":     {stranger, sender.Public, sealed},
		"another sender":     {receiver, stranger.Public, sealed},
		"a changed byte":     {receiver, sender.Public, changed},
		"shorter than nonce": {receiver, sender.Public, sealed[:nonceSize-1]},
		"nothing":            {receiver, sender.Public, nil},
	} {
		if got, err := tc.by.Open(tc.from, tc.sealed); err == nil {
			t.Errorf("%s: opened %q", name, got)
		}
	}
}

func TestKeysOfTheWrongSize(t *testing.T) {
	good := keys(t)
	if _, err := good.Seal(good.Public[1:], []byte("hi")); err == nil {
		t.Error("sealed for a key of 31 bytes")
	}
	short := Keys{Public: good.Public, Private: good.Private[1:]}
	if _, err := short.Seal(good.Public, []byte("hi")); err == nil {
		t.Error("sealed with a key of 31 bytes")
	}
}

func TestParseInviteReadsBackString(t *testing.T) {
	key := keys(t).Public
	for _, invite := range []Invite{
		{URL: "https://ns1:8443/", Key: key, Token: NewToken(), Cert: CertHash([]byte("der"))},
		{URL: "https://ns1:8443", Key: key, Token: NewToken()},
	} {
		got, err := ParseInvite(invite.String() + "\n")
		if err != nil {
			t.Fatal(err)
		}
		if got.URL != "https://ns1:8443" || got.Token != invite.Token ||
			!bytes.Equal(got.Key, key) || !bytes.Equal(got.Cert, invite.Cert) {
			t.Errorf("read %+v, wrote %+v", got, invite)
		}
	}
}

func TestParseInviteRejects(t *testing.T) {
	key := keys(t).Public
	for name, text := range map[string]string{
		"nonsense":       "nonsense",
		"bad base64":     prefix + "!!!",
		"no token":       Invite{URL: "https://ns1:8443", Key: key}.String(),
		"a short key":    Invite{URL: "https://ns1:8443", Key: key[1:], Token: "t"}.String(),
		"an http server": Invite{URL: "http://ns1:8080", Key: key, Token: "t"}.String(),
		"a path":         Invite{URL: "https://ns1/api", Key: key, Token: "t"}.String(),
	} {
		if got, err := ParseInvite(text); err == nil {
			t.Errorf("%s: read %+v", name, got)
		}
	}
}

func TestCheckURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://ns1:8443":    "https://ns1:8443",
		"https://[::1]:8443/": "https://[::1]:8443",
		"http://ns1":          "",
		"https://user@ns1":    "",
		"https://ns1/path":    "",
		"https://ns1?x=1":     "",
		"ns1:8443":            "",
	} {
		got, err := CheckURL(raw)
		if got != want || (err == nil) != (want != "") {
			t.Errorf("CheckURL(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
}
