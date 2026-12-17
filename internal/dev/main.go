// Command dev builds and tests this module, advancing the build number first:
// every development build and every test run counts. It behaves the same on
// Windows, Linux and macOS. Run it from the repository root:
//
//	go run ./internal/dev test               go test, CGO_ENABLED=0
//	go run ./internal/dev race               go test -race (needs a C compiler)
//	go run ./internal/dev build              compile every package
//	go run ./internal/dev bump               advance the number only
//
// One invocation advances the number once, whatever it builds. A plain
// "go build" or "go test" does not advance it.
package main

import (
	"fmt"
	"os"
	"os/exec"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "dev:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("usage: go run ./internal/dev test|race|build|bump")
	}
	command, rest := args[0], args[1:]
	switch command {
	case "test", "race", "build", "bump":
	default:
		return fmt.Errorf("unknown command %q", command)
	}
	v, err := bump(".")
	if err != nil {
		return fmt.Errorf("%w (run from the repository root)", err)
	}
	fmt.Fprintln(os.Stderr, "dev: version", v)
	if command == "build" {
		refreshWinRes(".", v)
	}
	switch command {
	case "test":
		return goRun([]string{"CGO_ENABLED=0"}, "test", "-count=1", "./...")
	case "race":
		return goRun([]string{"CGO_ENABLED=1"}, "test", "-race", "-count=1", "./...")
	case "build":
		if len(rest) > 0 {
			return fmt.Errorf("build takes no argument here")
		}
		return goRun([]string{"CGO_ENABLED=0"}, "build", "./...")
	}
	return nil
}

func goRun(env []string, args ...string) error {
	cmd := exec.Command("go", args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run()
}
