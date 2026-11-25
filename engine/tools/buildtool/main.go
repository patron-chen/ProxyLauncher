package main

import (
	"fmt"
	"os"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("a build task is required")
	}
	count := 3
	if args[0] == "icon" {
		count = 4
	}
	if len(args) != count {
		return fmt.Errorf("wrong number of arguments for %s", args[0])
	}

	switch args[0] {
	case "package":
		return packageRelease(args[1], args[2])
	case "icon":
		return convertIcon(args[1], args[2], args[3])
	case "zones":
		return generateZones(args[1], args[2])
	case "test-engine":
		return testEngine(args[1], args[2])
	case "test-native":
		return testNative(args[1], args[2])
	default:
		return fmt.Errorf("unknown build task %q", args[0])
	}
}
