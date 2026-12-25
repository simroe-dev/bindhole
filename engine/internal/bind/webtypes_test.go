package bind

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"bindhole/engine/internal/golden"
)

// The record types for the web UI, which has to edit the same ones with as many values. A
// test of the UI compares them with those of web/src/lib/records.ts.
func TestRecordTypesForTheWebUI(t *testing.T) {
	var b strings.Builder
	b.WriteString("// The record types of the engine, written by make web-answers. Do not edit.\n\n" +
		"export const engineRecordTypes: Record<\n" +
		"  string,\n  { fields: number; repeats: boolean }\n> = {\n")
	for _, name := range slices.Sorted(maps.Keys(fields)) {
		if name == "SOA" {
			continue // its values are the settings of the zone
		}
		_, repeat := repeats[name]
		fmt.Fprintf(&b, "  %s: { fields: %d, repeats: %t },\n", name, len(fields[name]), repeat)
	}
	b.WriteString("};\n")
	golden.Check(t, "../../../web/tests/record-types.ts", b.String())
}
