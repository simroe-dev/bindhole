package namedconf

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"

	"bindhole/engine/internal/refusal"
)

// Statistics are set up in bindhole's own file only, so that turning them off,
// or removing bindhole, leaves named.conf as it was.

// countZone is the line that bindhole adds to a zone statement for statistics.
const countZone = "zone-statistics yes"

// StatisticsChannel returns the port on which named serves statistics to
// bindhole, or 0 if they are off, and the zones whose queries it counts.
func (c *Conf) StatisticsChannel() (port uint16, zones []string, err error) {
	own, err := loadConf(c.ZoneConf)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil, nil
	}
	if err != nil {
		return 0, nil, err
	}
	for _, st := range own.statements {
		if isChannel(st) {
			port = channelPort(st)
		}
		if countsQueries(st) {
			zones = append(zones, st.zone())
		}
	}
	return port, zones, nil
}

// EnableStatistics lets named serve statistics on port, and count the queries of
// each zone in bindhole's file.
func (c *Conf) EnableStatistics(ctx context.Context, port uint16) error {
	return c.changeOwn(ctx, func(own *confFile) string {
		text := own.Text
		// From the last statement to the first, so that the places stay right.
		for _, st := range slices.Backward(own.statements) {
			switch _, set := zoneStatistics(st); {
			case isChannel(st):
				text = removeStatement(text, st)
			case st.zone() != "" && !set: // a second zone-statistics is an error
				text = appendTo(text, st.parts[len(st.parts)-1], countZone)
			}
		}
		if text != "" && !strings.HasSuffix(text, "\n") {
			text += "\n"
		}
		return text + channelStatement(port)
	})
}

// DisableStatistics removes what EnableStatistics has added.
func (c *Conf) DisableStatistics(ctx context.Context) error {
	return c.changeOwn(ctx, func(own *confFile) string {
		text := own.Text
		for _, st := range slices.Backward(own.statements) {
			line, set := zoneStatistics(st)
			switch {
			case isChannel(st):
				text = removeStatement(text, st)
			case set && line.String() == countZone: // others are the admin's
				text = removeStatement(text, line)
			}
		}
		return text
	})
}

// changeOwn edits the statistics statements of bindhole's file.
func (c *Conf) changeOwn(ctx context.Context, edit func(own *confFile) string) error {
	unlock, err := c.StateDir.Lock(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	root, own, err := c.zoneConf(ctx)
	if err != nil {
		return err
	}
	text := edit(own)
	if text == own.Text {
		return nil
	}
	if !sameButStatistics(own.statements, text) {
		return refusal.New(refusal.ConfigUnsupported,
			"The way %s is written, bindhole cannot change its statistics. Do it by hand.", own.Path)
	}
	ch, err := c.prepare(ctx, root, own.File, text)
	if err != nil {
		return err
	}
	defer ch.Discard()
	return ch.Commit(ctx)
}

func channelStatement(port uint16) string {
	return fmt.Sprintf("statistics-channels {\n\tinet 127.0.0.1 port %d allow { 127.0.0.1; };\n};\n", port)
}

func isChannel(st statement) bool { return st.keyword() == "statistics-channels" }

// zoneStatistics finds the zone-statistics statement of a zone.
func zoneStatistics(st statement) (line statement, ok bool) {
	if st.zone() == "" {
		return statement{}, false
	}
	for _, inner := range st.parts[len(st.parts)-1].block {
		if inner.keyword() == "zone-statistics" {
			return inner, true
		}
	}
	return statement{}, false
}

func countsQueries(st statement) bool {
	line, ok := zoneStatistics(st)
	if !ok || len(line.parts) != 2 {
		return false
	}
	value := strings.ToLower(line.parts[1].value())
	return value == "yes" || value == "full"
}

// channelPort returns the port of the inet statement, or 0 if bindhole cannot
// read it.
func channelPort(st statement) uint16 {
	for _, inner := range st.parts[len(st.parts)-1].block {
		if inner.keyword() != "inet" {
			continue
		}
		i := slices.IndexFunc(inner.parts, func(p part) bool { return strings.EqualFold(p.text, "port") })
		if i < 0 || i+1 == len(inner.parts) {
			continue
		}
		if n, err := strconv.ParseUint(inner.parts[i+1].value(), 10, 16); err == nil {
			return uint16(n)
		}
	}
	return 0
}

// sameButStatistics verifies an edit: apart from the statistics statements, the
// file must say what it said.
func sameButStatistics(before []statement, text string) bool {
	after, err := parseConf(text)
	return err == nil && slices.Equal(withoutStatistics(before), withoutStatistics(after))
}

func withoutStatistics(list []statement) (texts []string) {
	for _, st := range list {
		if isChannel(st) {
			continue
		}
		if st.zone() != "" {
			last := len(st.parts) - 1
			st.parts = slices.Clone(st.parts) // the caller has the same array
			st.parts[last].block = slices.DeleteFunc(slices.Clone(st.parts[last].block),
				func(inner statement) bool { return inner.keyword() == "zone-statistics" })
		}
		texts = append(texts, st.String())
	}
	return texts
}
