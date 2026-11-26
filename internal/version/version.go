// Package version holds the build's version, set at link time.
package version

// Set with -ldflags "-X github.com/benjaminwood/bree-cli/internal/version.Version=…".
var (
	Version = "dev"
	Commit  = "none"
)

func String() string { return Version + " (" + Commit + ")" }
