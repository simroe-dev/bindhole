package bind

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// fakeCheckconf runs testdata/fake-checkconf.sh, which rejects "reject me",
// missing files and duplicate zones.
func fakeCheckconf(t *testing.T) Checkconf {
	t.Helper()
	path, err := filepath.Abs("testdata/fake-checkconf.sh")
	if err != nil {
		t.Fatal(err)
	}
	return Checkconf{Path: path}
}

// testConf returns a named.conf that only includes bindhole's empty file, in a
// directory with nothing else.
func testConf(t *testing.T) *NamedConf {
	t.Helper()
	dir := t.TempDir()
	c := &NamedConf{
		Path:      filepath.Join(dir, "named.conf"),
		ZoneConf:  filepath.Join(dir, "named.conf.bindhole"),
		StateDir:  StateDir{Dir: filepath.Join(dir, "state")},
		Checkconf: fakeCheckconf(t),
	}
	writeFile(t, c.Path, "include \""+c.ZoneConf+"\";\n")
	writeFile(t, c.ZoneConf, "")
	return c
}

var backupStamp = regexp.MustCompile(`-20\d{6}T\d{6}\.\d{6}Z$`)

// wantBackups wants the content of each backup by its file's name.
func wantBackups(t *testing.T, dir StateDir, want map[string]string) {
	t.Helper()
	got := map[string]string{}
	for _, name := range files(t, filepath.Join(dir.Dir, "backups")) {
		got[backupStamp.ReplaceAllString(name, "")] += read(t, filepath.Join(dir.Dir, "backups", name))
	}
	if !maps.Equal(got, want) {
		t.Errorf("the backups are\n%q\nwant\n%q", got, want)
	}
}

func apply(ch *confChange, err error) error {
	if err != nil {
		return err
	}
	defer ch.discard()
	return ch.commit(context.Background())
}

