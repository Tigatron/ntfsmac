// Command ntfsgo is the standalone entry point for the shared CLI.
package main

import (
	"context"
	"io"
	"os"

	"github.com/Tigatron/ntfsgo/internal/cli"
)

func run(args []string, in io.Reader, out, stderr io.Writer) int {
	return cli.Run(context.Background(), args, cli.Deps{Stdin: in, Stdout: out, Stderr: stderr})
}

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }
