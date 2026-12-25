package bind

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"os/user"
	"strconv"
	"syscall"
	"time"
)

// Account is a user and group that the programs of BIND run as, so that a flaw in how one of
// them reads a zone or an answer does not give away root. nil is whoever runs bindholed.
type Account syscall.Credential

// program is a command that bindhole runs.
type program struct {
	name    string // for error messages
	path    string
	account *Account
}

// journalGroup may read the journal.
const journalGroup = "systemd-journal"

// FindAccount returns the account of named: name, or without one the user that the packages
// of the distributions make. Only root can switch to it, so others get nil.
func FindAccount(name string) (*Account, error) {
	if os.Geteuid() != 0 {
		return nil, nil
	}
	names := []string{name}
	if name == "" {
		names = []string{"named", "bind"}
	}
	for _, name := range names {
		u, err := user.Lookup(name)
		if _, unknown := errors.AsType[user.UnknownUserError](err); unknown {
			continue
		}
		if err != nil {
			return nil, err
		}
		uid, uidErr := strconv.ParseUint(u.Uid, 10, 32)
		gid, gidErr := strconv.ParseUint(u.Gid, 10, 32)
		if err := errors.Join(uidErr, gidErr); err != nil {
			return nil, fmt.Errorf("user %s: %w", name, err)
		}
		if uid == 0 {
			return nil, fmt.Errorf("the programs of BIND must not run as root, as user %s does: set bind.user to the user that named runs as, or leave it out", name)
		}
		return &Account{Uid: uint32(uid), Gid: uint32(gid)}, nil
	}
	return nil, fmt.Errorf("there is no user %q for named: set bind.user", names)
}

// JournalReader returns the account with the right to read the journal.
func (a *Account) JournalReader() (*Account, error) {
	if a == nil {
		return nil, nil
	}
	group, err := user.LookupGroup(journalGroup)
	if _, unknown := errors.AsType[user.UnknownGroupError](err); unknown {
		return a, nil // then journalctl says why it cannot read the journal
	}
	if err != nil {
		return nil, err
	}
	gid, err := strconv.ParseUint(group.Gid, 10, 32)
	if err != nil {
		return nil, fmt.Errorf("group %s: %w", journalGroup, err)
	}
	reader := *a
	reader.Groups = []uint32{uint32(gid)}
	return &reader, nil
}

func (p program) command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, p.path, args...)
	cmd.WaitDelay = time.Second // do not wait for a child that outlives the command
	if p.account != nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{Credential: (*syscall.Credential)(p.account)}
	}
	return cmd
}