func TestAddZone(t *testing.T) {
	const statement = "zone \"b.test\" {\n\ttype primary;\n\tfile \"/zones/b.test.zone\";\n};\n"
	for before, want := range map[string]string{
		"":     statement,
		"// x": "// x\n" + statement,
		"zone \"a.test\" { type primary; file \"a\"; };\n\n": "zone \"a.test\" { type primary; file \"a\"; };\n\n" + statement,
		// The statement can be there already if the zone file was lost.
		statement: statement,
		"ZONE b.Test. IN { file \"/zones/b.test.zone\"; type master; }; // x": "ZONE b.Test. IN { file \"/zones/b.test.zone\"; type master; }; // x",
		// another zone, though it has the same file
		"zone \"a.test\" { file \"/zones/b.test.zone\"; };\n": "zone \"a.test\" { file \"/zones/b.test.zone\"; };\n" + statement,
	} {
		c := testConf(t)
		writeFile(t, c.ZoneConf, before)
		if err := os.MkdirAll(c.StateDir.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := apply(c.addZone(t.Context(), "b.test", "/zones/b.test.zone")); err != nil {
			t.Errorf("%s: %v", before, err)
		}
		if got := read(t, c.ZoneConf); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
		if before != want {
			wantBackups(t, c.StateDir, map[string]string{"named.conf.bindhole": before})
		} else {
			wantBackups(t, c.StateDir, nil)
		}
		wantLines(t, "files", files(t, filepath.Dir(c.Path)), []string{"named.conf", "named.conf.bindhole", "state"})
	}
}

func TestRemoveZone(t *testing.T) {
	for before, want := range map[string]string{
		"": "",
		"zone \"a.test\" {\n\tfile \"a\";\n};\nzone \"b.test\" {\n\tfile \"b\";\n}; // x\n\nzone \"c.test\" { file \"c\"; };\n": "zone \"a.test\" {\n\tfile \"a\";\n};\n\nzone \"c.test\" { file \"c\"; };\n",
		"Zone B.test. IN { file \"b\"; };\n":                          "",
		"zone a.b.test { }; zone b.test { }; zone \"test\" { };":      "zone a.b.test { }; zone \"test\" { };",
		"zone b.test { };\nzone b.test. CH { };\n// zone b.test { };": "// zone b.test { };",
		"zone a.test { };\nzone b.test { }; // x":                     "zone a.test { };\n",
		"acl b.test { any; };\nzone;\nzone { b.test; };\n":            "acl b.test { any; };\nzone;\nzone { b.test; };\n",
	} {
		c := testConf(t)
		writeFile(t, c.ZoneConf, before)
		if err := os.MkdirAll(c.StateDir.Dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := apply(c.removeZone(t.Context(), "b.test")); err != nil {
			t.Errorf("%s: %v", before, err)
		}
		if got := read(t, c.ZoneConf); got != want {
			t.Errorf("got\n%s\nwant\n%s", got, want)
		}
	}
}

// When a statement is somewhere else, bindhole leaves it to the admin.
func TestZoneElsewhere(t *testing.T) {
	s := testZones(t)
	c := s.Conf
	other := filepath.Join(filepath.Dir(c.Path), "other.conf")
	writeFile(t, other, "// my zones\nzone \"example.test\" {\n\tfile \"x\";\n};\n")
	writeFile(t, c.Path, "include \""+c.ZoneConf+"\";\ninclude \""+other+"\";\n")
	writeFile(t, c.ZoneConf, "zone \"b.test\" { file \"b\"; };\n")

	_, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords)
	wantError(t, "create", err, ConfigRejected, "named would not accept this configuration: "+other+
		":2: zone 'example.test': already exists previous definition: "+c.ZoneConf+":2.")
	_, err = s.Create(t.Context(), "b.test", testSOA, 3600, testRecords) // which has another file
	wantError(t, "create b.test", err, ConfigRejected, c.ZoneConf+":2: zone 'b.test': already exists previous definition: "+c.ZoneConf+":1.")
	wantLines(t, "zones", files(t, s.Dir), nil)

	path := s.put(t, "example.test", head)
	_, err = s.Delete(t.Context(), "example.test")
	wantError(t, "delete", err, ConfigUnsupported,
		`named.conf has a statement for the zone "example.test" outside of `+c.ZoneConf+". Remove it by hand first.")
	if got := read(t, path); got != head {
		t.Errorf("the zone is\n%s", got)
	}
	if got := read(t, c.ZoneConf); got != "zone \"b.test\" { file \"b\"; };\n" {
		t.Errorf("the statements are\n%s", got)
	}
	wantBackups(t, c.StateDir, nil)
	wantLines(t, "files", files(t, filepath.Dir(c.Path)), []string{"named.conf", "named.conf.bindhole", "other.conf", "state", "zones"})
	wantLines(t, "state", files(t, c.StateDir.Dir), []string{"lock", "zone-locks"})
}

// The admin has to add one line to named.conf. Until then, nothing changes.
func TestZoneConfIsNotIncluded(t *testing.T) {
	s := testZones(t)
	c := s.Conf
	writeFile(t, c.Path, "// nothing\n")
	s.put(t, "old.test", head)
	message := c.Path + " does not include bindhole's file with the zones. Add this line to it: include \"" + c.ZoneConf + "\";"
	for _, name := range []string{"the file is there", "the file is missing"} {
		_, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords)
		wantError(t, name+": create", err, ConfigUnsupported, message)
		_, err = s.Delete(t.Context(), "old.test")
		wantError(t, name+": delete", err, ConfigUnsupported, message)
		wantLines(t, name, files(t, s.Dir), []string{"old.test.zone"})

		// The line must not break named, so the file has to be there by then.
		wantLines(t, name+": files", files(t, filepath.Dir(c.Path)), []string{"named.conf", "named.conf.bindhole", "state", "zones"})
		if err := os.Remove(c.ZoneConf); err != nil {
			t.Fatal(err)
		}
	}

	writeFile(t, c.Path, "include \""+c.ZoneConf+"\";\n")
	if _, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords); err != nil {
		t.Fatal(err)
	}
	want := "// bindhole adds a statement here for each new zone, and removes it with the zone.\n" +
		zoneStatement("example.test", s.File("example.test"), "\n\t", "\n") + "\n"
	if got := read(t, c.ZoneConf); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := mode(t, c.ZoneConf); got != 0o644 { // named is another user
		t.Errorf("the mode of the file is %v", got)
	}
}

