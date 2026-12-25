package namedconf

import (
	"slices"
	"testing"
)

func TestMentioned(t *testing.T) {
	c := testConf(t)
	extra := c.Path + ".extra"
	writeFile(t, extra, `view "all" { zone "b.test" { file "/srv/b.zone"; }; };`)
	writeFile(t, c.Path, `include "`+extra+`";
options { directory "/var/cache/bind"; pid-file "/var/run/named.pid"; };
logging { channel log { file "/var/log/named.log"; }; };
zone "a.test" { type primary; file "relative.zone"; };
key "k" { algorithm hmac-sha256; secret "/not+a+path="; };
`)
	got, err := c.Mentioned()
	if err != nil {
		t.Fatal(err)
	}
	slices.Sort(got)
	got = slices.Compact(got)
	// Files that named only writes do not count, and nor does a secret that looks like one.
	want := []string{"/srv/b.zone", "/var/cache/bind", c.Path, extra}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
}
