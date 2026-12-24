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

	"bindhole/engine/internal/safefile"
)

// NamedConf is named's configuration, of one or more files. bindhole edits the
// options statement wherever it is, and keeps zone statements in its own file.
type NamedConf struct {
	Path      string // named.conf itself
	ZoneConf  string // bindhole's own file, which named.conf has to include
	StateDir  StateDir
	Checkconf Checkconf
	Account   *Account // of named, which has to read what is checked
	Insecure  bool     // keeps BIND's defaults, see ApplyDefaults
	// Etc writes the files that are right in /etc, or is nil if bindholed itself may do it.
	Etc FileWriter
}

// FileWriter gives a file a new text, if it still has the old one. An empty old text also
// makes a file that is missing.
type FileWriter interface {
	ReplaceFile(ctx context.Context, path, old, text string) error
}

// ReplaceFile does what a FileWriter does, for a file of the configuration.
func ReplaceFile(path, old, text string) error {
	f, err := readFile(path)
	if errors.Is(err, fs.ErrNotExist) && old == "" {
		return safefile.Create(path, text, 0o644)
	}
	if err != nil {
		return err
	}
	if f.text != old {
		return fmt.Errorf("someone else has just changed %s", path)
	}
	return safefile.Replace(f.path, text, accessOf(f))
}

// isOutside reports whether only Etc can write the file.
func (c *NamedConf) isOutside(path string) bool {
	return c.Etc != nil && filepath.Dir(path) == "/etc"
}

// tempFile is for a new text of path. It is next to it, if this process may write there.
func (c *NamedConf) tempFile(path, text string, set safefile.Access) (string, error) {
	if c.isOutside(path) {
		return safefile.Temp(c.StateDir.Dir, text, set)
	}
	return safefile.Temp(filepath.Dir(path), text, set)
}

var sameNames = strings.NewReplacer() // for a check without temporary files

// Check returns an *Error if named would not accept its configuration.
func (c *NamedConf) Check(ctx context.Context) error {
	_, err := c.Checkconf.Check(ctx, sameNames, c.Path)
	return err
}

// CheckStart loads the zones too: on Fedora, one that fails keeps named from
// starting.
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

// loadConf reads a config file; outer are the files that lead to it, to catch
// include loops.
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

