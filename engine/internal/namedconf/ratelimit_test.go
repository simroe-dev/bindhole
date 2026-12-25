package namedconf

import (
	"testing"

	"bindhole/engine/internal/refusal"
)

func readRateOf(t *testing.T, statements string) (value string, readOnly bool) {
	t.Helper()
	c := &confFile{statements: mustParseConf(t, "options { "+statements+" };")}
	block, _ := optionsBlock(c.statements)
	o := c.readOptions(block)
	_, readOnly = o.ReadOnly["rate-limit"]
	return jsonOf(t, o.Values["rate-limit"]), readOnly
}

func TestReadRateLimit(t *testing.T) {
	for text, want := range map[string]string{
		"rate-limit { responses-per-second 10; };":                                               `{"responses_per_second":10,"log_only":false}`,
		"RATE-LIMIT { window 5; Log-Only YES; responses-per-second 0; exempt-clients { x; }; };": `{"responses_per_second":0,"log_only":true}`,
		"rate-limit { };": `{"responses_per_second":0,"log_only":false}`,
	} {
		if got, readOnly := readRateOf(t, text); got != want || readOnly {
			t.Errorf("%s: got %s, read-only %t, want %s", text, got, readOnly, want)
		}
	}
	for _, text := range []string{
		"rate-limit { responses-per-second 10; nxdomains-per-second 5; };",
		"rate-limit { responses-per-second 10; responses-per-second 5; };",
		"rate-limit { log-only yes; log-only no; };",
		"rate-limit { responses-per-second 010; };",
		"rate-limit { responses-per-second; };",
		"rate-limit { log-only maybe; };",
		"rate-limit { }; rate-limit { };",
	} {
		if got, readOnly := readRateOf(t, text); !readOnly {
			t.Errorf("%s: got %s, want it read-only", text, got)
		}
	}
}

func TestChangeRateLimit(t *testing.T) {
	for _, tc := range []struct{ name, value, before, after string }{
		{"a new one", `{"responses_per_second": 10}`,
			"options {\n\trecursion no;\n};\n",
			"options {\n\trecursion no;\n\trate-limit { responses-per-second 10; };\n};\n"},
		{"a new one that only logs", `{"responses_per_second": 5, "log_only": true}`,
			"options { };",
			"options { rate-limit { responses-per-second 5; log-only yes; }; };"},
		{"the rest stays", `{"responses_per_second": 20, "log_only": true}`,
			"options {\n\trate-limit {\n\t\twindow 5; // a\n\t\tresponses-per-second 5 ; /* b */\n\t};\n};\n",
			"options {\n\trate-limit {\n\t\twindow 5; // a\n\t\tresponses-per-second 20 ; /* b */\n" +
				"\t\tlog-only yes;\n\t};\n};\n"},
		{"log-only off", `{"responses_per_second": 5}`,
			"options { rate-limit { log-only yes; responses-per-second 5; }; };",
			"options { rate-limit { log-only no; responses-per-second 5; }; };"},
		{"a block without a rate", `{"responses_per_second": 5}`,
			"options { rate-limit { }; };",
			"options { rate-limit { responses-per-second 5; }; };"},
		{"removed with all of it", "null",
			"options {\n\trate-limit {\n\t\twindow 5;\n\t};\n\trecursion no;\n};\n",
			"options {\n\trecursion no;\n};\n"},
	} {
		next, changes, err := change(t, tc.before, `{"rate-limit": `+tc.value+`}`)
		if err != nil || next != tc.after || len(changes) != 1 {
			t.Errorf("%s: got %q, %q, %v\nwant %q", tc.name, next, changes, err, tc.after)
		}
	}
}

func TestRateLimitRejects(t *testing.T) {
	const shape = `Wrong rate-limit: it must look like {"responses_per_second": 10}, or be null.`
	const size = "Wrong rate-limit: responses_per_second must be from 1 to 1000."
	for value, message := range map[string]string{
		`10`:                             shape,
		`{"responses_per_second": "10"}`: shape,
		`{"responses_per_second": -1}`:   shape,
		`{"responses_per_second": 10, "slip": 2}`: shape,
		`{}`: size,
		`{"responses_per_second": 0, "log_only": true}`: size,
		`{"responses_per_second": 1001}`:                size,
	} {
		_, _, err := change(t, "options { };", `{"rate-limit": `+value+`}`)
		wantError(t, value, err, refusal.InvalidOption, message)
	}
	const limitsMore = "options { rate-limit { responses-per-second 5; all-per-second 9; }; };"
	_, _, err := change(t, limitsMore, `{"rate-limit": null}`)
	wantError(t, "another rate", err, refusal.OptionReadOnly, "all-per-second 9")
}
