package bind

import (
	"testing"

	"bindhole/engine/internal/refusal"
)

// A query takes a name of the zone and a type that bindhole knows, and nothing else.
func TestQuestion(t *testing.T) {
	if name, rrtype, err := Question("example.test", "www", "a"); name != "www.example.test." ||
		rrtype != "A" || err != nil {
		t.Errorf("got %q %q %v", name, rrtype, err)
	}
	for _, tc := range []struct{ name, rtype, message string }{
		{"www", "ANY", `bindhole cannot ask for the type "ANY".`},
		{"www.example.net.", "A", "Wrong name: "},
		{"-x", "A", "Wrong name: "},
		{"", "A", "Wrong name: "},
	} {
		_, _, err := Question("example.test", tc.name, tc.rtype)
		wantError(t, tc.name+" "+tc.rtype, err, refusal.InvalidRecord, tc.message)
	}
}
