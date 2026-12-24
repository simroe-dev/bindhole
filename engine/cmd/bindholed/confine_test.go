package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"testing"
)

const confineTest = "BINDHOLE_TEST_CONFINE"

func TestConfineSignals(t *testing.T) {
	if os.Getenv(confineTest) != "" {
		checkConfined(t)
		return
	}
	if !canScopeSignals() {
		t.Skip("this kernel cannot limit signals")
	}
	// A process of its own, as there is no way back from the limit.
	cmd := exec.Command(os.Args[0], "-test.run=^TestConfineSignals$")
	cmd.Env = append(os.Environ(), confineTest+"=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}

func checkConfined(t *testing.T) {
	t.Helper()
	if err := confineSignals(); err != nil {
		t.Fatal(err)
	}
	// The process that started this one is outside.
	if err := syscall.Kill(os.Getppid(), 0); !errors.Is(err, syscall.EPERM) {
		t.Errorf("a signal to another process: got %v, want %v", err, syscall.EPERM)
	}
	own := exec.Command("sleep", "60")
	if err := own.Start(); err != nil {
		t.Fatal(err)
	}
	if err := own.Process.Kill(); err != nil {
		t.Errorf("a signal to a program of its own: %v", err)
	}
	_ = own.Wait() // it says that the program was killed
}
