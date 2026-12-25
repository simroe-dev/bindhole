package bind

import (
	"reflect"
	"testing"

	"bindhole/engine/internal/refusal"
)

func TestZoneDefaults(t *testing.T) {
	s := testZones(t)
	d, err := s.Defaults()
	if err != nil {
		t.Fatal(err)
	}
	builtIn := ZoneDefaults{NameServers: []string{}, DefaultTTL: 3600, Refresh: 14400,
		Retry: 3600, Expire: 1209600, Minimum: 3600}
	if !reflect.DeepEqual(d, builtIn) {
		t.Errorf("got %+v, want %+v", d, builtIn)
	}
	d.NameServers = []string{"ns1.example.net.", "ns2.example.net."}
	d.RName, d.DefaultTTL = "admin.example.net.", 600
	if err := s.SetDefaults(d); err != nil {
		t.Fatal(err)
	}
	if got, err := s.Defaults(); err != nil || !reflect.DeepEqual(got, d) {
		t.Errorf("got %+v, %v, want %+v", got, err, d)
	}
}

func TestZoneDefaultsRefused(t *testing.T) {
	s := testZones(t)
	for message, change := range map[string]func(*ZoneDefaults){
		"full name of ns1": func(d *ZoneDefaults) { d.NameServers = []string{"ns1"} },
		"full name of .":   func(d *ZoneDefaults) { d.NameServers = []string{"."} },
		"there twice":      func(d *ZoneDefaults) { d.NameServers = []string{"ns.a.", "NS.A."} },
		"the mail address": func(d *ZoneDefaults) { d.RName = "admin" },
		"must not be more": func(d *ZoneDefaults) { d.DefaultTTL = 1 << 31 },
	} {
		d, err := s.Defaults()
		if err != nil {
			t.Fatal(err)
		}
		change(&d)
		wantError(t, message, s.SetDefaults(d), refusal.InvalidZone, message)
	}
}

func TestDefaultNameServers(t *testing.T) {
	d := ZoneDefaults{NameServers: []string{"ns1.example.net."}}
	a := rr("www A 192.0.2.1")
	got := lines(d.WithNameServers("example.test", []Record{a}))
	want := []string{"@ NS ns1.example.net.", "www A 192.0.2.1"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, want %q", got, want)
	}
	for _, own := range []Record{rr("@ NS ns.example.com."), rr("Example.TEST. ns ns.example.com.")} {
		records := []Record{a, own}
		if got := d.WithNameServers("example.test.", records); !reflect.DeepEqual(got, records) {
			t.Errorf("with %v: %q", own, lines(got))
		}
	}
	if got := (ZoneDefaults{}).WithNameServers("example.test", []Record{a}); len(got) != 1 {
		t.Errorf("without defaults: %q", lines(got))
	}
}
