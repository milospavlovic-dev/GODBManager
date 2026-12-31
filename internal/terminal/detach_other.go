//go:build !linux

package terminal

import "os/exec"

func detach(*exec.Cmd) {}
