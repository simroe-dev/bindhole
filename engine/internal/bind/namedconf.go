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

// NamedConf is named's configuration, of one or more files. bindhole edits the
// options statement wherever it is, and keeps zone statements in its own file.
type NamedConf struct {
	Path      string // named.conf itself
	ZoneConf  string // bindhole's own file, which named.conf has to include
	StateDir  StateDir
	Checkconf Checkconf
	Insecure  bool // keeps BIND's defaults, see ApplyDefaults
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
	stateDir StateDir
	old      file
	text     string
	tmp      string   // the path of a file with the text
	zones    []string // the output of named-checkconf -l
}

// prepare checks a new text for a file of the configuration. The caller commits
// or discards it.
func (c *NamedConf) prepare(ctx context.Context, root *confFile, old file, text string) (*confChange, error) {
	tmp, err := writeTemp(filepath.Dir(old.path), text, accessOf(old))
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

func (ch *confChange) commit() error {
	if ch.text == ch.old.text {
		return nil
	}
	return ch.stateDir.replace(filepath.Base(ch.old.path), ch.old, ch.tmp)
}

// revert puts back what commit replaced, and refuses if the file has changed
// since.
func (ch *confChange) revert() error {
	tmp, err := writeTemp(filepath.Dir(ch.old.path), ch.old.text, accessOf(ch.old))
	if err != nil {
		return err
	}
	defer os.Remove(tmp) // it is gone already if all goes well
	committed := ch.old
	committed.text = ch.text
	return ch.stateDir.replace(filepath.Base(ch.old.path), committed, tmp)
}

// discard is safe after commit, so it can be deferred.
func (ch *confChange) discard() { os.Remove(ch.tmp) }

// checkWith validates tmp as the content of target before anything is replaced.
func (c *NamedConf) checkWith(ctx context.Context, root *confFile, target, tmp string) (zones []string, err error) {
	// Only for root, as there can be keys in named.conf.
	dir, err := os.MkdirTemp(c.StateDir.Dir, "check-*")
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

// stage returns the file to check: copies in dir of the files that lead to
// target, with includes that point at tmp. names gets each copy's path and its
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
	tmp, err := writeTemp(filepath.Dir(c.ZoneConf),
		"// bindhole adds a statement here for each new zone, and removes it with the zone.\n",
		readable)
	if err != nil {
		return err
	}
	defer os.Remove(tmp)
	if _, err := c.Checkconf.Check(ctx, strings.NewReplacer(tmp, c.ZoneConf), tmp); err != nil {
		return err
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
	return true, ch.commit()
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
	return f.path, ch.commit()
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
