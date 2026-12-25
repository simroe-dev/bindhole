package namedconf

import (
	"testing"

	"bindhole/engine/internal/refusal"
)

func TestCheckconfAdvisesOnAMissingFile(t *testing.T) {
	c := testConf(t)
	writeFile(t, c.Path, "include \"/nonexistent/zones.conf\";\n")
	c.Checkconf.Missing = "Run the installer again."
	err := c.Check(t.Context())
	wantError(t, "check", err, refusal.ConfigRejected, "file not found. Run the installer again.")
}