// The installer adds the line, and the uninstaller can remove it.
func TestAddAndRemoveInclude(t *testing.T) {
	const comment = "// bindhole adds a statement here for each new zone, and removes it with the zone.\n"
	for before, want := range map[string]string{
		"":                           "LINE\n",
		"options { };\n":             "options { };\nLINE\n",
		"options { };":               "options { };\nLINE\n",
		"options { };\n\n// the end": "options { };\n\n// the end\nLINE\n",
		"options { };\r\n":           "options { };\r\nLINE\r\n",
	} {
		for _, name := range []string{"named.conf", "local.conf"} {
			c := testConf(t)
			dir := filepath.Dir(c.Path)
			line := "include \"" + c.ZoneConf + "\";"
			path := filepath.Join(dir, name)
			names := []string{"named.conf", "named.conf.bindhole", "state"}
			if path != c.Path {
				writeFile(t, c.Path, "include \""+path+"\";\n")
				names = append([]string{"local.conf"}, names...)
			}
			writeFile(t, path, before)
			if err := errors.Join(os.Chmod(path, 0o640), os.Remove(c.ZoneConf)); err != nil {
				t.Fatal(err)
			}

			added, err := c.AddInclude(t.Context(), path)
			if err != nil || !added {
				t.Errorf("%s %q: got %v, %v", name, before, added, err)
			}
			if got := read(t, path); got != strings.ReplaceAll(want, "LINE", line) {
				t.Errorf("%s: got\n%s\nwant\n%s", name, got, want)
			}
			if got := mode(t, path); got != 0o640 { // there can be keys in it
				t.Errorf("%s: the mode is %v", name, got)
			}
			if got := read(t, c.ZoneConf); got != comment { // without it, named would not start
				t.Errorf("%s: bindhole's own file is\n%s", name, got)
			}
			wantBackups(t, c.StateDir, map[string]string{name: before})

			// The second time, nothing happens.
			if added, err := c.AddInclude(t.Context(), path); err != nil || added {
				t.Errorf("%s, again: got %v, %v", name, added, err)
			}
			wantBackups(t, c.StateDir, map[string]string{name: before})

			after := strings.ReplaceAll(want, "LINE\n", "")
			after = strings.ReplaceAll(after, "LINE\r\n", "")
			if got, err := c.RemoveInclude(t.Context()); err != nil || got != path {
				t.Errorf("remove from %s: got %q, %v", name, got, err)
			}
			if got := read(t, path); got != after {
				t.Errorf("%s: got\n%s\nwant\n%s", name, got, after)
			}
			if got, err := c.RemoveInclude(t.Context()); err != nil || got != "" {
				t.Errorf("remove from %s, again: got %q, %v", name, got, err)
			}
			wantLines(t, "files", files(t, dir), names)
			wantLines(t, "state", files(t, c.StateDir.Dir), []string{"backups", "lock"})
		}
	}
}

// In these cases, named.conf stays as it is.
func TestAddIncludeRefuses(t *testing.T) {
	c := testConf(t)
	dir := filepath.Dir(c.Path)
	other := filepath.Join(dir, "other.conf")
	writeFile(t, other, "// not a part of it\n")
	check := func(what, conf, path, key, message string) {
		t.Helper()
		writeFile(t, c.Path, conf)
		added, err := c.AddInclude(t.Context(), path)
		wantError(t, what, err, key, message)
		if got := read(t, c.Path); added || got != conf {
			t.Errorf("%s: got %v, and the file is\n%s", what, added, got)
		}
		wantLines(t, what+": files", files(t, dir), []string{"named.conf", "named.conf.bindhole", "other.conf", "state"})
		wantBackups(t, c.StateDir, nil)
	}
	check("another file", "// x\n", other, ConfigUnsupported, c.Path+" does not include "+other+".")
	check("maybe another file", "include \"rest/*.conf\";\n", other, ConfigUnsupported,
		c.Path+" does not include "+other+". But it might be in a part that bindhole has not seen: "+
			"bindhole does not follow include \"rest/*.conf\" in "+c.Path+", only a full path.")
	check("named.conf is broken", "options {\n", c.Path, ConfigUnsupported, "bindhole cannot read "+c.Path+": line 1: ")
	check("named does not like it", "// reject me\n", c.Path, ConfigRejected, c.Path+":1: unknown option 'reject me'")

	// The zone is in both files, so named would not start.
	writeFile(t, c.ZoneConf, "zone \"a.test\" { file \"a\"; };\n")
	check("a zone is there twice", "zone \"a.test\" { file \"a\"; };\n", c.Path, ConfigRejected,
		c.ZoneConf+":1: zone 'a.test': already exists previous definition: "+c.Path+":1.")

	writeFile(t, c.Path, "// x\n")
	if added, err := c.AddInclude(t.Context(), filepath.Join(dir, "missing")); added || !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a missing file: got %v, %v", added, err)
	}
}

