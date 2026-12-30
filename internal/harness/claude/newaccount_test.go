package claude

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/internal/harness"
)

const (
	lUser  = `{"type":"user","uuid":"u1","parentUuid":null,"message":{"role":"user","content":"hello"}}`
	lThink = `{"type":"assistant","uuid":"a1","parentUuid":"u1","message":{"id":"m1","role":"assistant","content":[{"type":"thinking","thinking":"","signature":"SIG"}]}}`
	lTool  = `{"type":"assistant","uuid":"a2","parentUuid":"a1","message":{"id":"m1","role":"assistant","content":[{"type":"tool_use","id":"t1","name":"X","input":{}}]}}`
	lRed   = `{"type":"assistant","uuid":"a3","parentUuid":"a2","message":{"id":"m2","role":"assistant","content":[{"type":"redacted_thinking","data":"ENC"},{"type":"text","text":"answer"}]}}`
	// lRef is emptied but referenced by logicalParentUuid, so it stays.
	lRef  = `{"type":"assistant","uuid":"a4","parentUuid":"a3","message":{"role":"assistant","content":[{"type":"thinking","thinking":"x","signature":"S"}]}}`
	lNext = `{"type":"user","uuid":"u2","parentUuid":"a4","logicalParentUuid":"a4","message":{"role":"user","content":"more"}}`
	lSrv  = `{"type":"assistant","uuid":"a5","parentUuid":"u2","message":{"role":"assistant","content":[{"type":"server_tool_use","id":"s","name":"web_search","input":{}},{"type":"web_search_tool_result","tool_use_id":"s","content":[{"encrypted_content":"E"}]},{"type":"text","text":"t","citations":[{"encrypted_index":"I"}]}]}}`
	lBlob = `{"type":"api-request-blob","hash":"h","message":{"role":"assistant","content":[{"type":"thinking","thinking":"","signature":"SIG"}]}}`
)

func fixture(t *testing.T) (state string, s harness.Session, main, sub string) {
	state = t.TempDir()
	dir := filepath.Join(state, ".claude", "projects", "-work-x")
	main = filepath.Join(dir, "sid.jsonl")
	sub = filepath.Join(dir, "sid", "subagents", "agent-1.jsonl")
	os.MkdirAll(filepath.Dir(sub), 0o755)
	body := strings.Join([]string{lUser, lThink, lTool, lRed, lRef, lNext, lSrv, lBlob}, "\n") + "\n"
	os.WriteFile(main, []byte(body), 0o644)
	os.WriteFile(sub, []byte(lUser+"\n"+lBlob+"\n"), 0o644)
	s = harness.Session{ID: "sid", Files: []string{main, filepath.Join(dir, "sid")}}
	return
}

func read(t *testing.T, p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestPrepareForNewAccount(t *testing.T) {
	state, s, main, sub := fixture(t)
	orig := filepath.Join(t.TempDir(), "orig")
	o := harness.PrepareOptions{StateDir: state, OriginalsDir: orig}
	var a Adapter
	res, err := a.PrepareForNewAccount(s, o)
	if err != nil {
		t.Fatal(err)
	}
	if res.Files != 2 || res.Dropped != 1 {
		t.Errorf("result %+v", res)
	}
	got := read(t, main)
	for _, bad := range []string{"SIG", "ENC", "thinking", "encrypted", "server_tool_use", "citations"} {
		if strings.Contains(got, bad) {
			t.Errorf("%q still in transcript", bad)
		}
	}
	lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n")
	// Untouched lines stay identical.
	if lines[0] != lUser || lines[1] != strings.Replace(lTool, `"parentUuid":"a1"`, `"parentUuid":"u1"`, 1) {
		t.Errorf("lines changed unexpectedly:\n%s", got)
	}
	if lines[4] != lNext {
		t.Errorf("referenced record's neighbour changed: %s", lines[4])
	}
	// Record with logical reference stays with a placeholder.
	if !strings.Contains(got, `"uuid":"a4"`) || !strings.Contains(got, `(omitted)`) {
		t.Errorf("a4 handling: %s", got)
	}
	if !strings.Contains(lines[2], `"content":[{"type":"text","text":"answer"}]`) {
		t.Errorf("redacted line: %s", lines[2])
	}
	if !strings.Contains(got, `{"text":"t","type":"text"}`) {
		t.Errorf("text block: %s", got)
	}
	// Subagent: user line identical, blob emptied to a placeholder.
	sg := read(t, sub)
	if !strings.HasPrefix(sg, lUser+"\n") || !strings.Contains(sg, "(omitted)") || strings.Contains(sg, "SIG") {
		t.Errorf("subagent: %s", sg)
	}
	// Originals saved.
	om := read(t, filepath.Join(orig, ".claude/projects/-work-x/sid.jsonl"))
	if !strings.Contains(om, "SIG") {
		t.Errorf("original not saved")
	}
	if _, err := os.Stat(filepath.Join(orig, ".claude/projects/-work-x/sid/subagents/agent-1.jsonl")); err != nil {
		t.Error(err)
	}
	// Idempotent; originals stay.
	res, err = a.PrepareForNewAccount(s, o)
	if err != nil || res.Files != 0 || res.Removed != 0 || res.Dropped != 0 || res.Kept != 6 {
		t.Errorf("second run %+v %v", res, err)
	}
	if read(t, main) != got || read(t, filepath.Join(orig, ".claude/projects/-work-x/sid.jsonl")) != om {
		t.Error("second run changed files")
	}
}

func TestPrepareOriginalNotOverwritten(t *testing.T) {
	state, s, main, _ := fixture(t)
	orig := t.TempDir()
	dst := filepath.Join(orig, ".claude/projects/-work-x/sid.jsonl")
	os.MkdirAll(filepath.Dir(dst), 0o755)
	os.WriteFile(dst, []byte("keep"), 0o644)
	var a Adapter
	if _, err := a.PrepareForNewAccount(s, harness.PrepareOptions{StateDir: state, OriginalsDir: orig}); err != nil {
		t.Fatal(err)
	}
	if read(t, dst) != "keep" {
		t.Error("original overwritten")
	}
	if strings.Contains(read(t, main), "SIG") {
		t.Error("not rewritten")
	}
}

func TestPrepareDryRun(t *testing.T) {
	state, s, main, _ := fixture(t)
	before := read(t, main)
	orig := filepath.Join(t.TempDir(), "o")
	var a Adapter
	res, err := a.PrepareForNewAccount(s, harness.PrepareOptions{StateDir: state, OriginalsDir: orig, DryRun: true})
	if err != nil || res.Files != 2 {
		t.Fatalf("%+v %v", res, err)
	}
	if read(t, main) != before {
		t.Error("dry run wrote")
	}
	if _, err := os.Stat(orig); err == nil {
		t.Error("dry run saved originals")
	}
}

func TestPrepareRefusesSymlink(t *testing.T) {
	state, s, main, _ := fixture(t)
	target := filepath.Join(t.TempDir(), "real.jsonl")
	data, _ := os.ReadFile(main)
	os.WriteFile(target, data, 0o644)
	os.Remove(main)
	if err := os.Symlink(target, main); err != nil {
		t.Fatal(err)
	}
	var a Adapter
	_, err := a.PrepareForNewAccount(s, harness.PrepareOptions{StateDir: state, OriginalsDir: t.TempDir()})
	if err == nil || !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("err %v", err)
	}
	if !bytes.Equal(mustRead(t, target), data) {
		t.Error("target changed")
	}
}

func mustRead(t *testing.T, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
