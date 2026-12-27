// Command fakedocker stands in for the docker binary in tests. See package
// internal/fakedocker for the variables that control it.
package main

import (
	"os"

	"github.com/johanrosenkilde/ai-box/internal/fakedocker"
)

func main() { os.Exit(fakedocker.Main(os.Args[1:])) }
