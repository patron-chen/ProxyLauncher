package main

import (
	"fmt"
	"os"
	"strconv"

	"codex-proxy-launcher/internal/daemon"
	"codex-proxy-launcher/internal/guard"
	"codex-proxy-launcher/internal/launcher"
)

// Set by build.bat for dedicated launchers.
var builtInDefaultApp string

func main() {
	var err error
	switch {
	case len(os.Args) >= 3 && os.Args[1] == "--guard-apply":
		err = guard.ApplyGuardPlanFile(os.Args[2])
	case len(os.Args) >= 2 && os.Args[1] == "--daemon":
		var parentPID uint32
		for i := 2; i < len(os.Args)-1; i++ {
			if os.Args[i] == "--parent-pid" {
				if parsed, parseErr := strconv.ParseUint(os.Args[i+1], 10, 32); parseErr == nil {
					parentPID = uint32(parsed)
				}
			}
		}
		err = daemon.RunDaemon(parentPID, guard.NewController())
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
