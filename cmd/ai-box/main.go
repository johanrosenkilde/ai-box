// Command ai-box runs a coding agent harness in a Docker container.
package main

import (
	"os"

	"github.com/johanrosenkilde/ai-box/internal/cli"
	_ "github.com/johanrosenkilde/ai-box/internal/harness/claude"
)

func main() {
	os.Exit(cli.Execute(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
