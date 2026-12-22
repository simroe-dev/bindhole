package bind

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// NamedConf is the configuration of named, which can consist of several files.
// bindhole edits the options statement, wherever it is, and has a file of its
// own for the zone statements.
type NamedConf struct {
	Path      string // named.conf itself
	ZoneConf  string // bindhole's own file, which named.conf has to include
	StateDir  StateDir
	Checkconf Checkconf
}

var sameNames = strings.NewReplacer() // for a check without temporary files

// Check returns an *Error if named would not accept its configuration.
func (c *NamedConf) Check(ctx context.Context) error {
	_, err := c.Checkconf.Check(ctx, sameNames, c.Path)
	return err
}

// CheckStart returns an *Error if named might not come back after a restart. On
// Fedora, one zone that does not load is enough for that.
func (c *NamedConf) CheckStart(ctx context.Context) error {
	_, err := c.Checkconf.Check(ctx, sameNames, "-z", c.Path)
	return err
}

// confFile is a file of the configuration, with the files that it includes.
type confFile struct {
	file
	statements []statement
	includes   []include // in the order of the text
}

type include struct {
	path part      // where the path is in the text
	file *confFile // nil if bindhole cannot read it
	err  error     // why it cannot
}

// loadConf reads a file of the configuration. The outer files lead to it.
func loadConf(path string, outer ...string) (*confFile, error) {
	f, err := readFile(path)
	if err != nil {
		return nil, err
	}
	if slices.Contains(outer, f.path) {
		return nil, refuse(ConfigUnsupported, "%s includes itself.", f.path)
	}
	list, err := parseConf(f.text)
	if err != nil {
		return nil, refuse(ConfigUnsupported, "bindhole cannot read %s: %v.", f.path, err)
	}
	c := &confFile{file: f, statements: list}
	c.follow(list, append(slices.Clip(outer), f.path))
	return c, nil
}

