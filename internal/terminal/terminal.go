// Package terminal opens a terminal window on the desktop of the user, when
// GODBManager runs there.
package terminal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"time"
)

// ErrNone says that no window can be opened.
var ErrNone = errors.New("No terminal can be opened from here. Use Copy Script, and run it on the servers yourself.")

// known are the terminals with what comes before the command. The first
// that is installed is used.
var known = [][]string{
	{"ptyxis", "--new-window", "--"},
	{"gnome-terminal", "--"},
	{"kgx", "--"},
	{"konsole", "-e"},
	{"xfce4-terminal", "-x"},
	{"kitty"},
	{"alacritty", "-e"},
	{"x-terminal-emulator", "-e"},
	{"xterm", "-e"},
}

func pick(look func(string) (string, error)) []string {
	for _, k := range known {
		if p, err := look(k[0]); err == nil {
			return append([]string{p}, k[1:]...)
		}
	}
	return nil
}

// Open starts the command in a new window and does not wait for its end.
func Open(command []string) error {
	if runtime.GOOS != "linux" || os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return ErrNone
	}
	t := pick(exec.LookPath)
	if t == nil {
		return ErrNone
	}
	c := exec.Command(t[0], append(t[1:], command...)...)
	c.Dir, _ = os.UserHomeDir()
	detach(c) // it stays when GODBManager ends
	if err := c.Start(); err != nil {
		return err
	}
	end := make(chan error, 1)
	go func() { end <- c.Wait() }()
	select {
	case err := <-end: // some hand the window over and end at once
		if err != nil {
			return fmt.Errorf("the terminal did not open: %w", err)
		}
	case <-time.After(time.Second):
	}
	return nil
}
