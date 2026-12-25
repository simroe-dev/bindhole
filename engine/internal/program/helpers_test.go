package program

import (
	"encoding/json"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bindhole/engine/internal/refusal"
)

func jsonOf(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// wantError checks that bindhole refuses something for the right reason.
// Exemption: compares message text, as the web UI shows the message to the user.
func wantError(t *testing.T, what string, err error, key, message string) {
	t.Helper()
	refused, ok := errors.AsType[*refusal.Error](err)
	if !ok || refused.Key != key || !strings.Contains(refused.Message, message) {
		t.Errorf("%s:\ngot  %v\nwant %s: %s", what, err, key, message)
	}
}

func wantLines(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s:\ngot  %s\nwant %s", what, strings.Join(got, "\n     "), strings.Join(want, "\n     "))
	}
}

// fakeCheckconf runs testdata/fake-checkconf.sh, which rejects "reject me",
// missing files and duplicate zones.
func fakeCheckconf(t *testing.T) Checkconf {
	t.Helper()
	path, err := filepath.Abs("../bind/testdata/fake-checkconf.sh")
	if err != nil {
		t.Fatal(err)
	}
	return Checkconf{Path: path}
}
