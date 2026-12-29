package importer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/harness/claude"
	"github.com/johanrosenkilde/ai-box/internal/repo"
)

type env struct {
	t        *testing.T
	root     string
	projects string
	history  string
	store    *box.Store
	hist     []map[string]any
}

func newEnv(t *testing.T) *env {
	root := t.TempDir()
	e := &env{t: t, root: root, projects: filepath.Join(root, "projects"),
		history: filepath.Join(root, "history.json"), store: box.NewStore(filepath.Join(root, "boxes"))}
	os.MkdirAll(e.projects, 0o755)
	return e
}

func (e *env) write(path, content string) {
	e.t.Helper()
	os.MkdirAll(filepath.Dir(path), 0o755)
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

// transcript writes a transcript with a title and one prompt into folder and
// returns its session ID. withSidecar adds a sidecar folder.
func (e *env) transcript(folder, title string, withSidecar bool) string {
	id := uuid.NewString()
	dir := filepath.Join(e.projects, folder)
	e.write(filepath.Join(dir, id+".jsonl"),
		`{"type":"user","timestamp":"2026-01-02T10:00:00Z","message":{"role":"user","content":"placeholder prompt text for tests"}}`+"\n"+
			`{"type":"ai-title","aiTitle":"`+title+`"}`+"\n"+
			`{"type":"assistant","timestamp":"2026-01-02T11:00:00Z","message":{"role":"assistant","content":"placeholder"}}`+"\n")
	if withSidecar {
		e.write(filepath.Join(dir, id, "subagents", "agent-1.jsonl"), "{}\n")
	}
	return id
}

func (e *env) entry(id, ts, prog, cwd, session string, args ...string) {
	m := map[string]any{"id": id, "ts": ts, "prog": prog, "cwd": cwd, "args": append([]string{}, args...)}
	if session != "" {
		m["session"] = session
	}
	e.hist = append(e.hist, m)
}

func (e *env) opts(dry bool, maps map[string]string) Options {
	data, _ := json.Marshal(e.hist)
	e.write(e.history, string(data))
	a, err := harness.Get("claude")
	if err != nil {
		e.t.Fatal(err)
	}
	return Options{HistoryFile: e.history, ProjectsDir: e.projects, Maps: maps, DryRun: dry,
		Store: e.store, Adapter: a, Host: harness.HostInfo{Home: filepath.Join(e.root, "home")},
		Git: repo.ExecGit}
}

func (e *env) run(dry bool, maps map[string]string) Result {
	e.t.Helper()
	res, err := Run(context.Background(), e.opts(dry, maps))
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func find(t *testing.T, res Result, session string) Item {
	t.Helper()
	for _, it := range res.Items {
		if it.Session == session {
			return it
		}
	}
	t.Fatalf("no item for session %s", session)
	return Item{}
}

func TestImportSession(t *testing.T) {
	e := newEnv(t)
	host := filepath.Join(e.root, "hostdir", "alpha")
	os.MkdirAll(host, 0o755)
	mnt := filepath.Join(e.root, "hostdir", "beta")
	os.MkdirAll(mnt, 0o755)
	sid := e.transcript("-work-alpha", "Alpha title", true)
	e.write(filepath.Join(e.projects, "-work-alpha", "memory", "note.md"), "placeholder memory")
	e.entry("h1", "2026-01-02T10:00:00Z", "claude-box", host, sid, "-m", "../beta:rw", "-p", "work", "-w", "--plain", "--", "--resume", sid)
	e.entry("h2", "2026-01-05T10:00:00Z", "claude-box", host, sid, "--profile=other", "--label", "x", "-m", "../beta")

	res := e.run(false, nil)
	it := find(t, res, sid)
	if it.Action != ActImport || it.BoxID == "" {
		t.Fatalf("item %+v", it)
	}
	notes := strings.Join(it.Notes, "|")
	for _, want := range []string{"dropped --label", "2 history entries"} {
		if !strings.Contains(notes, want) {
			t.Errorf("notes %q lack %q", notes, want)
		}
	}
	b, err := e.store.Load(it.BoxID)
	if err != nil {
		t.Fatal(err)
	}
	if b.Primary.Host != host || b.Primary.Box != "/work/alpha" || b.Profile != "other" {
		t.Errorf("box %+v", b)
	}
	if len(b.Mounts) != 1 || b.Mounts[0].Host != mnt || b.Mounts[0].Mode != box.ModeRO {
		t.Errorf("mounts %+v", b.Mounts)
	}
	if b.SessionID != sid || b.Title != "Alpha title" || b.Repo == nil || b.Repo.ID != "alpha" {
		t.Errorf("box %+v", b)
	}
	if b.CreatedAt.Format("2006-01-02") != "2026-01-02" || b.LastActiveAt.Format("2006-01-02") != "2026-01-05" {
		t.Errorf("times %v %v", b.CreatedAt, b.LastActiveAt)
	}
	if b.ImportedFrom == nil || b.ImportedFrom.Source != "claude-box" || b.ImportedFrom.Session != sid || b.ImportedFrom.OldID != "h2" {
		t.Errorf("imported %+v", b.ImportedFrom)
	}
	// The box resumes through the normal code path.
	a, _ := harness.Get("claude")
	state := e.store.StateDir(b.ID)
	s, ok, err := a.Session(state)
	if err != nil || !ok || s.ID != sid || len(s.Files) != 2 {
		t.Fatalf("session %+v %v %v", s, ok, err)
	}
	if title, _ := a.Title(s); title != "Alpha title" {
		t.Errorf("title %q", title)
	}
	dest := filepath.Join(state, ".claude", "projects", claude.EncodePath("/work/alpha"))
	for _, p := range []string{sid + "/subagents/agent-1.jsonl", "memory/note.md"} {
		if _, err := os.Stat(filepath.Join(dest, p)); err != nil {
			t.Errorf("missing %s", p)
		}
	}
	// The source is untouched.
	if _, err := os.Stat(filepath.Join(e.projects, "-work-alpha", sid+".jsonl")); err != nil {
		t.Error(err)
	}
	// A second run imports nothing.
	res = e.run(false, nil)
	if res.Count(ActImport) != 0 || res.Count(ActExists) != 1 {
		t.Errorf("second run %+v", res.Items)
	}
	if boxes, _ := e.store.List(); len(boxes) != 1 {
		t.Errorf("%d boxes", len(boxes))
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	e := newEnv(t)
	sid := e.transcript("-work-alpha", "T", false)
	e.entry("h1", "2026-01-02T10:00:00Z", "claude-box", "/home/test/alpha", sid)
	res := e.run(true, nil)
	if res.Count(ActImport) != 1 {
		t.Fatalf("%+v", res.Items)
	}
	if _, err := os.Stat(e.store.Root); !os.IsNotExist(err) {
		t.Errorf("store folder exists: %v", err)
	}
	var out bytes.Buffer
	Print(&out, res, true)
	if !strings.Contains(out.String(), "WOULD IMPORT") || !strings.Contains(out.String(), "nothing was written") {
		t.Errorf("output %q", out.String())
	}
}

func TestMissingHostFolderStillImports(t *testing.T) {
	e := newEnv(t)
	sid := e.transcript("-work-gone", "T", false)
	e.entry("h1", "2026-01-02T10:00:00Z", "claude-box", "/home/test/gone", sid)
	res := e.run(false, nil)
	it := find(t, res, sid)
	if it.Action != ActImport || !strings.Contains(strings.Join(it.Notes, "|"), "host folder is gone") {
		t.Fatalf("%+v", it)
	}
	b, _ := e.store.Load(it.BoxID)
	if b.Repo == nil || b.Repo.ID != "gone" || b.Repo.Source != box.RepoFolder {
		t.Errorf("repo %+v", b.Repo)
	}
}

func TestOrphans(t *testing.T) {
	e := newEnv(t)
	orphan := e.transcript("-work-delta", "Orphan", false)
	hostSession := e.transcript("-home-test-code-epsilon", "Host", false)
	e.entry("h1", "2026-01-02T10:00:00Z", "pi-box", "/home/test/pi", "")
	e.entry("h2", "2026-01-02T10:00:00Z", "claude-box", "/home/test/nosession", "")

	res := e.run(false, nil)
	if find(t, res, orphan).Action != ActRefuse {
		t.Errorf("orphan without map: %+v", find(t, res, orphan))
	}
	_ = hostSession
	hostSkipped := false
	for _, it := range res.Items {
		if it.Subject == "-home-test-code-epsilon" && it.Action == ActSkip {
			hostSkipped = true
		}
	}
	if !hostSkipped || res.Count(ActSkip) != 3 {
		t.Errorf("host folder not skipped: %+v", res.Items)
	}
	if res.Count(ActImport) != 0 {
		t.Error("something was imported")
	}
	if boxes, _ := e.store.List(); len(boxes) != 0 {
		t.Error("boxes created")
	}

	res = e.run(false, map[string]string{"delta": "/home/test/delta", "zeta": "/home/test/zeta"})
	it := find(t, res, orphan)
	if it.Action != ActImport {
		t.Fatalf("%+v", it)
	}
	b, _ := e.store.Load(it.BoxID)
	if b.Primary.Host != "/home/test/delta" || b.Primary.Box != "/work/delta" || b.Title != "Orphan" {
		t.Errorf("box %+v", b)
	}
	if b.CreatedAt.Format("15:04") != "10:00" || b.LastActiveAt.Format("15:04") != "11:00" {
		t.Errorf("times %v %v", b.CreatedAt, b.LastActiveAt)
	}
	var out bytes.Buffer
	Print(&out, res, false)
	if !strings.Contains(out.String(), "zeta") {
		t.Errorf("unused map not reported: %s", out.String())
	}
}

func TestParseArgs(t *testing.T) {
	p, notes := parseArgs([]string{"-m", "a:rw", "-p", "x", "-n", "name", "--stealth", "-m=b", "--", "--resume", "id"})
	if len(p.mounts) != 2 || p.mounts[0] != "a:rw" || p.mounts[1] != "b" || p.profile != "x" {
		t.Errorf("%+v", p)
	}
	if got := fmt.Sprint(notes); got != "[dropped -n dropped --stealth]" {
		t.Errorf("%s", got)
	}
}

func TestOrderedSortsByPathAndGroupsRefused(t *testing.T) {
	items := []Item{
		{Action: ActSkip, Subject: "-Users-x"},
		{Action: ActImport, Host: "/home/test/zeta"},
		{Action: ActRefuse, Folder: "alpha", Session: "r1"},
		{Action: ActImport, Host: "/home/test/b/alpha"},
		{Action: ActRefuse, Folder: "nowhere", Session: "r2"},
		{Action: ActSkip, Host: "/home/test/a/alpha"},
	}
	var got []string
	for _, it := range ordered(items) {
		got = append(got, it.Host+it.Session+it.Subject)
	}
	want := []string{"/home/test/a/alpha", "/home/test/b/alpha", "r1", "/home/test/zeta", "r2", "-Users-x"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("order:\n got  %v\n want %v", got, want)
	}
}

const thinkLine = `{"type":"assistant","uuid":"a1","parentUuid":null,"timestamp":"2026-01-02T11:00:00Z","message":{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"SIGX"},{"type":"text","text":"hi"}]}}`

// signedEnv imports one session with a signed thinking block and returns the box.
func signedEnv(t *testing.T) (*env, *box.Box) {
	e := newEnv(t)
	sid := uuid.NewString()
	e.write(filepath.Join(e.projects, "-work-alpha", sid+".jsonl"),
		`{"type":"user","timestamp":"2026-01-02T10:00:00Z","message":{"role":"user","content":"placeholder prompt"}}`+"\n"+thinkLine+"\n")
	e.write(filepath.Join(e.projects, "-work-alpha", sid, "subagents", "agent-1.jsonl"), thinkLine+"\n")
	e.entry("h1", "2026-01-02T10:00:00Z", "claude-box", filepath.Join(e.root, "alpha"), sid)
	e.run(false, nil)
	boxes, _ := e.store.List()
	if len(boxes) != 1 {
		t.Fatalf("%d boxes", len(boxes))
	}
	return e, boxes[0]
}

func transcriptOf(e *env, b *box.Box) string {
	return filepath.Join(e.store.StateDir(b.ID), ".claude/projects/-work-alpha", b.SessionID+".jsonl")
}

func TestImportRewritesForNewAccount(t *testing.T) {
	e, b := signedEnv(t)
	data, _ := os.ReadFile(transcriptOf(e, b))
	if strings.Contains(string(data), "SIGX") {
		t.Error("signature left in the imported transcript")
	}
	if b.ImportedFrom.Rewrite == nil || b.ImportedFrom.Rewrite.Rules != 1 {
		t.Errorf("rewrite %+v", b.ImportedFrom.Rewrite)
	}
	orig, err := os.ReadFile(filepath.Join(e.store.Dir(b.ID), "imported/original/.claude/projects/-work-alpha", b.SessionID+".jsonl"))
	if err != nil || !strings.Contains(string(orig), "SIGX") {
		t.Errorf("original not saved: %v", err)
	}
	// The source stays untouched.
	src, _ := os.ReadFile(filepath.Join(e.projects, "-work-alpha", b.SessionID+".jsonl"))
	if !strings.Contains(string(src), "SIGX") {
		t.Error("source was modified")
	}
}

// oldBox puts a box into the state of an import made before the rewrite existed.
func oldBox(t *testing.T, e *env, b *box.Box) {
	e.write(transcriptOf(e, b), `{"type":"user","timestamp":"2026-01-02T10:00:00Z","message":{"role":"user","content":"p"}}`+"\n"+thinkLine+"\n")
	if _, err := e.store.Update(b.ID, func(x *box.Box) { x.ImportedFrom.Rewrite = nil }); err != nil {
		t.Fatal(err)
	}
}

func TestRewriteExisting(t *testing.T) {
	e, b := signedEnv(t)
	oldBox(t, e, b)
	o := e.opts(true, nil)
	items, err := RewriteExisting(o)
	if err != nil || len(items) != 1 || items[0].Action != RwRewrite {
		t.Fatalf("%+v %v", items, err)
	}
	if d, _ := os.ReadFile(transcriptOf(e, b)); !strings.Contains(string(d), "SIGX") {
		t.Error("dry run wrote")
	}
	var buf bytes.Buffer
	PrintRewrite(&buf, items, true)
	if !strings.Contains(buf.String(), "WOULD REWRITE") || !strings.Contains(buf.String(), "Summary: 1 would rewrite") {
		t.Errorf("output %q", buf.String())
	}
	o.DryRun = false
	items, err = RewriteExisting(o)
	if err != nil || items[0].Action != RwRewrite {
		t.Fatalf("%+v %v", items, err)
	}
	if d, _ := os.ReadFile(transcriptOf(e, b)); strings.Contains(string(d), "SIGX") {
		t.Error("not rewritten")
	}
	if nb, _ := e.store.Load(b.ID); nb.ImportedFrom.Rewrite == nil {
		t.Error("rewrite not recorded")
	}
	items, _ = RewriteExisting(o)
	if items[0].Action != RwCurrent {
		t.Errorf("second run %+v", items)
	}
}

func TestRewriteExistingRefusesRunning(t *testing.T) {
	e, b := signedEnv(t)
	oldBox(t, e, b)
	lock, err := e.store.Lock(b.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	items, err := RewriteExisting(e.opts(false, nil))
	if err != nil || items[0].Action != RwRunning {
		t.Fatalf("%+v %v", items, err)
	}
	if d, _ := os.ReadFile(transcriptOf(e, b)); !strings.Contains(string(d), "SIGX") {
		t.Error("running box was rewritten")
	}
}

func TestRewriteExistingRefusesSymlink(t *testing.T) {
	e, b := signedEnv(t)
	oldBox(t, e, b)
	p := transcriptOf(e, b)
	data, _ := os.ReadFile(p)
	target := filepath.Join(e.root, "real.jsonl")
	os.WriteFile(target, data, 0o644)
	os.Remove(p)
	os.Symlink(target, p)
	items, err := RewriteExisting(e.opts(false, nil))
	if err != nil || items[0].Action != RwFailed {
		t.Fatalf("%+v %v", items, err)
	}
	if d, _ := os.ReadFile(target); !strings.Contains(string(d), "SIGX") {
		t.Error("symlink target changed")
	}
}
