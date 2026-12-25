package namedconf

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"

	"bindhole/engine/internal/statedir"
)

// closedValues stand in where named.conf leaves an option to BIND, so that
// strangers cannot copy whole zones or learn what runs here. version also
// empties authors.bind, and server-id needs none, as BIND answers nothing for it
// unless told to. allow-recursion depends on other options, see optionEdit.closedValue.
var closedValues = map[string]any{
	"allow-transfer": []string{"none"},
	"version":        "none",
	"hostname":       "none",
}

// closed returns the values that unset options get, or nil to keep BIND's
// defaults.
func (c *Conf) closed() map[string]any {
	if c.Insecure {
		return nil
	}
	return closedValues
}

// defaultPlan is what ApplyDefaults writes, and the record that it keeps.
type defaultPlan struct {
	values  map[string]json.RawMessage
	record  []string // the options that bindhole closed
	skipped []string // those that bindhole cannot edit
}

// ApplyDefaults closes what named.conf leaves to BIND. With BIND's defaults
// wanted, it removes what earlier starts closed, except for a limit on recursion.
// It never changes a value that was set otherwise. changes has what was written,
// also if an error follows.
func (c *Conf) ApplyDefaults(ctx context.Context) (changes, skipped []string, err error) {
	unlock, err := c.StateDir.Lock(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer unlock()
	root, err := loadConf(c.Path)
	if err != nil {
		return nil, nil, err
	}
	f, block, err := root.options()
	if err != nil {
		return nil, nil, err
	}
	record, err := readRecord(c.recordPath())
	if err != nil {
		return nil, nil, err
	}
	plan, err := c.plan(f.readOptions(block), record)
	if err != nil {
		return nil, nil, err
	}
	changes, err = c.writeOptions(ctx, root, plan.values)
	if err != nil {
		return nil, plan.skipped, err
	}
	if !slices.Equal(record, plan.record) {
		err = statedir.WriteJSON(c.recordPath(), plan.record)
	}
	return changes, plan.skipped, err
}

// recordPath is where bindhole notes what it closed, to open only that again.
func (c *Conf) recordPath() string {
	return filepath.Join(c.StateDir.Path, "defaults.json")
}

func readRecord(path string) ([]string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var record []string
	if err := json.Unmarshal(data, &record); err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	return record, nil
}

func (c *Conf) plan(have *Options, record []string) (defaultPlan, error) {
	p := defaultPlan{values: map[string]json.RawMessage{}}
	if c.Insecure {
		p.reopen(have, record)
		return p, nil
	}
	p.record = slices.Clone(record)
	err := p.closeUnset(have)
	slices.Sort(p.record)
	p.record = slices.Compact(p.record)
	return p, err
}

func (p *defaultPlan) closeUnset(have *Options) error {
	for _, name := range slices.Sorted(maps.Keys(closedValues)) {
		value, editable := have.Values[name]
		if !editable {
			p.skipped = append(p.skipped, name)
			continue
		}
		if value != nil {
			continue
		}
		raw, err := json.Marshal(closedValues[name])
		if err != nil {
			return fmt.Errorf("encode %s: %w", name, err)
		}
		p.values[name] = raw
		p.record = append(p.record, name)
	}
	if _, editable := have.Values[allowRecursion]; !editable && have.openBy == "allow-query" {
		p.skipped = append(p.skipped, allowRecursion)
	}
	return nil
}

func (p *defaultPlan) reopen(have *Options, record []string) {
	for _, name := range record {
		value, editable := have.Values[name]
		switch {
		case !editable:
			p.record = append(p.record, name) // to open it once bindhole can
		case reflect.DeepEqual(value, closedValues[name]):
			p.values[name] = json.RawMessage("null")
		}
	}
}
