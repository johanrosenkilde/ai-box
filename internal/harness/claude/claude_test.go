package claude

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/harness/contract"
	"github.com/johanrosenkilde/ai-box/internal/policy"
	"github.com/johanrosenkilde/ai-box/internal/testutil"
)

func fixturesDir(t *testing.T) string {
	return filepath.Join(testutil.RepoRoot(t), "testdata", "claude")
}

func TestContract(t *testing.T) {
	contract.RunContract(t, &Adapter{}, contract.LoadFixtures(t, fixturesDir(t)), contract.Commands{
		New:    []string{"claude", "--dangerously-skip-permissions", "--session-id", "{id}"},
		Resume: []string{"claude", "--dangerously-skip-permissions", "--resume", "{id}"},
	})
}

func TestRegistered(t *testing.T) {
	a, err := harness.Get("claude")
	if err != nil || a.Name() != "claude" {
		t.Fatalf("%v %v", a, err)
	}
}

func TestSubagentFixtureHasSidecar(t *testing.T) {
	a := &Adapter{}
	s, ok, err := a.Session(filepath.Join(fixturesDir(t), "subagents", "state"))
	if err != nil || !ok || len(s.Files) != 2 {
		t.Fatalf("files = %v ok=%v err=%v", s.Files, ok, err)
	}
	if !strings.HasSuffix(s.Files[1], s.ID) {
		t.Fatalf("sidecar = %s", s.Files[1])
	}
}

func TestContinuedFollowsToNewerTranscript(t *testing.T) {
	a := &Adapter{}
	fx := continuedFixture(t)
	s, _, _ := a.Session(fx.StateDir)
	if s.ID != fx.SessionID {
		t.Fatalf("followed to %s, want %s", s.ID, fx.SessionID)
	}
	// The older transcript is the one that holds the continued-in record.
	paths, _ := filepath.Glob(filepath.Join(fx.StateDir, ".claude", "projects", "*", "*.jsonl"))
	if len(paths) != 2 {
		t.Fatalf("transcripts = %v", paths)
	}
	n := 0
	for _, p := range paths {
		data, _ := os.ReadFile(p)
		if strings.Contains(string(data), `"continued-in"`) {
			n++
			if !strings.Contains(string(data), fx.SessionID) {
				t.Errorf("continued-in record in %s doesn't point to %s", p, fx.SessionID)
			}
		}
	}
	if n != 1 {
		t.Fatalf("%d transcripts have a continued-in record, want 1", n)
	}
}

func continuedFixture(t *testing.T) contract.Fixture {
	for _, f := range contract.LoadFixtures(t, fixturesDir(t)) {
		if f.Name == "continued" {
			return f
		}
	}
	t.Fatal("no continued fixture")
	return contract.Fixture{}
}

func TestFallbackToNewestTranscript(t *testing.T) {
	// Two unrelated transcripts: the one with the later timestamp wins,
	// whatever the file times say.
	dir := t.TempDir()
	proj := filepath.Join(dir, ".claude", "projects", "-work-proj")
	os.MkdirAll(proj, 0o755)
	write := func(id, ts string) {
		line := `{"type":"user","timestamp":"` + ts + `","message":{"role":"user","content":"hello there my friend"}}` + "\n"
		os.WriteFile(filepath.Join(proj, id+".jsonl"), []byte(line), 0o644)
	}
	write("aaaa", "2026-01-02T00:00:00Z")
	write("bbbb", "2026-01-01T00:00:00Z")
	s, ok, err := (&Adapter{}).Session(dir)
	if err != nil || !ok || s.ID != "aaaa" {
		t.Fatalf("got %+v ok=%v err=%v", s, ok, err)
	}
	if _, ok, _ := (&Adapter{}).Session(t.TempDir()); ok {
		t.Fatalf("empty state should have no session")
	}
}