func (c *confFile) follow(list []statement, outer []string) {
	for _, st := range list {
		for _, p := range st.parts {
			c.follow(p.block, outer)
		}
		if st.keyword() != "include" || len(st.parts) != 2 || !strings.HasPrefix(st.parts[1].text, `"`) {
			continue
		}
		inc := include{path: st.parts[1]}
		// Relative paths depend on a directory that can change mid-file, and a
		// pattern can match any number of files.
		if path := inc.path.value(); filepath.IsAbs(path) && !strings.ContainsAny(path, `*?[\`) {
			inc.file, inc.err = loadConf(path, outer...)
		} else {
			inc.err = fmt.Errorf("bindhole does not follow include %s in %s, only a full path", inc.path.text, c.path)
		}
		c.includes = append(c.includes, inc)
	}
}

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

func (c *confFile) all() []*confFile {
	files := []*confFile{c}
	for _, inc := range c.includes {
		if inc.file != nil {
			files = append(files, inc.file.all()...)
		}
	}
	return files
}

func (c *confFile) find(path string) *confFile {
	for _, f := range c.all() {
		if f.path == path {
			return f
		}
	}
	return nil
}

// without returns false if removing them would change more, given how the file
// is written.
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

// missing also names what bindhole could not read, as the thing might be there.
func (c *confFile) missing(message string) error {
	if reasons := c.unread(); reasons != nil {
		message += " But it might be in a part that bindhole has not seen: " + strings.Join(reasons, "; ") + "."
	}
	return refuse(ConfigUnsupported, "%s", message)
}

// unread says why bindhole could not read some included files.
func (c *confFile) unread() (reasons []string) {
	for _, f := range c.all() {
		for _, inc := range f.includes {
			if inc.err != nil {
				reasons = append(reasons, strings.TrimSuffix(inc.err.Error(), "."))
			}
		}
	}
	return reasons
}

// confChange is a new text for a file of the configuration. named-checkconf has
// accepted the whole configuration with it.
type confChange struct {
	conf  *NamedConf
	old   file
	text  string
	tmp   string   // the path of a file with the text
	zones []string // the output of named-checkconf -l
}

// prepare checks a new text for a file of the configuration. The caller commits
// or discards it.
func (c *NamedConf) prepare(ctx context.Context, root *confFile, old file, text string) (*confChange, error) {
	tmp, err := c.tempFile(old.path, text, accessOf(old))
	if err != nil {
		return nil, err
	}
	ch := &confChange{conf: c, old: old, text: text, tmp: tmp}
	if ch.zones, err = c.checkWith(ctx, root, old.path, tmp); err != nil {
		ch.discard()
		return nil, err
	}
	return ch, nil
}

func (ch *confChange) commit(ctx context.Context) error {
	if ch.text == ch.old.text {
		return nil
	}
	return ch.conf.install(ctx, ch.old, ch.text, ch.tmp)
}

// install replaces old with text, which tmp has.
func (c *NamedConf) install(ctx context.Context, old file, text, tmp string) error {
	name := filepath.Base(old.path)
	if !c.isOutside(old.path) {
		return c.StateDir.replace(name, old, tmp)
	}
	if _, err := c.StateDir.backup(name, old); err != nil {
		return err
	}
	return c.Etc.ReplaceFile(ctx, old.path, old.text, text)
}

// revert puts back what commit replaced, and refuses if the file has changed
// since.
func (ch *confChange) revert(ctx context.Context) error {
	tmp, err := ch.conf.tempFile(ch.old.path, ch.old.text, accessOf(ch.old))
	if err != nil {
		return err
	}
	defer os.Remove(tmp) // it is gone already if all goes well
	committed := ch.old
	committed.text = ch.text
	return ch.conf.install(ctx, committed, ch.old.text, tmp)
}

// discard is safe after commit, so it can be deferred.
func (ch *confChange) discard() { os.Remove(ch.tmp) }

// checkWith validates tmp as the content of target before anything is replaced.
func (c *NamedConf) checkWith(ctx context.Context, root *confFile, target, tmp string) (zones []string, err error) {
	dir, err := os.MkdirTemp(c.StateDir.Dir, "check-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	// Only for root and named, as there can be keys in named.conf.
	if c.Account != nil {
		if err := errors.Join(os.Chown(dir, -1, int(c.Account.Gid)), os.Chmod(dir, 0o750)); err != nil {
			return nil, err
		}
	}
	s := staging{dir: dir, target: target, tmp: tmp, names: []string{tmp, target},
		set: privateOr(c.Account)}
	path, err := s.stage(root)
	if err != nil {
		return nil, err
	}
	return c.Checkconf.Check(ctx, strings.NewReplacer(s.names...), "-l", path)
}

// staging makes copies in dir of the files that lead to target, with includes that point at
// tmp.
type staging struct {
	dir, target, tmp string
	names            []string // each copy's path and the real one
	set              safefile.Access
}

// stage returns the file to check: tmp, a copy, or c itself if it does not lead to target.
func (s *staging) stage(c *confFile) (string, error) {
	if c.path == s.target {
		return s.tmp, nil
	}
	text := c.text
	for _, inc := range slices.Backward(c.includes) { // so that the places stay right
		if inc.file == nil {
			continue
		}
		path, err := s.stage(inc.file)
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
	path, err := safefile.Temp(s.dir, text, s.set)
	if err != nil {
		return "", err
	}
	s.names = append(s.names, path, c.path)
	return path, nil
}

// load returns the configuration and bindhole's file, which it may not include
// yet.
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

// zoneConf is load, but fails unless the configuration includes bindhole's
// file.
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
	const text = "// bindhole adds a statement here for each new zone, and removes it with the zone.\n"
	tmp, err := c.tempFile(c.ZoneConf, text, readable)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err := c.Checkconf.Check(ctx, strings.NewReplacer(tmp, c.ZoneConf), tmp); err != nil {
		return err
	}
	if c.isOutside(c.ZoneConf) {
		return c.Etc.ReplaceFile(ctx, c.ZoneConf, "", text)
	}
	return create(tmp, c.ZoneConf)
}

// AddInclude appends the include of bindhole's file to path, named.conf or a
// part of it. It returns false if the configuration has it already.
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
	return true, ch.commit(ctx)
}

// RemoveInclude undoes AddInclude, and returns the file that had the statement,
// or "". bindhole's file must be empty, as named would lose its zones.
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
		// The caller deletes the file next, which named must not miss.
		if root.unread() != nil {
			return "", root.missing(fmt.Sprintf("bindhole cannot find where %s includes %s.", c.Path, c.ZoneConf))
		}
		return "", nil
	}
	// The statistics channel is bindhole's own, and goes with its file.
	if slices.ContainsFunc(own.statements, func(st statement) bool { return !isChannel(st) }) {
		return "", refuse(ConfigUnsupported, "There are still statements in %s, which named would not see any more.", c.ZoneConf)
	}
	text, ok := f.without(func(st statement) bool {
		return st.keyword() == "include" && len(st.parts) == 2 && st.parts[1].text == name
	})
	if !ok || count > 1 || text == f.text { // unchanged if the include is inside a view
		return "", refuse(ConfigUnsupported, "The way %s includes %s, bindhole cannot change that. Do it by hand.", f.path, c.ZoneConf)
	}
	ch, err := c.prepare(ctx, root, f.file, text)
	if err != nil {
		return "", err
	}
	defer ch.discard()
	return f.path, ch.commit(ctx)
}

// addZone tolerates a statement that exists already, left over from a lost zone
// file.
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
		var more []string
		if slices.ContainsFunc(own.statements, isChannel) { // statistics are on
			more = []string{countZone}
		}
		text += zoneStatement(zone, file, "\n\t", "\n", more...) + "\n"
	}
	return c.prepare(ctx, root, own.file, text)
}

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

// zoneStatement puts before ahead of each line of the block, and end behind the
// last one; more are further lines.
func zoneStatement(zone, file, before, end string, more ...string) string {
	lines := append([]string{"type primary", fmt.Sprintf(`file "%s"`, file)}, more...)
	return fmt.Sprintf(`zone "%s" {%s%s;%s};`, zone, before, strings.Join(lines, ";"+before), end)
}

func (st statement) zone() string {
	if st.keyword() != "zone" || len(st.parts) < 2 {
		return ""
	}
	return zoneKey(st.parts[1].value())
}

func zoneKey(name string) string { return strings.ToLower(strings.TrimSuffix(name, ".")) }

func (st statement) zoneFile() string {
	for _, inner := range st.parts[len(st.parts)-1].block {
		if inner.keyword() == "file" && len(inner.parts) == 2 {
			return inner.parts[1].value()
		}
	}
	return ""
}
