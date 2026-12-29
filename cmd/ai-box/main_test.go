package main

import (
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// TestBinaryRegistersTheClaudeAdapter fails when main stops importing the
// adapter packages, which unit tests of other packages can't notice.
func TestBinaryRegistersTheClaudeAdapter(t *testing.T) {
	if _, err := harness.Get("claude"); err != nil {
		t.Fatal(err)
	}
	if _, err := harness.Get("fake"); err == nil {
		t.Error("the fake adapter is registered without the aiboxfake tag")
	}
}
