package cli

import (
	"runtime"

	"github.com/benjaminwood/bree-cli/internal/version"
	"github.com/spf13/cobra"
)

func versionCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print the CLI's version",
		Args:  usageArgs(cobra.NoArgs),
		RunE: func(cmd *cobra.Command, _ []string) error {
			if app.Out.JSON {
				app.Out.Object("version", version.Version, map[string]any{"commit": version.Commit, "os": runtime.GOOS, "arch": runtime.GOARCH})
				return nil
			}
			app.Out.Println("bree", version.String())
			return nil
		},
	}
}
