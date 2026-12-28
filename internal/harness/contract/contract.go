// Package contract has the test every harness adapter must pass.
package contract

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

// Fixture is a box state folder with a scrubbed session and what the adapter
// should make of it. fixture.json in the folder holds session_id and title.
type Fixture struct {
	Name      string
	StateDir  string
	SessionID string `json:"session_id"`
	Title     string `json:"title"`
}

// Commands holds the expected argv for a new box and for a resume. "{id}"
// stands for the session ID.
type Commands struct {
	New    []string
	Resume []string
}

// LoadFixtures reads every folder under dir that has a fixture.json.
func LoadFixtures(t *testing.T, dir string) []Fixture {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []Fixture
	for _, e := range entries {
		data, err := os.ReadFile(filepath.Join(dir, e.Name(), "fixture.json"))
		if err != nil {
			continue
		}
		f := Fixture{Name: e.Name(), StateDir: filepath.Join(dir, e.Name(), "state")}
		if err := json.Unmarshal(data, &f); err != nil {
			t.Fatalf("%s: %v", e.Name(), err)
		}
		out = append(out, f)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	if len(out) == 0 {
		t.Fatalf("no fixtures in %s", dir)
	}
	return out
}

// RunContract checks an adapter against its fixtures: Session finds the
// session, Title returns the expected title, Messages matches a golden file,
// and Command gives the expected argv.
func RunContract(t *testing.T, a harness.Adapter, fixtures []Fixture, cmds Commands) {
	t.Helper()
	for _, f := range fixtures {
		t.Run(f.Name, func(t *testing.T) {
			s, ok, err := a.Session(f.StateDir)
			if err != nil || !ok {
				t.Fatalf("Session: ok=%v err=%v", ok, err)
			}
			if s.ID != f.SessionID {
				t.Fatalf("session ID = %s, want %s", s.ID, f.SessionID)
			}
			if len(s.Files) == 0 {
				t.Fatalf("session lists no files")
			}
			for _, p := range s.Files {
				if _, err := os.Stat(p); err != nil {
					t.Errorf("session file: %v", err)
				}
			}
			title, err := a.Title(s)
			if err != nil || title != f.Title {
				t.Fatalf("Title = %q (%v), want %q", title, err, f.Title)
			}
			var sb strings.Builder
			for m, err := range a.Messages(s) {
				if err != nil {
					t.Fatalf("Messages: %v", err)
				}
				sb.WriteString(m.Role + "\t" + strings.ReplaceAll(m.Text, "\n", "\\n") + "\n")
			}
			// A box with only injected records has no title and no messages.
			if sb.Len() == 0 && f.Title != "" {
				t.Fatalf("no messages")
			}
			testutil.Golden(t, a.Name()+"/"+f.Name+".messages.txt", sb.String(), nil)
		})
	}

	t.Run("command", func(t *testing.T) {
		b := &box.Box{HarnessArgs: []string{"--model", "x"}}
		expand := func(in []string) []string {
			out := make([]string, len(in))
			for i, s := range in {
				out[i] = strings.ReplaceAll(s, "{id}", "SID")
			}
			return append(out, "--model", "x")
		}
		got := a.Command(harness.LaunchContext{Box: b, SessionID: "SID"})
		if want := expand(cmds.New); !reflect.DeepEqual(got, want) {
			t.Errorf("new command = %v, want %v", got, want)
		}
		got = a.Command(harness.LaunchContext{Box: b, SessionID: "SID", Resume: true})
		if want := expand(cmds.Resume); !reflect.DeepEqual(got, want) {
			t.Errorf("resume command = %v, want %v", got, want)
		}
	})
}
