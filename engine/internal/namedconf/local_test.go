package namedconf

import (
	"path/filepath"
	"testing"
)

func TestLocalAddress(t *testing.T) {
	for options, want := range map[string]string{
		"":                                      "127.0.0.1:53",
		"listen-on { any; };":                   "127.0.0.1:53",
		"listen-on port 5353 { localhost; };":   "127.0.0.1:5353",
		"listen-on { 192.0.2.1; };":             "192.0.2.1:53",
		"listen-on { !127.0.0.1; 192.0.2.1; };": "192.0.2.1:53",
		"listen-on port 54 { 127.0.0.0/8; };":   "127.0.0.1:54",
		"listen-on { 10.0.0.0/8; };":            "[::1]:53",
		"listen-on { none; };":                  "[::1]:53",
		"listen-on { none; }; listen-on-v6 port 55 { any; };":         "[::1]:55",
		"listen-on { none; }; listen-on-v6 { 2001:db8::1; };":         "[2001:db8::1]:53",
		"listen-on { none; }; listen-on-v6 { none; };":                "127.0.0.1:53",
		"listen-on port 1 { any; }; listen-on port 2 { 127.0.0.1; };": "127.0.0.1:53",
	} {
		c := &Conf{Path: filepath.Join(t.TempDir(), "named.conf")}
		writeFile(t, c.Path, "options { "+options+" };\n")
		if got := c.LocalAddress().String(); got != want {
			t.Errorf("%s: got %s, want %s", options, got, want)
		}
	}
	missing := &Conf{Path: "/nonexistent/named.conf"}
	if got := missing.LocalAddress().String(); got != "127.0.0.1:53" {
		t.Errorf("without a file: got %s", got)
	}
}
