package mount

import (
	"os"
	"testing"
)

func TestBoxPathClash(t *testing.T) {
	taken := map[string]bool{}
	a := BoxPath("/home/u/a/x", taken)
	taken[a] = true
	b := BoxPath("/home/u/b/x", taken)
	taken[b] = true
	c := BoxPath("/home/u/b/x", taken)
	if a != "/work/x" || b != "/work/b-x" || c != "/work/u-b-x" {
		t.Fatalf("got %s %s %s", a, b, c)
	}
}

func TestBoxPathUnique(t *testing.T) {
	taken := map[string]bool{"/work/x": true}
	if got := BoxPath("/x", taken); got != "/work/x-2" {
		t.Fatalf("got %s", got)
	}
	if got := BoxPath("/", map[string]bool{}); got != "/work/root" {
		t.Fatalf("root = %s", got)
	}
}

func TestParseSpec(t *testing.T) {
	home, _ := os.UserHomeDir()
	for _, tc := range []struct{ arg, host, mode string }{
		{"/abs/x", "/abs/x", "ro"},
		{"/abs/x:rw", "/abs/x", "rw"},
		{"/abs/x:ro", "/abs/x", "ro"},
		{"../lib", "/work/lib", "ro"},
		{"sub/dir:rw", "/work/proj/sub/dir", "rw"},
		{"~/code", home + "/code", "ro"},
	} {
		host, mode, err := ParseSpec(tc.arg, "/work/proj")
		if err != nil || host != tc.host || mode != tc.mode {
			t.Errorf("%s -> %s %s %v, want %s %s", tc.arg, host, mode, err, tc.host, tc.mode)
		}
	}
	if _, _, err := ParseSpec(":rw", "/"); err == nil {
		t.Errorf("empty path should fail")
	}
}
