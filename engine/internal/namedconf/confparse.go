package namedconf

import (
	"fmt"
	"strings"

	"bindhole/engine/internal/refusal"
)

// statement is words and blocks up to a semicolon. As with zone files, the
// parser must never read a file differently than BIND: it rejects what it is
// not sure about.
type statement struct {
	start, end int // its place in the text of the file, with the semicolon
	parts      []part
}

// part is a word, a string in quotes, a block, or one of the characters ! and /.
type part struct {
	start, end int
	text       string      // as written in the file, empty for a block
	block      []statement // nil if this is no block
}

func badConf(line int, format string, args ...any) error {
	return refusal.New(refusal.ConfigUnsupported, "line %d: %s", line, fmt.Sprintf(format, args...))
}

// confScanner cuts a file of named.conf into statements.
type confScanner struct {
	text string
	pos  int
	line int
}

func parseConf(text string) ([]statement, error) {
	if i := strings.IndexByte(text, 0); i >= 0 {
		return nil, badConf(1+strings.Count(text[:i], "\n"), "this is not a text file")
	}
	s := confScanner{text: text, line: 1}
	list, err := s.statements()
	if err == nil && s.pos < len(text) {
		err = badConf(s.line, "a brace without its counterpart")
	}
	return list, err
}

func (s *confScanner) statements() ([]statement, error) {
	list := []statement{}
	for {
		if err := s.gap(); err != nil {
			return nil, err
		}
		if s.pos == len(s.text) || s.text[s.pos] == '}' {
			return list, nil
		}
		st, err := s.statement()
		if err != nil {
			return nil, err
		}
		list = append(list, st)
	}
}

func (s *confScanner) statement() (statement, error) {
	st := statement{start: s.pos}
	for {
		if err := s.gap(); err != nil {
			return st, err
		}
		if s.pos == len(s.text) || s.text[s.pos] == '}' {
			return st, badConf(s.line, "a statement without a semicolon")
		}
		if s.text[s.pos] == ';' {
			if st.parts == nil {
				return st, badConf(s.line, "a semicolon without a statement")
			}
			s.pos++
			st.end = s.pos
			return st, nil
		}
		p, err := s.part(st.keyword())
		if err != nil {
			return st, err
		}
		st.parts = append(st.parts, p)
	}
}

func (s *confScanner) part(keyword string) (part, error) {
	p := part{start: s.pos}
	line := s.line
	switch s.text[s.pos] {
	case '{':
		if keyword == "plugin" || keyword == "dyndb" {
			if !s.skipRaw() {
				return p, badConf(line, "a brace without its counterpart")
			}
			break
		}
		s.pos++
		block, err := s.statements()
		if err != nil {
			return p, err
		}
		if s.pos == len(s.text) {
			return p, badConf(line, "a brace without its counterpart")
		}
		s.pos++
		p.end, p.block = s.pos, block
		return p, nil
	case '"':
		if !s.skipQuoted() {
			return p, badConf(line, "a quote without its counterpart")
		}
	case '!', '/':
		s.pos++
	default:
		n := strings.IndexAny(s.text[s.pos:], " \t\r\n;{}\"!/#")
		if n < 0 {
			n = len(s.text) - s.pos
		}
		s.pos += n
		if strings.HasPrefix(s.text[s.pos:], "/*") { // BIND reads its last slash twice
			return p, badConf(line, "a comment without a blank before it")
		}
	}
	p.end = s.pos
	p.text = s.text[p.start:p.end]
	s.line += strings.Count(p.text, "\n")
	return p, nil
}

// skipQuoted allows line ends inside the quotes, as BIND does.
func (s *confScanner) skipQuoted() bool {
	for s.pos++; s.pos < len(s.text); s.pos++ {
		switch s.text[s.pos] {
		case '\\':
			s.pos++
		case '"':
			s.pos++
			return true
		}
	}
	return false
}

// skipRaw skips plugin and dyndb parameters as BIND does: by counting braces,
// also those in comments and quotes.
func (s *confScanner) skipRaw() bool {
	depth := 0
	for ; s.pos < len(s.text); s.pos++ {
		switch s.text[s.pos] {
		case '\\':
			s.pos++
		case '{':
			depth++
		case '}':
			if depth--; depth == 0 {
				s.pos++
				return true
			}
		}
	}
	return false
}

func (s *confScanner) gap() error {
	for s.pos < len(s.text) {
		n := commentLen(s.text[s.pos:])
		if n < 0 {
			return badConf(s.line, "a comment without its end")
		}
		if n == 0 {
			if strings.IndexByte(" \t\r\n", s.text[s.pos]) < 0 {
				return nil
			}
			n = 1
		}
		s.line += strings.Count(s.text[s.pos:s.pos+n], "\n")
		s.pos += n
	}
	return nil
}

// commentLen returns 0 if text starts with no comment, -1 if the comment has no
// end, else its length without the line end.
func commentLen(text string) int {
	switch {
	case strings.HasPrefix(text, "#") || strings.HasPrefix(text, "//"):
		if n := strings.IndexByte(text, '\n'); n >= 0 {
			return n
		}
		return len(text)
	case strings.HasPrefix(text, "/*"):
		if n := strings.Index(text[2:], "*/"); n >= 0 {
			return 2 + n + 2
		}
		return -1
	}
	return 0
}

// keyword keeps quotes, so that a quoted word matches no keyword, as in BIND.
func (st statement) keyword() string {
	if len(st.parts) == 0 {
		return ""
	}
	return strings.ToLower(st.parts[0].text)
}

// value unquotes a string; \" is its only escape.
func (p part) value() string {
	if !strings.HasPrefix(p.text, `"`) {
		return p.text
	}
	return strings.ReplaceAll(p.text[1:len(p.text)-1], `\"`, `"`)
}

// String spells st in one usual way, without semicolon, to compare and show it.
func (st statement) String() string {
	var b strings.Builder
	for i, p := range st.parts {
		if i > 0 && p.text != "/" && st.parts[i-1].text != "/" && st.parts[i-1].text != "!" {
			b.WriteByte(' ')
		}
		if p.block == nil {
			b.WriteString(p.text)
			continue
		}
		b.WriteString("{ ")
		for _, inner := range p.block {
			b.WriteString(inner.String())
			b.WriteString("; ")
		}
		b.WriteByte('}')
	}
	return b.String()
}
