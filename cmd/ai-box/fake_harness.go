//go:build aiboxfake

package main

// The fake harness is registered only in binaries built with the aiboxfake
// tag, which the end-to-end tests use.
import _ "github.com/johanrosenkilde/ai-box/internal/harness/fake"