func TestMessagesStopEarly(t *testing.T) {
	a := &Adapter{}
	s, _, _ := a.Session(filepath.Join(fixturesDir(t), "simple", "state"))
	n := 0
	for _, err := range a.Messages(s) {
		if err != nil {
			t.Fatal(err)
		}
		n++
		break
	}
	if n != 1 {
		t.Fatalf("n = %d", n)
	}
}

func TestToolLines(t *testing.T) {
	cases := map[string]string{
		`{"command":"ls -la"}`:                           "Bash: ls -la",
		`{"file_path":"/a/b.go"}`:                        "Bash: /a/b.go",
		`{"unrelated":"x"}`:                              "Bash",
		`{"command":"` + strings.Repeat("x", 300) + `"}`: "Bash: " + strings.Repeat("x", 100) + "…",
	}
	for in, want := range cases {
		if got := toolLine(block{Name: "Bash", Input: json.RawMessage(in)}); got != want {
			t.Errorf("%s -> %q, want %q", in, got, want)
		}
	}
}

func TestEncodePath(t *testing.T) {
	for in, want := range map[string]string{
		"/work/proj":                 "-work-proj",
		"/work/my.project_x":         "-work-my-project-x",
		"/Users/a/code/side-by-side": "-Users-a-code-side-by-side",
	} {
		if got := EncodePath(in); got != want {
			t.Errorf("%s -> %s", in, got)
		}
	}
}

func TestStatus(t *testing.T) {
	dir := t.TempDir()
	sess := filepath.Join(dir, ".claude", "sessions")
	os.MkdirAll(sess, 0o755)
	os.WriteFile(filepath.Join(sess, "1.json"), []byte(`{"pid":1,"status":"idle","statusUpdatedAt":1000}`), 0o644)
	os.WriteFile(filepath.Join(sess, "2.json"), []byte(`{"pid":2,"status":"busy","statusUpdatedAt":2000}`), 0o644)
	st, err := (&Adapter{}).Status(dir)
	if err != nil || st.State != "busy" || !st.Updated.Equal(time.UnixMilli(2000)) {
		t.Fatalf("status = %+v err=%v", st, err)
	}
	st, _ = (&Adapter{}).Status(t.TempDir())
	if st.State != "unknown" {
		t.Fatalf("no files should give unknown, got %+v", st)
	}
}

func TestCommandVariants(t *testing.T) {
	a := &Adapter{}
	b := &box.Box{}
	got := a.Command(harness.LaunchContext{Box: b, Resume: true})
	if !reflect.DeepEqual(got, []string{"claude", "--dangerously-skip-permissions", "--continue"}) {
		t.Fatalf("resume without ID: %v", got)
	}
	got = a.Command(harness.LaunchContext{Box: b})
	if !reflect.DeepEqual(got, []string{"claude", "--dangerously-skip-permissions"}) {
		t.Fatalf("new without ID: %v", got)
	}
}

func TestEnvStealth(t *testing.T) {
	a := &Adapter{}
	if len(a.Env(harness.LaunchContext{})) != 0 {
		t.Fatalf("normal box should add no variables")
	}
	env := a.Env(harness.LaunchContext{Policy: policy.Policy{Stealth: true}})
	if env["DISABLE_TELEMETRY"] != "1" || env["DISABLE_ERROR_REPORTING"] != "1" {
		t.Fatalf("env = %v", env)
	}
}

