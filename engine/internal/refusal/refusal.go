// Package refusal says why bindhole refuses a request, with a key that the web UI and scripts
// can tell apart.
package refusal

import (
	"fmt"
)

// Error says why bindhole refuses a request. Any other error means that
// something on the server is broken.
type Error struct {
	Key     string // one of the constants below
	Message string // for the user
}

const (
	InvalidZone       = "invalid_zone"       // not a name or setting that a zone can have
	InvalidRecord     = "invalid_record"     // not a record that bindhole can write
	InvalidBatch      = "invalid_batch"      // the changes of a batch do not fit together
	InvalidOption     = "invalid_option"     // not a value that the option can have
	ZoneNotFound      = "zone_not_found"     // there is no such file
	ZoneExists        = "zone_exists"        // a new zone has the name of an old one
	ZoneUnsupported   = "zone_unsupported"   // the file has something that bindhole cannot edit
	ZoneRejected      = "zone_rejected"      // named would not load the result
	VersionNotFound   = "version_not_found"  // there is no backup of that time
	RecordNotFound    = "record_not_found"   // it never existed, or it changed
	RecordExists      = "record_exists"      // the zone has the same record already
	RecordReadOnly    = "record_read_only"   // of a type that bindhole cannot edit
	RecordLocked      = "record_locked"      // a lock keeps the records as they are
	Guardrail         = "guardrail"          // it looks like a mistake, until the user confirms it
	LockExists        = "lock_exists"        // the records are locked already
	LockNotFound      = "lock_not_found"     // the records are not locked
	OptionReadOnly    = "option_read_only"   // written in a way that bindhole cannot edit
	ConfigUnsupported = "config_unsupported" // named.conf is not how bindhole needs it
	ConfigRejected    = "config_rejected"    // named would not accept the result
	Busy              = "busy"               // someone else is changing the file
	NoAnswer          = "no_answer"          // named did not answer a query
)

func (e *Error) Error() string { return e.Message }

// New returns an *Error with the message of format and args.
func New(key, format string, args ...any) *Error {
	return &Error{key, fmt.Sprintf(format, args...)}
}
