package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"bindhole/engine/internal/auth"
)

func newHash(t *testing.T) auth.Hash {
	t.Helper()
	var h auth.Hash
	if err := h.UnmarshalText([]byte(testHash)); err != nil {
		t.Fatal(err)
	}
	return h
}

func TestSavePasswordHash(t *testing.T) {
	for _, tc := range []struct{ name, before, after string }{
		{
			"replaces only the value",
			"# main config\nlisten = \"127.0.0.1:8087\"\n\n[auth]\n# set with: bindhole password\n  password_hash   =  \"\"   # argon2id\nsession_timeout = \"1h\"\n\n[bind]\nrndc = \"/usr/sbin/rndc\"\n",
			"# main config\nlisten = \"127.0.0.1:8087\"\n\n[auth]\n# set with: bindhole password\n  password_hash   =  \"HASH\"   # argon2id\nsession_timeout = \"1h\"\n\n[bind]\nrndc = \"/usr/sbin/rndc\"\n",
		},
		{
			"replaces an old hash",
			"[auth]\npassword_hash = \"$argon2id$v=19$m=64,t=1,p=1$b3RoZXJzYWx0$bIKRw3Ua1pluirFy81fnppmR01EnUxY3hLEBwbWxBG8\"\n",
			"[auth]\npassword_hash = \"HASH\"\n",
		},
		{
			"replaces a literal string",
			"[auth]\npassword_hash = ''\n",
			"[auth]\npassword_hash = \"HASH\"\n",
		},
		{
			"ignores a commented key",
			"[auth]\n# password_hash = \"\"\ntoken_file = \"/t\"\n",
			"[auth]\npassword_hash = \"HASH\"\n# password_hash = \"\"\ntoken_file = \"/t\"\n",
		},
		{
			"adds the key to its table",
			"[bind]\nrndc = \"/r\"\n\n  [ auth ] # login\ntoken_file = \"/t\"\n",
			"[bind]\nrndc = \"/r\"\n\n  [ auth ] # login\npassword_hash = \"HASH\"\ntoken_file = \"/t\"\n",
		},
		{
			"adds the key after a last line without newline",
			"[auth]",
			"[auth]\npassword_hash = \"HASH\"\n",
		},
		{
			"adds the table",
			"listen = \"127.0.0.1:8087\"",
			"listen = \"127.0.0.1:8087\"\n\n[auth]\npassword_hash = \"HASH\"\n",
		},
		{
			"fills an empty file",
			"",
			"\n[auth]\npassword_hash = \"HASH\"\n",
		},
		{
			"keeps Windows line ends",
			"[auth]\r\npassword_hash = \"\"\r\nsession_timeout = \"1h\"\r\n",
			"[auth]\r\npassword_hash = \"HASH\"\r\nsession_timeout = \"1h\"\r\n",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeConfig(t, tc.before)
			if err := os.Chmod(path, 0o644); err != nil {
				t.Fatal(err)
			}
			if err := SavePasswordHash(path, auth.Admin, newHash(t)); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if want := strings.ReplaceAll(tc.after, "HASH", testHash); string(got) != want {
				t.Errorf("got:\n%s\nwant:\n%s", got, want)
			}
			if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0o600 {
				t.Errorf("the file is %v, %v; want mode 600", info.Mode(), err)
			}
			files, err := os.ReadDir(filepath.Dir(path))
			if err != nil {
				t.Fatal(err)
			}
			if len(files) != 1 {
				t.Errorf("leftover files: %v", files)
			}
		})
	}
}

// The key of the viewer ends like that of the admin, and each has to keep its own value.
func TestSaveViewerHash(t *testing.T) {
	path := writeConfig(t, "[auth]\npassword_hash = \"\"\n")
	if err := SavePasswordHash(path, auth.Viewer, newHash(t)); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.Auth.PasswordHash.IsSet() || !cfg.Auth.ViewerHash.Matches("correct horse") {
		t.Errorf("got %+v, %v", cfg.Auth, err)
	}
	if err := SavePasswordHash(path, auth.Viewer, auth.Hash{}); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(path); err != nil || cfg.Auth.ViewerHash.IsSet() {
		t.Errorf("after the removal: %+v, %v", cfg.Auth, err)
	}
}

