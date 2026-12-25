package bind

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"bindhole/engine/internal/refusal"
)

// When a statement is somewhere else, bindhole leaves it to the admin.
func TestZoneElsewhere(t *testing.T) {
	s := testZones(t)
	c := s.Conf
	other := filepath.Join(filepath.Dir(c.Path), "other.conf")
	writeFile(t, other, "// my zones\nzone \"example.test\" {\n\tfile \"x\";\n};\n")
	writeFile(t, c.Path, "include \""+c.ZoneConf+"\";\ninclude \""+other+"\";\n")
	writeFile(t, c.ZoneConf, "zone \"b.test\" { file \"b\"; };\n")

	_, err := s.Create(t.Context(), "example.test", testSOA, 3600, testRecords)
	wantError(t, "create", err, refusal.ConfigRejected, "named would not accept this configuration: "+other+
		":2: zone 'example.test': already exists previous definition: "+c.ZoneConf+":2.")
	_, err = s.Create(t.Context(), "b.test", testSOA, 3600, testRecords) // which has another file
	wantError(t, "create b.test", err, refusal.ConfigRejected, c.ZoneConf+":2: zone 'b.test': already exists previous definition: "+c.ZoneConf+":1.")
	wantLines(t, "zones", files(t, s.Dir), nil)

	path := s.put(t, "example.test", head)
	_, err = s.Delete(t.Context(), "example.test")
	wantError(t, "delete", err, refusal.ConfigUnsupported,
		`named.conf has a statement for the zone "example.test" outside of `+c.ZoneConf+". Remove it by hand first.")
	if got := read(t, path); got != head {
		t.Errorf("the zone is\n%s", got)
	}
	if got := read(t, c.ZoneConf); got != "zone \"b.test\" { file \"b\"; };\n" {
		t.Errorf("the statements are\n%s", got)
	}
	wantBackups(t, c.StateDir, nil)
	wantLines(t, "files", files(t, filepath.Dir(c.Path)), []string{"named.conf", "named.conf.bindhole", "other.conf", "state", "zones"})
	wantLines(t, "state", files(t, c.StateDir.Path), []string{"lock", "zone-locks"})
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
		wantError(t, name+": create", err, refusal.ConfigUnsupported, message)
		_, err = s.Delete(t.Context(), "old.test")
		wantError(t, name+": delete", err, refusal.ConfigUnsupported, message)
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
		"zone \"example.test\" {\n\ttype primary;\n\tfile \"" + s.File("example.test") + "\";\n};\n"
	if got := read(t, c.ZoneConf); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
	if got := mode(t, c.ZoneConf); got != 0o644 { // named is another user
		t.Errorf("the mode of the file is %v", got)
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
	check("bindhole's file is broken", configRefused(
		"bindhole cannot read "+c.ZoneConf+": line 1: a brace without its counterpart."))
	writeFile(t, c.ZoneConf, "")
	writeFile(t, c.Path, "\n}\n")
	check("named.conf is broken", configRefused(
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