// follow reads the files that the statements include, at any depth.
func (c *confFile) follow(list []statement, outer []string) {
	for _, st := range list {
		for _, p := range st.parts {
			c.follow(p.block, outer)
		}
		if st.keyword() != "include" || len(st.parts) != 2 || !strings.HasPrefix(st.parts[1].text, `"`) {
			continue
		}
		inc := include{path: st.parts[1]}
		// Other paths start at a directory that can change in the middle of a
		// file, and a pattern can stand for any number of files.
		if path := inc.path.value(); filepath.IsAbs(path) && !strings.ContainsAny(path, `*?[\`) {
			inc.file, inc.err = loadConf(path, outer...)
		} else {
			inc.err = fmt.Errorf("bindhole does not follow include %s in %s, only a full path", inc.path.text, c.path)
		}
		c.includes = append(c.includes, inc)
	}
}

// contents returns the statements that an include brings in, and the includes at
// any depth that bindhole cannot follow.
func (inc include) contents() (list []statement, unseen []include) {
	if inc.file == nil {
		return nil, []include{inc}
	}
	list = inc.file.statements
	for _, sub := range inc.file.includes {
		more, missed := sub.contents()
		list = slices.Concat(list, more)
		unseen = append(unseen, missed...)
	}
	return list, unseen
}

// all returns the file and everything that it includes.
func (c *confFile) all() []*confFile {
	files := []*confFile{c}
	for _, inc := range c.includes {
		if inc.file != nil {
			files = append(files, inc.file.all()...)
		}
	}
	return files
}

// find returns the file with a path, or nil if it is not a part of the
// configuration.
func (c *confFile) find(path string) *confFile {
	for _, f := range c.all() {
		if f.path == path {
			return f
		}
	}
	return nil
}

// without returns the text of the file without some of its statements. It returns
// false if that does not work because of how the file is written.
func (c *confFile) without(unwanted func(statement) bool) (text string, ok bool) {
	text = c.text
	for _, st := range slices.Backward(c.statements) {
		if unwanted(st) {
			text = removeStatement(text, st)
		}
	}
	list, err := parseConf(text)
	return text, err == nil && sameExcept(c.statements, list, unwanted)
}

// missing returns the error for something that is not in the configuration. It
// also says what bindhole could not read, as it might be there.
func (c *confFile) missing(message string) error {
	var reasons []string
	for _, f := range c.all() {
		for _, inc := range f.includes {
			if inc.err != nil {
				reasons = append(reasons, strings.TrimSuffix(inc.err.Error(), "."))
			}
		}
	}
	if reasons != nil {
		message += " But it might be in a part that bindhole has not seen: " + strings.Join(reasons, "; ") + "."
	}
	return refuse(ConfigUnsupported, "%s", message)
}

// confChange is a new text for a file of the configuration. named-checkconf has
// accepted the whole configuration with it.
type confChange struct {
	stateDir StateDir
	old      file
	text     string
	tmp      string   // the path of a file with the text
	zones    []string // the output of named-checkconf -l
}

// prepare checks the configuration with a new text for one of its files. The
// caller has to commit or discard the change.
func (c *NamedConf) prepare(ctx context.Context, root *confFile, old file, text string) (*confChange, error) {
	tmp, err := writeTemp(filepath.Dir(old.path), text)
	if err != nil {
		return nil, err
	}
	ch := &confChange{stateDir: c.StateDir, old: old, text: text, tmp: tmp}
	if ch.zones, err = c.checkWith(ctx, root, old.path, tmp); err != nil {
		ch.discard()
		return nil, err
	}
	return ch, nil
}

// commit puts the new text into place.
func (ch *confChange) commit() error {
	if ch.text == ch.old.text {
		return nil
	}
	return ch.stateDir.replace(filepath.Base(ch.old.path), ch.old, ch.tmp)
}

// discard does nothing after a commit.
func (ch *confChange) discard() { os.Remove(ch.tmp) }

// checkWith checks the configuration as if the target had the content of tmp.
func (c *NamedConf) checkWith(ctx context.Context, root *confFile, target, tmp string) (zones []string, err error) {
	dir, err := os.MkdirTemp(string(c.StateDir), "check-*") // only for root, as there can be keys in named.conf
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	names := []string{tmp, target}
	path, err := root.stage(dir, target, tmp, &names)
	if err != nil {
		return nil, err
	}
	return c.Checkconf.Check(ctx, strings.NewReplacer(names...), "-l", path)
}

// stage returns the path of a file for a check with tmp in the place of the
// target. A file that leads to the target becomes a copy in dir, in which the
// include statement has another path. The names get the path of the copy and the
// real one.
func (c *confFile) stage(dir, target, tmp string, names *[]string) (string, error) {
	if c.path == target {
		return tmp, nil
	}
	text := c.text
	for _, inc := range slices.Backward(c.includes) { // so that the places stay right
		if inc.file == nil {
			continue
		}
		path, err := inc.file.stage(dir, target, tmp, names)
		if err != nil {
			return "", err
		}
		if path != inc.file.path {
			text = replacePart(text, inc.path, `"`+path+`"`)
		}
	}
	if text == c.text {
		return c.path, nil
	}
	path := filepath.Join(dir, fmt.Sprintf("%d.conf", len(*names)))
	*names = append(*names, path, c.path)
	return path, os.WriteFile(path, []byte(text), 0o600)
}

// load returns the whole configuration and bindhole's own file, which does not have
// to be a part of it yet.
func (c *NamedConf) load(ctx context.Context) (root, own *confFile, err error) {
	own, err = loadConf(c.ZoneConf)
	if errors.Is(err, fs.ErrNotExist) {
		// Without the file, named would not start any more once named.conf has
		// the include statement.
		if err = c.createZoneConf(ctx); err == nil {
			own, err = loadConf(c.ZoneConf)
		}
	}
	if err != nil {
		return nil, nil, err
	}
	root, err = loadConf(c.Path)
	return root, own, err
}

// zoneConf returns the whole configuration, and bindhole's own file in it.
func (c *NamedConf) zoneConf(ctx context.Context) (root, own *confFile, err error) {
	root, own, err = c.load(ctx)
	if err != nil {
		return nil, nil, err
	}
	if f := root.find(own.path); f != nil {
		return root, f, nil
	}
	return nil, nil, root.missing(fmt.Sprintf("%s does not include bindhole's file with the zones. Add this line to it: %s",
		c.Path, includeStatement(c.ZoneConf)))
}

func (c *NamedConf) createZoneConf(ctx context.Context) error {
	tmp, err := writeTemp(filepath.Dir(c.ZoneConf), "// bindhole adds a statement here for each new zone, and removes it with the zone.\n")
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err := c.Checkconf.Check(ctx, strings.NewReplacer(tmp, c.ZoneConf), tmp); err != nil {
		return err
	}
	return create(tmp, c.ZoneConf)
}

// AddInclude makes named.conf include bindhole's own file. The statement goes to the
// end of the given file, which is named.conf or a part of it. AddInclude returns
// false if there is such a statement already.
func (c *NamedConf) AddInclude(ctx context.Context, path string) (added bool, err error) {
	unlock, err := c.StateDir.lock(ctx)
	if err != nil {
		return false, err
	}
	defer unlock()
	root, own, err := c.load(ctx)
	if err != nil {
		return false, err
	}
	if root.find(own.path) != nil {
		return false, nil
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return false, err
	}
	f := root.find(real)
	if f == nil {
		return false, root.missing(fmt.Sprintf("%s does not include %s.", c.Path, path))
	}
	text := f.text
	if text != "" && !strings.HasSuffix(text, "\n") {
		text += lineEnd(text)
	}
	text += includeStatement(c.ZoneConf) + lineEnd(text)
	ch, err := c.prepare(ctx, root, f.file, text)
	if err != nil {
		return false, err
	}
	defer ch.discard()
	return true, ch.commit()
}

// RemoveInclude takes back what AddInclude does. It returns the path of the file that
// had the statement, or nothing if there is none. As named does not see the zones in
// bindhole's own file any more after that, there must not be any.
func (c *NamedConf) RemoveInclude(ctx context.Context) (path string, err error) {
	unlock, err := c.StateDir.lock(ctx)
	if err != nil {
		return "", err
	}
	defer unlock()
	root, own, err := c.load(ctx)
	if err != nil {
		return "", err
	}
	var f *confFile
	var name string // how f writes the path
	count := 0
	for _, part := range root.all() {
		for _, inc := range part.includes {
			if inc.file != nil && inc.file.path == own.path {
				f, name = part, inc.path.text
				count++
			}
		}
	}
	if count == 0 {
		return "", nil
	}
	if len(own.statements) > 0 {
		return "", refuse(ConfigUnsupported, "There are still statements in %s, which named would not see any more.", c.ZoneConf)
	}
	text, ok := f.without(func(st statement) bool {
		return st.keyword() == "include" && len(st.parts) == 2 && st.parts[1].text == name
	})
	if !ok || count > 1 || text == f.text { // it is the same if the statement is inside of a view
		return "", refuse(ConfigUnsupported, "The way %s includes %s, bindhole cannot change that. Do it by hand.", f.path, c.ZoneConf)
	}
	ch, err := c.prepare(ctx, root, f.file, text)
	if err != nil {
		return "", err
	}
	defer ch.discard()
	return f.path, ch.commit()
}

// addZone prepares the statement for a new zone. There can be one already if the
// zone file was lost.
func (c *NamedConf) addZone(ctx context.Context, zone, file string) (*confChange, error) {
	root, own, err := c.zoneConf(ctx)
	if err != nil {
		return nil, err
	}
	text := own.text
	if !slices.ContainsFunc(own.statements, func(st statement) bool { return st.zone() == zone && st.zoneFile() == file }) {
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		text += zoneStatement(zone, file, "\n\t", "\n") + "\n"
	}
	return c.prepare(ctx, root, own.file, text)
}

// removeZone prepares the removal of the statement for a zone.
func (c *NamedConf) removeZone(ctx context.Context, zone string) (*confChange, error) {
	root, own, err := c.zoneConf(ctx)
	if err != nil {
		return nil, err
	}
	text, ok := own.without(func(st statement) bool { return st.zone() == zone })
	if !ok {
		return nil, refuse(ConfigUnsupported, "The way %s is written, bindhole cannot remove this zone. Do it by hand.", own.path)
	}
	ch, err := c.prepare(ctx, root, own.file, text)
	if err != nil {
		return nil, err
	}
	if isListed(ch.zones, zone) {
		ch.discard()
		return nil, refuse(ConfigUnsupported, "named.conf has a statement for the zone %q outside of %s. Remove it by hand first.",
			zone, c.ZoneConf)
	}
	return ch, nil
}

// zoneNotes says why named does not serve a zone from its file, if that is so.
func (c *NamedConf) zoneNotes(ctx context.Context, zone, file string) []string {
	zones, err := c.Checkconf.Check(ctx, sameNames, "-l", c.Path)
	if err != nil {
		return []string{err.Error()}
	}
	if isListed(zones, zone) {
		return nil
	}
	return []string{fmt.Sprintf("named does not know this zone. Add this line to %s: %s", c.ZoneConf, zoneStatement(zone, file, " ", " "))}
}

// isListed looks for a zone in the output of named-checkconf -l, which has lines
// like "example.com IN _default primary".
func isListed(lines []string, zone string) bool {
	return slices.ContainsFunc(lines, func(line string) bool {
		name, rest, _ := strings.Cut(line, " ")
		return zoneKey(name) == zone && strings.HasPrefix(rest, "IN ")
	})
}

func includeStatement(path string) string { return fmt.Sprintf(`include "%s";`, path) }

func zoneStatement(zone, file, before, end string) string {
	return fmt.Sprintf(`zone "%s" {%stype primary;%sfile "%s";%s};`, zone, before, before, file, end)
}

// zone returns the name of the zone that a statement is for, or nothing.
func (st statement) zone() string {
	if st.keyword() != "zone" || len(st.parts) < 2 {
		return ""
	}
	return zoneKey(st.parts[1].value())
}

func zoneKey(name string) string { return strings.ToLower(strings.TrimSuffix(name, ".")) }

// zoneFile returns the path in a zone statement.
func (st statement) zoneFile() string {
	for _, inner := range st.parts[len(st.parts)-1].block {
		if inner.keyword() == "file" && len(inner.parts) == 2 {
			return inner.parts[1].value()
		}
	}
	return ""
}
