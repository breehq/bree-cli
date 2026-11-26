// Package browser opens URLs for people, when there's one at the screen
// (design A9). It decides from the environment, not from whether stdout is a
// terminal: an agent's shell has no terminal, but its person may be right there.
package browser

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// Disabled says why the CLI won't open a browser here, or "" if it may.
func Disabled() string {
	switch {
	case os.Getenv("BREE_NO_BROWSER") != "":
		return "BREE_NO_BROWSER is set"
	case os.Getenv("CI") != "":
		return "running in CI"
	case os.Getenv("SSH_CONNECTION") != "" || os.Getenv("SSH_TTY") != "":
		return "connected over SSH"
	case runtime.GOOS == "linux" && os.Getenv("BROWSER") == "" && !wsl() &&
		os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "":
		return "no display"
	}
	return ""
}

// Open starts a browser at url, detached, so it can't hold the CLI's output open.
func Open(url string) bool {
	if Disabled() != "" {
		return false
	}
	var cmd *exec.Cmd
	switch {
	case os.Getenv("BROWSER") != "":
		cmd = exec.Command(os.Getenv("BROWSER"), url)
	case wsl():
		cmd = exec.Command("wslview", url)
	case runtime.GOOS == "darwin":
		cmd = exec.Command("open", url)
	case runtime.GOOS == "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = nil, nil, nil
	detach(cmd)
	if err := cmd.Start(); err != nil {
		return false
	}
	go cmd.Wait()
	return true
}

func wsl() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	b, err := os.ReadFile("/proc/version")
	return err == nil && strings.Contains(strings.ToLower(string(b)), "microsoft")
}
