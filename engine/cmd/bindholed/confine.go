package main

import (
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

// confinedMark is set for the second run of a worker that limits its signals.
const confinedMark = "BINDHOLE_SIGNALS_CONFINED"

// signalScopeABI is the first version of Landlock that limits signals, in Linux 6.12.
const signalScopeABI = 6

// confineSignals keeps the process from signalling any but its own threads and programs. As
// root, the worker could else stop any other, or power off the server with a signal to PID 1.
// Landlock limits one thread, so this runs the program again from that thread. It returns nil
// in that second run, or if the kernel cannot do it.
func confineSignals() error {
	if os.Getenv(confinedMark) != "" {
		slog.Info("signals of the worker reach only itself and its programs")
		return os.Unsetenv(confinedMark)
	}
	if !canScopeSignals() {
		slog.Warn("the worker may signal any process, as this kernel cannot limit that")
		return nil
	}
	path, err := os.Executable()
	if err != nil {
		return err
	}
	// So that the exec runs on the limited thread. An error ends the program.
	runtime.LockOSThread()
	if err := scopeSignals(); err != nil {
		return fmt.Errorf("limit the signals of the worker: %w", err)
	}
	return syscall.Exec(path, os.Args, append(os.Environ(), confinedMark+"=1"))
}

// canScopeSignals reports whether the kernel has Landlock with limits for signals.
func canScopeSignals() bool {
	abi, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0,
		unix.LANDLOCK_CREATE_RULESET_VERSION)
	return errno == 0 && abi >= signalScopeABI
}

// scopeSignals puts the current thread into a Landlock domain that no signal leaves.
func scopeSignals() error {
	attr := unix.LandlockRulesetAttr{Scoped: unix.LANDLOCK_SCOPE_SIGNAL}
	ruleset, _, errno := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET,
		uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		return fmt.Errorf("make a ruleset: %w", errno)
	}
	defer unix.Close(int(ruleset))
	// Without CAP_SYS_ADMIN, Landlock asks for this. systemd has set it already.
	if err := unix.Prctl(unix.PR_SET_NO_NEW_PRIVS, 1, 0, 0, 0); err != nil {
		return fmt.Errorf("set no_new_privs: %w", err)
	}
	if _, _, errno = unix.Syscall(unix.SYS_LANDLOCK_RESTRICT_SELF, ruleset, 0, 0); errno != 0 {
		return fmt.Errorf("restrict the thread: %w", errno)
	}
	return nil
}