func TestRemoveIncludeRefuses(t *testing.T) {
	c := testConf(t)
	dir := filepath.Dir(c.Path)
	line := "include \"" + c.ZoneConf + "\";\n"
	local := filepath.Join(dir, "local.conf")
	link := filepath.Join(dir, "link.conf")
	if err := os.Symlink(c.ZoneConf, link); err != nil {
		t.Fatal(err)
	}
	check := func(what, conf, message string) {
		t.Helper()
		writeFile(t, c.Path, conf)
		path, err := c.RemoveInclude(t.Context())
		wantError(t, what, err, ConfigUnsupported, message)
		if got := read(t, c.Path); path != "" || got != conf {
			t.Errorf("%s: got %q, and the file is\n%s", what, path, got)
		}
		wantBackups(t, c.StateDir, nil)
	}
	byHand := "The way " + c.Path + " includes " + c.ZoneConf + ", bindhole cannot change that. Do it by hand."
	writeFile(t, local, line)
	check("in a view", "view v {\n\t"+line+"};\n", byHand)
	check("twice", line+line, byHand)
	check("twice, with another path", line+"include \""+link+"\";\n", byHand)
	check("in two files", line+"include \""+local+"\";\n", "bindhole cannot change that. Do it by hand.")

	// This is not only about zones that bindhole made.
	writeFile(t, c.ZoneConf, "// nothing\nzone \"a.test\" { type secondary; };\n")
	check("there is a zone", line, "There are still statements in "+c.ZoneConf+", which named would not see any more.")

	// But the path can be a symlink, and other includes do not matter.
	writeFile(t, c.ZoneConf, "// nothing\n")
	writeFile(t, local, "// nothing\n")
	writeFile(t, c.Path, "include \""+local+"\";\nINCLUDE \""+link+"\"; // x\noptions { };\n")
	if path, err := c.RemoveInclude(t.Context()); err != nil || path != c.Path {
		t.Errorf("a symlink: got %q, %v", path, err)
	}
	if got := read(t, c.Path); got != "include \""+local+"\";\noptions { };\n" {
		t.Errorf("a symlink: got\n%s", got)
	}
}

// The line can be where bindhole cannot see it, and the file is still in use.
func TestRemoveIncludeThatMayBeUnseen(t *testing.T) {
	c := testConf(t)
	writeFile(t, c.Path, "include \"rest/*.conf\";\n")
	path, err := c.RemoveInclude(t.Context())
	wantError(t, "unseen", err, ConfigUnsupported, "bindhole cannot find where "+c.Path+" includes "+c.ZoneConf+".")
	if path != "" {
		t.Errorf("got %q", path)
	}
}