func TestLatestVersion(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() != "/@anthropic-ai%2fclaude-code/latest" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"version":"9.8.7"}`))
	}))
	defer srv.Close()
	v, err := (&Adapter{RegistryURL: srv.URL}).LatestVersion(context.Background())
	if err != nil || v != "9.8.7" {
		t.Fatalf("v=%q err=%v", v, err)
	}
	if _, err := (&Adapter{RegistryURL: srv.URL + "/missing"}).LatestVersion(context.Background()); err == nil {
		t.Fatalf("expected an error for a 404")
	}
}

func TestStatusHooksSettingsGolden(t *testing.T) {
	c, err := (&Adapter{}).StatusHooks(harness.LaunchContext{})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(c.Args, " "); got != "--settings /run/ai-box/harness/settings.json" {
		t.Errorf("args = %s", got)
	}
	testutil.Golden(t, "claude/status-hooks-settings.json", string(c.Files["settings.json"]), nil)
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, p)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestRelocateMovesTheSessionAndTheContractStillHolds(t *testing.T) {
	a := &Adapter{}
	for _, fx := range contract.LoadFixtures(t, fixturesDir(t)) {
		t.Run(fx.Name, func(t *testing.T) {
			state := t.TempDir()
			copyTree(t, fx.StateDir, state)
			projects := filepath.Join(state, ".claude", "projects")
			// A memory folder lives next to the transcripts.
			mem := filepath.Join(projects, EncodePath("/work/proj"), "memory")
			os.MkdirAll(mem, 0o755)
			os.WriteFile(filepath.Join(mem, "MEMORY.md"), []byte("note"), 0o644)

			if err := a.Relocate(state, "/work/proj", "/work/other"); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(projects, EncodePath("/work/proj"))); err == nil {
				t.Error("the old project folder is still there")
			}
			if _, err := os.Stat(filepath.Join(projects, EncodePath("/work/other"), "memory", "MEMORY.md")); err != nil {
				t.Errorf("memory did not move: %v", err)
			}
			s, ok, err := a.Session(state)
			if err != nil || !ok || s.ID != fx.SessionID {
				t.Fatalf("session = %+v ok=%v err=%v", s, ok, err)
			}
			for _, f := range s.Files {
				if !strings.Contains(f, EncodePath("/work/other")) {
					t.Errorf("session file %s is not under the new path", f)
				}
			}
			if title, err := a.Title(s); err != nil || title != fx.Title {
				t.Errorf("title = %q (%v), want %q", title, err, fx.Title)
			}
		})
	}
}

func TestRelocateKeepsTheSidecarFolder(t *testing.T) {
	a := &Adapter{}
	state := t.TempDir()
	copyTree(t, filepath.Join(fixturesDir(t), "subagents", "state"), state)
	if err := a.Relocate(state, "/work/proj", "/work/else"); err != nil {
		t.Fatal(err)
	}
	s, _, _ := a.Session(state)
	if len(s.Files) != 2 || !strings.HasSuffix(s.Files[1], s.ID) {
		t.Fatalf("files = %v", s.Files)
	}
	if _, err := os.Stat(filepath.Join(s.Files[1], "subagents")); err != nil {
		t.Error(err)
	}
}

func TestRelocateRefusesWhenTheTargetHasTheSameSession(t *testing.T) {
	a := &Adapter{}
	state := t.TempDir()
	copyTree(t, filepath.Join(fixturesDir(t), "simple", "state"), state)
	projects := filepath.Join(state, ".claude", "projects")
	copyTree(t, filepath.Join(projects, EncodePath("/work/proj")), filepath.Join(projects, EncodePath("/work/other")))
	err := a.Relocate(state, "/work/proj", "/work/other")
	if err == nil || !strings.Contains(err.Error(), "overwrite") {
		t.Fatalf("err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(projects, EncodePath("/work/proj"))); err != nil {
		t.Error("the source was changed by a refused move")
	}
}

func TestRelocateWithoutSessionOrSamePathDoesNothing(t *testing.T) {
	a := &Adapter{}
	state := t.TempDir()
	if err := a.Relocate(state, "/work/a", "/work/b"); err != nil {
		t.Fatal(err)
	}
	copyTree(t, filepath.Join(fixturesDir(t), "simple", "state"), state)
	if err := a.Relocate(state, "/work/proj", "/work/proj"); err != nil {
		t.Fatal(err)
	}
	if _, ok, _ := a.Session(state); !ok {
		t.Error("session lost")
	}
}
