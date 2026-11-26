//go:build windows

package browser

import "os/exec"

func detach(*exec.Cmd) {}
