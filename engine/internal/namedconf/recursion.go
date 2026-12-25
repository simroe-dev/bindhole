package namedconf

import (
	"slices"
	"strings"
)

const allowRecursion = "allow-recursion"

// ownNetworks is BIND's default for allow-recursion, but only as long as allow-query is not set
// either. Else BIND looks up names of other zones for all who may ask, which often is everyone.
var ownNetworks = []string{"localnets", "localhost"}

const openWarning = "BIND looks up names of other zones for everyone. Attackers use such servers to flood others. " +
	"Set recursion to no, or limit it with allow-recursion."

// openBy returns the option that has BIND look up names of other zones for everyone, or "". A
// view can still differ, and the names of ACLs do not say whom they have.
func openBy(options []statement) string {
	named := func(name string) (statement, bool) {
		i := slices.IndexFunc(options, func(st statement) bool { return st.keyword() == name })
		if i < 0 {
			return statement{}, false
		}
		return options[i], true
	}
	if st, ok := named("recursion"); ok && len(st.parts) == 2 {
		if on, known := parseBool(st.parts[1].text); known && !on {
			return ""
		}
	}
	// BIND takes the first of these that is set.
	for _, name := range []string{allowRecursion, "allow-query-cache", "allow-query"} {
		if st, ok := named(name); ok {
			if letsInAll(st.parts[len(st.parts)-1].block) {
				return name
			}
			return ""
		}
	}
	return ""
}

// letsInAll goes by the first element that is for everyone, as the first one that fits decides.
func letsInAll(addresses []statement) bool {
	for _, st := range addresses {
		if letsInAll(st.parts[0].block) {
			return true
		}
		switch element := strings.ToLower(strings.Trim(st.String(), `"`)); {
		case element == "none" || element == "!any":
			return false
		case element == "any" || strings.HasSuffix(element, "/0") && element[0] != '!':
			return true
		}
	}
	return false
}