// A failed edit must leave the file as it was.
func TestSavePasswordHashRefuses(t *testing.T) {
	for name, text := range map[string]string{
		"dotted key":        "auth.password_hash = \"\"\n",
		"dotted table":      "auth.token_file = \"/t\"\n",
		"inline table":      "auth = { password_hash = \"\" }\n",
		"quoted key":        "[auth]\n\"password_hash\" = \"\"\n",
		"quoted table":      "[\"auth\"]\npassword_hash = \"\"\n",
		"multi-line string": "[auth]\npassword_hash = \"\"\"\"\"\"\n",
		"broken file":       "[auth\npassword_hash = \"\"\n",
		"unknown key":       "[auth]\npassword_hash = \"\"\ncolour = 1\n",
	} {
		path := writeConfig(t, text)
		if err := SavePasswordHash(path, auth.Admin, newHash(t)); err == nil {
			got, readErr := os.ReadFile(path)
			t.Errorf("%s: no error, the file is now %q, %v", name, got, readErr)
			continue
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != text {
			t.Errorf("%s: the file changed to %q, %v", name, got, err)
		}
		files, err := os.ReadDir(filepath.Dir(path))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if len(files) != 1 {
			t.Errorf("%s: leftover files: %v", name, files)
		}
	}
}

func TestSavePasswordHashFollowsSymlink(t *testing.T) {
	target := writeConfig(t, "[auth]\n")
	link := filepath.Join(t.TempDir(), "link.conf")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	if err := SavePasswordHash(link, auth.Admin, newHash(t)); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("the link is now %v, %v", info.Mode(), err)
	}
	cfg, err := Load(target)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Auth.PasswordHash.String() != testHash {
		t.Error("the target of the link did not change")
	}
}

func TestSaveWeb(t *testing.T) {
	for name, tc := range map[string]struct{ before, after string }{
		"the values, and not a comment": {
			"listen = \"0.0.0.0:8087\"  # web\ntls = false\ntls_port = 8443\n\n[auth]\npassword_hash = \"\"\n",
			"listen = \"0.0.0.0:80\"  # web\ntls = true\ntls_port = 443\n\n[auth]\npassword_hash = \"\"\n",
		},
		"missing keys go after listen": {
			"# c\nlisten = \"0.0.0.0:8087\"\n\n[bind]\nserial = \"date\"\n",
			"# c\nlisten = \"0.0.0.0:80\"\ntls = true\ntls_port = 443\n\n[bind]\nserial = \"date\"\n",
		},
		"without listen, before the first table": {
			"[auth]\npassword_hash = \"\"\n",
			"listen = \"0.0.0.0:80\"\ntls = true\ntls_port = 443\n[auth]\npassword_hash = \"\"\n",
		},
		"an empty file": {"", "listen = \"0.0.0.0:80\"\ntls = true\ntls_port = 443\n"},
		"no newline at the end": {
			"listen = \"0.0.0.0:8087\"",
			"listen = \"0.0.0.0:80\"\ntls = true\ntls_port = 443\n",
		},
		"a commented out key stays": {
			"# tls = true\nlisten = '[::]:8087'\n",
			"# tls = true\nlisten = \"0.0.0.0:80\"\ntls = true\ntls_port = 443\n",
		},
	} {
		path := writeConfig(t, tc.before)
		cfg, err := Load(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		cfg.Listen, cfg.TLS, cfg.TLSPort = "0.0.0.0:80", true, 443
		if err := SaveWeb(path, cfg); err != nil {
			t.Errorf("%s: %v", name, err)
		}
		if got, err := os.ReadFile(path); err != nil || string(got) != tc.after {
			t.Errorf("%s: got %q, %v, want %q", name, got, err, tc.after)
		}
	}
}

// A layout that the edit cannot handle stays as it is.
func TestSaveWebRefuses(t *testing.T) {
	const text = "\"listen\" = \"0.0.0.0:8087\"\n" // a quoted key, which a new line would repeat
	path := writeConfig(t, text)
	err := SaveWeb(path, Config{Listen: "0.0.0.0:80", TLS: true, TLSPort: 443})
	if err == nil || !strings.Contains(err.Error(), "cannot change the web settings") {
		t.Errorf("got %v", err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != text {
		t.Errorf("the file is now %q, %v", got, err)
	}
}