// The way from named.conf to bindhole's file can be long.
func TestZoneConfInIncludes(t *testing.T) {
	c := testConf(t)
	dir := filepath.Dir(c.Path)
	path := func(name string) string { return filepath.Join(dir, name) }
	if err := os.Symlink("named.conf.bindhole", path("link.conf")); err != nil {
		t.Fatal(err)
	}
	texts := map[string]string{
		"named.conf": "// secret\ninclude \"" + path("a.conf") + "\"; // first\ninclude \"" + path("[a].conf") + "\";\ninclude \"" + path("b.conf") + "\";\n",
		"a.conf":     "acl a { any; };\n",
		"[a].conf":   "// bindhole does not read this, as the name is a pattern\n",
		"b.conf":     "view v {\n\tzone \"x.test\" { file \"x\"; };\n\tinclude \"" + path("link.conf") + "\";\n\tzone \"c.test\" { file \"c\"; };\n};\n",
	}
	for name, text := range texts {
		writeFile(t, path(name), text)
	}
	if err := os.MkdirAll(c.StateDir.Dir, 0o755); err != nil {
		t.Fatal(err)
	}

	ch, err := c.addZone(t.Context(), "b.test", "/zones/b.test.zone")
	if err != nil {
		t.Fatal(err)
	}
	wantLines(t, "the zones with the change", ch.zones, []string{"x.test IN _default primary", "b.test IN _default primary", "c.test IN _default primary"})
	if got := read(t, c.ZoneConf); got != "" {
		t.Errorf("it is there before the commit: %s", got)
	}
	if err := apply(ch, err); err != nil {
		t.Error(err)
	}
	if got := read(t, c.ZoneConf); got != zoneStatement("b.test", "/zones/b.test.zone", "\n\t", "\n")+"\n" {
		t.Errorf("got\n%s", got)
	}

	// The check works with copies, but the message has the real paths.
	_, err = c.addZone(t.Context(), "c.test", "/zones/c.test.zone")
	wantError(t, "add c.test", err, ConfigRejected, "named would not accept this configuration: "+path("b.conf")+
		":4: zone 'c.test': already exists previous definition: "+c.ZoneConf+":5.")

	for name, text := range texts {
		if got := read(t, path(name)); got != text {
			t.Errorf("%s has changed:\n%s", name, got)
		}
	}
	wantLines(t, "files", files(t, dir), []string{"[a].conf", "a.conf", "b.conf", "link.conf", "named.conf", "named.conf.bindhole", "state"})
	wantLines(t, "state", files(t, c.StateDir.Dir), []string{"backups"})
}

func refusal(message string) func(error) bool {
	return func(err error) bool {
		refused, ok := errors.AsType[*Error](err)
		// Exemption: compares message text, as it is what the web UI shows.
		return ok && refused.Key == ConfigUnsupported && strings.Contains(refused.Message, message)
	}
}

func noSuchFile(prefix string) func(error) bool {
	return func(err error) bool {
		failed, ok := errors.AsType[*fs.PathError](err)
		return ok && errors.Is(err, fs.ErrNotExist) && strings.HasPrefix(failed.Path, prefix)
	}
}

// Without one of the files, bindhole cannot add or remove a statement.
func TestBrokenFiles(t *testing.T) {
	s := testZones(t)
	c := s.Conf
	dir := filepath.Dir(c.Path)
	s.put(t, "old.test", head)
	check := func(what string, is func(error) bool) {
		t.Helper()
		_, create := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords)
		_, remove := s.Delete(t.Context(), "old.test")
		for _, err := range []error{create, remove} {
			if !is(err) {
				t.Errorf("%s: got %v", what, err)
			}
		}
		wantLines(t, what+": zones", files(t, s.Dir), []string{"old.test.zone"})
	}
	writeFile(t, c.ZoneConf, "zone {\n")
	check("bindhole's file is broken", refusal(
		"bindhole cannot read "+c.ZoneConf+": line 1: a brace without its counterpart."))
	writeFile(t, c.ZoneConf, "")
	writeFile(t, c.Path, "\n}\n")
	check("named.conf is broken", refusal(
		"bindhole cannot read "+c.Path+": line 2: a brace without its counterpart."))
	if err := errors.Join(os.Remove(c.Path), os.Remove(c.ZoneConf)); err != nil {
		t.Fatal(err)
	}

	// bindhole makes its own file if it can, but not without a check.
	checkconf := c.Checkconf
	c.Checkconf.Path = "/nonexistent/named-checkconf"
	check("there is no named-checkconf", noSuchFile("/nonexistent/named-checkconf"))
	wantLines(t, "files", files(t, dir), []string{"state", "zones"})
	c.Checkconf = checkconf
	check("there is no named.conf", noSuchFile(c.Path))
	wantLines(t, "files", files(t, dir), []string{"named.conf.bindhole", "state", "zones"})
	c.ZoneConf = filepath.Join(dir, "missing", "zones.conf")
	prefix := filepath.Join(dir, "missing") + "/.bindhole-"
	check("there is no directory for the file", noSuchFile(prefix))
}

