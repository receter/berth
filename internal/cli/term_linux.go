//go:build linux

package cli

import (
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"unsafe"
)

// These two functions use the terminal ioctls directly. That is all Berth
// needs from a terminal library, so it does without the dependency.

func termios(f *os.File, request uintptr, t *syscall.Termios) error {
	if _, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), request, uintptr(unsafe.Pointer(t))); errno != 0 {
		return errno
	}
	return nil
}

func isTerminal(f *os.File) bool {
	var t syscall.Termios
	return termios(f, syscall.TCGETS, &t) == nil
}

// readHidden prompts for one line without echoing it.
func readHidden(prompt string) (string, error) {
	var old syscall.Termios
	if err := termios(os.Stdin, syscall.TCGETS, &old); err != nil {
		return "", fmt.Errorf("cannot ask for a value: standard input is not a terminal")
	}
	hidden := old
	hidden.Lflag &^= syscall.ECHO
	hidden.Lflag |= syscall.ECHONL // still move to the next line on Enter
	restore := func() { termios(os.Stdin, syscall.TCSETS, &old) }

	// Ctrl-C must not leave the terminal with echo switched off.
	interrupted := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(interrupted, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-interrupted:
			restore()
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		case <-done:
		}
	}()
	defer func() {
		signal.Stop(interrupted)
		close(done)
	}()

	fmt.Fprint(os.Stderr, prompt)
	if err := termios(os.Stdin, syscall.TCSETS, &hidden); err != nil {
		return "", err
	}
	line, err := stdin.ReadString('\n')
	restore()
	if err != nil {
		fmt.Fprintln(os.Stderr)
		return "", fmt.Errorf("no value entered")
	}
	return strings.TrimRight(line, "\r\n"), nil
}
