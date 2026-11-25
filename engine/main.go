package main

import (
	"fmt"
	"os"

	"codex-proxy-launcher/internal/launcher"
)

// Set by build.ps1; keep this symbol stable for dedicated launchers.
var builtInDefaultApp string

func main() {
	var err error
	switch {
	case len(os.Args) == 2 && os.Args[1] == "--gui-request":
		err = launcher.RunGUI(os.Stdin, os.Stdout)
	case len(os.Args) > 1 || builtInDefaultApp != "":
		err = launcher.Run(os.Args[1:], builtInDefaultApp)
	}
	if err != nil {
		fmt.Fprintf(os.Stderr, "codex-proxy-launcher: %v\n", err)
		os.Exit(1)
	}
}