// The copies for the check can have keys in them. There are only as many as the
// check needs.
func TestCheckIsPrivate(t *testing.T) {
	c := testConf(t)
	other := filepath.Join(filepath.Dir(c.Path), "other.conf")
	writeFile(t, other, "// x\n")
	writeFile(t, c.Path, "include \""+other+"\";\n"+read(t, c.Path))
	if err := os.MkdirAll(c.StateDir.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	c.Checkconf.Path = script(t, `stat -c %a "$2" "$(dirname "$2")"; ls -A "$(dirname "$2")" | wc -l; exit 1`).Path
	_, err := c.addZone(t.Context(), "b.test", "/zones/b.test.zone")
	wantError(t, "modes and number", err, ConfigRejected, ": 600; 700; 1.")
}

func TestLoadConf(t *testing.T) {
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	for name, text := range map[string]string{
		"root": "include \"" + path("a") + "\"; view v { include \"" + path("b") + "\"; }; include \"" + path("a") + "\";",
		"a":    "a;",
		"b":    "include \"" + path("a") + "\"; include \"" + path("c") + "\"; b;",
		"c":    "include \"" + path("link") + "\"; c;",
	} {
		writeFile(t, path(name), text)
	}
	if err := os.Symlink("b", path("link")); err != nil {
		t.Fatal(err)
	}
	c, err := loadConf(path("root"))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range c.all() {
		got = append(got, filepath.Base(f.path))
	}
	wantLines(t, "files", got, []string{"root", "a", "b", "a", "c", "a"})
	wantError(t, "missing", c.missing("X."), ConfigUnsupported,
		"X. But it might be in a part that bindhole has not seen: "+path("b")+" includes itself.")
	if err := os.Remove(path("c")); err != nil {
		t.Fatal(err)
	}
	if c, err = loadConf(path("root")); err != nil || len(c.all()) != 5 {
		t.Errorf("without a file that is included: got %v, %v", c, err)
	}

	for name, want := range map[string]error{
		"": errNotRegular, "x": fs.ErrNotExist, "x\n": fs.ErrNotExist,
	} {
		if _, err := loadConf(path(name)); !errors.Is(err, want) {
			t.Errorf("%q: got %v", name, err)
		}
	}
}

func TestCheckStart(t *testing.T) {
	c := testConf(t)
	if err := errors.Join(c.Check(t.Context()), c.CheckStart(t.Context())); err != nil {
		t.Error(err)
	}
	c.Checkconf.Path = script(t, `echo "$#: $*"; exit 1`).Path
	wantError(t, "check", c.Check(t.Context()), ConfigRejected, ": 1: "+c.Path+".")
	wantError(t, "check before a start", c.CheckStart(t.Context()), ConfigRejected, ": 2: -z "+c.Path+".")
}

func TestZoneNotes(t *testing.T) {
	c := testConf(t)
	note := func(want ...string) {
		t.Helper()
		wantLines(t, "notes", c.zoneNotes(t.Context(), "b.test", "/zones/b.test.zone"), want)
	}
	missing := "named does not know this zone. Add this line to " + c.ZoneConf + `: zone "b.test" { type primary; file "/zones/b.test.zone"; };`
	note(missing)
	writeFile(t, c.ZoneConf, "zone \"a.b.test\" { };\nzone \"test\" { };\n")
	note(missing)

	// The line from the note works, also in another file.
	writeFile(t, c.Path, missing[strings.Index(missing, "zone \""):]+"\n")
	note()
	writeFile(t, c.Path, "reject me\n")
	note("named would not accept this configuration: " + c.Path + ":1: unknown option 'reject me'.")
	c.Checkconf.Path = "/nonexistent/named-checkconf"
	note("named-checkconf: fork/exec /nonexistent/named-checkconf: no such file or directory")
}

// BIND 9.18 and 9.20 show the zones like this.
func TestIsListed(t *testing.T) {
	list := []string{"/etc/named.conf:3: option 'x' is deprecated", ". IN _default hint", "B.Test. IN _default master", "c.test IN my view primary",
		"d.test CH _bind primary", "e.test IN b in-view my view"}
	for zone, want := range map[string]bool{"b.test": true, "c.test": true, "e.test": true, "": true, "d.test": false, "test": false, "a.b.test": false} {
		if got := isListed(list, zone); got != want {
			t.Errorf("%s: got %v", zone, got)
		}
	}
	if isListed(nil, "b.test") {
		t.Error("there is a zone in an empty list")
	}
}
