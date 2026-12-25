package main

import (
	"errors"
	"net"
	"os"
	"os/exec"
	"strconv"
	"syscall"
	"testing"
)

// confineTest has the abstract socket of the process that runs the test again.
const confineTest = "BINDHOLE_TEST_CONFINE"

func TestConfine(t *testing.T) {
	if name := os.Getenv(confineTest); name != "" {
		checkConfined(t, name)
		return
	}
	if !canConfine() {
		t.Skip("this kernel cannot limit signals and abstract sockets")
	}
	name := "@bindhole-test-" + strconv.Itoa(os.Getpid())
	listener, err := net.Listen("unix", name)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	// A process of its own, as there is no way back from the limit.
	cmd := exec.Command(os.Args[0], "-test.run=^TestConfine$")
	cmd.Env = append(os.Environ(), confineTest+"="+name)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v:\n%s", err, out)
	}
}

func checkConfined(t *testing.T, others string) {
	t.Helper()
	if err := confine(); err != nil {
		t.Fatal(err)
	}
	// The process that started this one is outside.
	if err := syscall.Kill(os.Getppid(), 0); !errors.Is(err, syscall.EPERM) {
		t.Errorf("a signal to another process: got %v, want %v", err, syscall.EPERM)
	}
	if conn, err := net.Dial("unix", others); !errors.Is(err, syscall.EPERM) {
		t.Errorf("another's abstract socket: got %v and %v, want %v", conn, err, syscall.EPERM)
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
