package bind

import (
	"slices"
	"strings"
)

// The functions in this file change the text of a file of named.conf. They keep
// all that a change is not about: other statements, comments, and the layout.
// New text looks like what is next to it.

// wholeLines returns the place of the lines that a statement is on. It returns
// false if there is something else on them, other than a comment behind it.
func wholeLines(text string, st statement) (start, end int, ok bool) {
	start = strings.LastIndexByte(text[:st.start], '\n') + 1
	if strings.Trim(text[start:st.start], " \t") != "" {
		return 0, 0, false
	}
	end, ok = nextLine(text, st.end)
	return start, end, ok
}

// nextLine returns where the next line starts. It returns false if something
// other than blanks and comments comes before that.
func nextLine(text string, pos int) (start int, ok bool) {
	for pos < len(text) {
		n := commentLen(text[pos:])
		switch c := text[pos]; {
		case c == '\n':
			return pos + 1, true
		case n == 0 && c != ' ' && c != '\t' && c != '\r':
			return 0, false
		}
		pos += max(n, 1)
	}
	return pos, true
}

func lineEnd(text string) string {
	if strings.Contains(text, "\r\n") {
		return "\r\n"
	}
	return "\n"
}

// removeStatement deletes a statement, and its lines if nothing else is on them.
func removeStatement(text string, st statement) string {
	if start, end, ok := wholeLines(text, st); ok {
		return text[:start] + text[end:]
	}
	before, after := text[:st.start], text[st.end:]
	if rest := strings.TrimRight(before, " \t"); !strings.HasSuffix(rest, "\n") {
		return rest + after
	}
	return before + strings.TrimLeft(after, " \t")
}

// insertAfter adds statements behind the place pos, in the style of their neighbour
// there: each on a line of its own, or all on the same line.
func insertAfter(text string, pos int, neighbour statement, added ...string) string {
	before, after := " ", ";"
	if start, _, ok := wholeLines(text, neighbour); ok {
		pos, _ = nextLine(text, pos)
		before, after = text[start:neighbour.start], ";"+lineEnd(text)
	}
	var b strings.Builder
	b.WriteString(text[:pos])
	for _, st := range added {
		b.WriteString(before + st + after)
	}
	b.WriteString(text[pos:])
	return b.String()
}

// insertFirst adds a statement to a block that has none.
func insertFirst(text string, block part, added string) string {
	brace := block.end - 1
	start := strings.LastIndexByte(text[:brace], '\n') + 1
	if indent := text[start:brace]; strings.Trim(indent, " \t") == "" {
		return text[:start] + indent + "\t" + added + ";" + lineEnd(text) + text[start:]
	}
	return strings.TrimRight(text[:brace], " \t") + " " + added + "; " + text[brace:]
}

// appendTo adds a statement at the end of a block.
func appendTo(text string, block part, added string) string {
	if n := len(block.block); n > 0 {
		last := block.block[n-1]
		return insertAfter(text, last.end, last, added)
	}
	return insertFirst(text, block, added)
}

// changeList turns the elements of a list into others. Those that stay keep their
// place in the text, and so the comments next to them.
func changeList(text string, list part, want []string) string {
	old := list.block
	if len(old) == 0 {
		if len(want) == 0 {
			return text
		}
		return insertFirst(text, list, strings.Join(want, "; "))
	}
	have := make([]string, len(old))
	for i, st := range old {
		have[i] = st.String()
	}

	// What to add before each old element that stays, or behind the last one.
	added := make([][]string, len(old)+1)
	removed := make([]bool, len(old))
	i, j := 0, 0
	remove := func() {
		removed[i] = true
		added[i+1], added[i] = added[i], nil
		i++
	}
	for i < len(have) && j < len(want) {
		later := slices.Index(want[j:], have[i]) // so many new ones come first
		skip := slices.Index(have[i:], want[j])  // or so many old ones go away
		switch {
		case later == 0:
			i++
			j++
		case later < 0 || skip > 0 && skip < later:
			remove()
		default:
			added[i] = append(added[i], want[j])
			j++
		}
	}
	for i < len(have) {
		remove()
	}
	added[i] = append(added[i], want[j:]...)

	// From the back to the front, so that the places of the others stay right.
	for i := len(old); i >= 0; i-- {
		pos, neighbour := list.start+1, old[0]
		if i > 0 {
			pos, neighbour = old[i-1].end, old[i-1]
		}
		if added[i] != nil {
			text = insertAfter(text, pos, neighbour, added[i]...)
		}
		if i > 0 && removed[i-1] {
			text = removeStatement(text, old[i-1])
		}
	}
	return text
}

// replacePart writes something else in the place of a word.
func replacePart(text string, p part, word string) string {
	return text[:p.start] + word + text[p.end:]
}

// sameExcept tells whether two lists have the same statements, apart from those
// that a change is about.
func sameExcept(a, b []statement, changed func(statement) bool) bool {
	texts := func(list []statement) (texts []string) {
		for _, st := range list {
			if !changed(st) {
				texts = append(texts, st.String())
			}
		}
		return texts
	}
	return slices.Equal(texts(a), texts(b))
}
