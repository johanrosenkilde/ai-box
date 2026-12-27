package cli

import (
	"bytes"
	"strings"
	"testing"
)

func TestUnknownWordIsUsageError(t *testing.T) {
	var out, errb bytes.Buffer
	code := Execute([]string{"bogus"}, strings.NewReader(""), &out, &errb)
	if code != ExitCodeOwnError {
		t.Fatalf("code = %d, stderr = %s", code, errb.String())
	}
}

func TestHelpPrintsUsage(t *testing.T) {
	var out, errb bytes.Buffer
	if code := Execute([]string{"--help"}, strings.NewReader(""), &out, &errb); code != 0 {
		t.Fatalf("code = %d", code)
	}
	if !strings.Contains(out.String(), "Usage:") {
		t.Fatalf("no usage in %q", out.String())
	}
}
