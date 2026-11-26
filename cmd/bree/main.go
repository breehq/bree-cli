// Command bree is Bree's command-line interface.
package main

import (
	"os"

	"github.com/benjaminwood/bree-cli/internal/cli"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:], cli.Options{Stdin: os.Stdin, Stdout: os.Stdout, Stderr: os.Stderr}))
}
