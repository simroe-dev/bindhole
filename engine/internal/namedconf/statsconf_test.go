package namedconf

import (
	"slices"
	"strings"
	"testing"

	"bindhole/engine/internal/refusal"
)

const (
	statsZones = `zone "a.test" {
	type primary;
	file "/z/a.test.zone";
};
zone "b.test" { type primary; file "/z/b.test.zone"; zone-statistics none; };
zone "c.test" { type primary; file "/z/c.test.zone"; };
zone "e.test" { type primary; file "/z/e.test.zone"; zone-statistics full; };
`
	countedZones = `zone "a.test" {
	type primary;
	file "/z/a.test.zone";
	zone-statistics yes;
};
zone "b.test" { type primary; file "/z/b.test.zone"; zone-statistics none; };
zone "c.test" { type primary; file "/z/c.test.zone"; zone-statistics yes; };
zone "e.test" { type primary; file "/z/e.test.zone"; zone-statistics full; };
`
	channelOn9530 = `statistics-channels {
	inet 127.0.0.1 port 9530 allow { 127.0.0.1; };
};
`
)

func wantChannel(t *testing.T, c *Conf, port uint16, zones ...string) {
	t.Helper()
	got, counted, err := c.StatisticsChannel()
	if err != nil || got != port || !slices.Equal(counted, zones) {
		t.Errorf("the channel is %d %q, %v, want %d %q", got, counted, err, port, zones)
	}
}

func TestStatisticsOnAndOff(t *testing.T) {
	c := testConf(t)
	writeFile(t, c.ZoneConf, statsZones)
	wantChannel(t, c, 0, "e.test")

	if err := c.EnableStatistics(t.Context(), 9531); err != nil {
		t.Fatal(err)
	}
	// Again, with another port, which replaces the channel.
	if err := c.EnableStatistics(t.Context(), 9530); err != nil {
		t.Fatal(err)
	}
	if got := read(t, c.ZoneConf); got != countedZones+channelOn9530 {
		t.Errorf("with statistics:\n%s", got)
	}
	wantChannel(t, c, 9530, "a.test", "c.test", "e.test")

	if err := c.DisableStatistics(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got := read(t, c.ZoneConf); got != statsZones {
		t.Errorf("without statistics:\n%s", got)
	}
	wantChannel(t, c, 0, "e.test") // the admin's own setting stays
}

func TestNewZonesAreCounted(t *testing.T) {
	c := testConf(t)
	if err := c.EnableStatistics(t.Context(), 9530); err != nil {
		t.Fatal(err)
	}
	ch, err := c.AddZone(t.Context(), "d.test", "/z/d.test.zone")
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Discard()
	if err := ch.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	want := channelOn9530 + "zone \"d.test\" {\n\ttype primary;\n\tfile \"/z/d.test.zone\";\n" +
		"\tzone-statistics yes;\n};\n"
	if got := read(t, c.ZoneConf); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
	}
}

func TestStatisticsRefused(t *testing.T) {
	c := testConf(t)
	before := "// reject me\n" + statsZones
	writeFile(t, c.ZoneConf, before)
	err := c.EnableStatistics(t.Context(), 9530)
	wantError(t, "a configuration that named rejects", err, refusal.ConfigRejected, "reject me")
	if got := read(t, c.ZoneConf); got != before {
		t.Errorf("the file is\n%s", got)
	}
}

func TestRemoveIncludeWithStatistics(t *testing.T) {
	c := testConf(t)
	if err := c.EnableStatistics(t.Context(), 9530); err != nil {
		t.Fatal(err)
	}
	path, err := c.RemoveInclude(t.Context())
	if err != nil || path != c.Path {
		t.Fatalf("RemoveInclude: %q, %v", path, err)
	}
	if got := read(t, c.Path); strings.Contains(got, c.ZoneConf) {
		t.Errorf("named.conf is\n%s", got)
	}
}
