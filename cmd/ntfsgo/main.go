// Command ntfsgo is the shared desktop and CLI executable.
package main

import (
	"context"
	"io"
	"os"

	"github.com/Tigatron/ntfsgo/internal/cli"
	"github.com/Tigatron/ntfsgo/internal/desktop"
)

func run(args []string, in io.Reader, out, stderr io.Writer) int {
	return cli.Run(context.Background(), args, cli.Deps{Stdin: in, Stdout: out, Stderr: stderr})
}

func dispatch(args []string, command, app func([]string) int) int {
	if runCLI, cliArgs := cli.ShouldRunCLI(args); runCLI {
		// Leave bare and repeated prefixes to the CLI parser. It shows help
		// for the former and rejects the latter before running a command.
		if len(cliArgs) == 0 || cliArgs[0] == "--cli" {
			return command(args)
		}
		return command(cliArgs)
	}
	return app(args)
}

func main() {
	os.Exit(dispatch(os.Args[1:], func(args []string) int {
		return run(args, os.Stdin, os.Stdout, os.Stderr)
	}, desktop.Run))
}
