package bind

import (
	"strings"
	"testing"

	"bindhole/engine/internal/statedir"
)

// A zone can be named like a file of the configuration, and two such files can have the same
// name in two directories. Their backups must stay apart.
func TestBackupNamesStayApart(t *testing.T) {
	names := map[string]bool{}
	long := "/" + strings.Repeat("a", 300) + "/named.conf"
	for _, path := range []string{"/named.conf", "/etc/bind/named.conf", "/srv/named.conf", long} {
		name := statedir.BackupName(path)
		if _, err := zoneName(name); err == nil {
			t.Errorf("%s: a zone can have the name %q", path, name)
		}
		if !strings.HasSuffix(name, "named.conf") || len(name) > 201 {
			t.Errorf("%s: the name is %q", path, name)
		}
		names[name] = true
	}
	if len(names) != 4 {
		t.Errorf("the names are %v", names)
	}
}

// Changes of named.conf must not remove the history of a zone "named.conf".
func TestZoneNamedLikeAConfigFile(t *testing.T) {
	s := testZones(t)
	s.StateDir.Keep, s.Conf.StateDir.Keep = 2, 2
	writeFile(t, s.Conf.Path, "include \""+s.Conf.ZoneConf+"\";\noptions {\n};\n")
	if _, err := s.Create(t.Context(), "named.conf", testSOA, 3600, testRecords); err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"a A 192.0.2.1", "b A 192.0.2.2"} {
		if _, err := s.add(t, "named.conf", line); err != nil {
			t.Fatal(err)
		}
	}
	for _, recursion := range []string{"true", "false", "true"} {
		values := parseValues(t, `{"recursion": `+recursion+`}`)
		if _, err := s.Conf.SetOptions(t.Context(), values); err != nil {
			t.Fatal(err)
		}
	}

	h, err := s.History("named.conf", "")
	if err != nil || len(h.Versions) != 2 {
		t.Errorf("the zone has %d versions, %v", len(h.Versions), err)
	}
}
