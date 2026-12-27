// Command mkfixture writes a scrubbed copy of a Claude Code transcript into
// testdata/claude/<name>/. It is run by hand, never by tests.
//
//	mkfixture -src claude-box-sessions/claude-projects -project -work-dotfiles \
//	    -session UUID -out testdata/claude/continued [-sidecar] [-no-title]
//
// The copy keeps record types and JSON structure, replaces message text with
// neutral text, drops records that contain full prompts, and keeps at most
// MaxRecords records. The fixture's box path is /work/proj.
package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// MaxRecords is the largest number of records kept in one transcript.
const MaxRecords = 40

// FixtureBoxPath is the primary folder path inside the box used by fixtures.
const FixtureBoxPath = "/work/proj"

// FixtureProjectDir is the encoded form of FixtureBoxPath.
const FixtureProjectDir = "-work-proj"

var droppedTypes = map[string]bool{
	"api-request": true, "api-request-blob": true, "api-request-shape": true,
	"api-request-route": true, "call-started": true, "session-owner": true,
	"queue-operation": true,
}

var workRE = regexp.MustCompile(`/work/[A-Za-z0-9_.-]+`)

var secretRE = regexp.MustCompile(`sk-ant-[A-Za-z0-9_-]+`)

type scrubber struct {
	users   int
	replies int
	noTitle bool
}

func main() {
	src := flag.String("src", "", "claude-projects folder")
	project := flag.String("project", "", "project folder name, e.g. -work-dotfiles")
	session := flag.String("session", "", "session UUID")
	out := flag.String("out", "", "fixture folder, e.g. testdata/claude/simple")
	sidecar := flag.Bool("sidecar", false, "write a synthetic sidecar folder")
	noTitle := flag.Bool("no-title", false, "drop title records")
	flag.Parse()
	if *src == "" || *project == "" || *session == "" || *out == "" {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(*src, *project, *session, *out, *sidecar, *noTitle); err != nil {
		fmt.Fprintln(os.Stderr, "mkfixture:", err)
		os.Exit(1)
	}
}

func run(src, project, session, out string, sidecar, noTitle bool) error {
	in, err := os.Open(filepath.Join(src, project, session+".jsonl"))
	if err != nil {
		return err
	}
	defer in.Close()
	var recs []map[string]any
	sc := bufio.NewScanner(in)
	sc.Buffer(make([]byte, 1<<20), 256<<20)
	for sc.Scan() {
		var r map[string]any
		if err := json.Unmarshal(sc.Bytes(), &r); err != nil {
			return err
		}
		recs = append(recs, r)
	}
	if err := sc.Err(); err != nil {
		return err
	}
	s := &scrubber{noTitle: noTitle}
	kept := Select(recs, noTitle)
	dir := filepath.Join(out, "state", ".claude", "projects", FixtureProjectDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.Create(filepath.Join(dir, session+".jsonl"))
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	for _, r := range kept {
		data, err := json.Marshal(s.record(r))
		if err != nil {
			return err
		}
		w.Write(data)
		w.WriteByte('\n')
	}
	if err := w.Flush(); err != nil {
		return err
	}
	if sidecar {
		return writeSidecar(filepath.Join(dir, session), session)
	}
	return nil
}

// Select chooses at most MaxRecords records, keeping the title and
// continuation records and the conversation, in their original order.
func Select(recs []map[string]any, noTitle bool) []map[string]any {
	var live []map[string]any
	for _, r := range recs {
		t, _ := r["type"].(string)
		if droppedTypes[t] {
			continue
		}
		if noTitle && (t == "ai-title" || t == "custom-title" || t == "agent-name") {
			continue
		}
		live = append(live, r)
	}
	keep := make([]bool, len(live))
	last := map[string]int{}
	for i, r := range live {
		t, _ := r["type"].(string)
		if t == "ai-title" || t == "custom-title" || t == "continued-in" {
			last[t] = i
		}
	}
	budget := MaxRecords
	for _, i := range last {
		keep[i] = true
		budget--
	}
	isConv := func(r map[string]any) bool {
		t, _ := r["type"].(string)
		return t == "user" || t == "assistant"
	}
	for i, r := range live {
		if budget > 0 && !keep[i] && isConv(r) {
			keep[i] = true
			budget--
		}
	}
	for i, r := range live {
		if budget > 0 && !keep[i] && !isConv(r) {
			keep[i] = true
			budget--
		}
	}
	var out []map[string]any
	for i, r := range live {
		if keep[i] {
			out = append(out, r)
		}
	}
	return out
}

func (s *scrubber) str(v string) string {
	v = strings.ReplaceAll(v, "/Users/johan", "/Users/test")
	v = workRE.ReplaceAllString(v, FixtureBoxPath)
	v = secretRE.ReplaceAllString(v, "sk-ant-REDACTED")
	if len(v) > 200 {
		v = v[:200]
	}
	return v
}

// generic scrubs every string in a value.
func (s *scrubber) generic(v any) any {
	switch x := v.(type) {
	case string:
		return s.str(x)
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = s.generic(e)
		}
		return out
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, e := range x {
			out[k] = s.generic(e)
		}
		return out
	}
	return v
}

func (s *scrubber) record(r map[string]any) map[string]any {
	t, _ := r["type"].(string)
	out := map[string]any{}
	for k, v := range r {
		out[k] = s.generic(v)
	}
	switch t {
	case "user", "assistant":
		delete(out, "toolUseResult")
		delete(out, "permissionDecision")
		if w, ok := out["wireToolInputs"]; ok {
			out["wireToolInputs"] = neutralInput(w)
		}
		if m, ok := out["message"].(map[string]any); ok {
			m["content"] = s.content(t, r["message"].(map[string]any)["content"], r["isMeta"] == true)
		}
	case "system":
		out["content"] = "System message."
	case "ai-title":
		out["aiTitle"] = "Fixture AI title"
	case "custom-title":
		out["customTitle"] = "Fixture custom title"
	case "agent-name":
		out["agentName"] = "Fixture custom title"
	case "attachment":
		if a, ok := r["attachment"].(map[string]any); ok {
			out["attachment"] = map[string]any{"type": a["type"]}
		}
	case "file-history-snapshot":
		if snap, ok := out["snapshot"].(map[string]any); ok {
			snap["trackedFileBackups"] = map[string]any{}
		}
	}
	return out
}

func (s *scrubber) content(role string, c any, meta bool) any {
	switch x := c.(type) {
	case string:
		return s.text(role, x, meta)
	case []any:
		out := make([]any, 0, len(x))
		for _, b := range x {
			blk, ok := b.(map[string]any)
			if !ok {
				continue
			}
			nb := map[string]any{}
			for k, v := range blk {
				nb[k] = v
			}
			switch blk["type"] {
			case "text":
				nb["text"] = s.text(role, fmt.Sprint(blk["text"]), meta)
			case "thinking":
				nb["thinking"] = "Thinking."
				delete(nb, "signature")
			case "tool_use":
				nb["input"] = neutralInput(blk["input"])
			case "tool_result":
				nb["content"] = "Tool output."
			default:
				nb = map[string]any{"type": blk["type"]}
			}
			out = append(out, s.generic(nb))
		}
		return out
	}
	return c
}

var tagRE = regexp.MustCompile(`^<(system-reminder|command-name|local-command-stdout|local-command-caveat|command-message)`)

func (s *scrubber) text(role, v string, meta bool) string {
	if m := tagRE.FindStringSubmatch(strings.TrimSpace(v)); m != nil {
		return fmt.Sprintf("<%s>Neutral injected text.</%s>", m[1], m[1])
	}
	if meta {
		return "Injected context."
	}
	if role == "user" {
		s.users++
		return fmt.Sprintf("This is user prompt number %d in the fixture", s.users)
	}
	s.replies++
	return fmt.Sprintf("This is assistant reply number %d in the fixture", s.replies)
}

func neutralInput(v any) any {
	switch x := v.(type) {
	case map[string]any:
		out := map[string]any{}
		for k, e := range x {
			if str, ok := e.(string); ok {
				switch k {
				case "command":
					out[k] = "echo example"
				case "file_path", "path", "notebook_path":
					out[k] = "/work/proj/example.txt"
				case "url":
					out[k] = "https://example.com/"
				case "pattern", "query":
					out[k] = "example"
				default:
					_ = str
					out[k] = "value"
				}
				continue
			}
			out[k] = neutralInput(e)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, e := range x {
			out[i] = neutralInput(e)
		}
		return out
	case string:
		return "value"
	}
	return v
}

// writeSidecar writes a small synthetic sidecar folder with subagent and
// tool result files.
func writeSidecar(dir, session string) error {
	sub := filepath.Join(dir, "subagents")
	tr := filepath.Join(dir, "tool-results")
	for _, d := range []string{sub, tr} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	agent := `{"parentUuid":null,"isSidechain":true,"agentId":"a0000000000000001","type":"user","message":{"role":"user","content":"This is a subagent prompt in the fixture"},"uuid":"00000000-0000-4000-8000-000000000001","timestamp":"2026-12-01T10:00:00.000Z","sessionId":"` + session + `"}` + "\n"
	files := map[string]string{
		filepath.Join(sub, "agent-a0000000000000001.jsonl"):     agent,
		filepath.Join(sub, "agent-a0000000000000001.meta.json"): `{"agentType":"general-purpose","description":"Fixture subagent"}` + "\n",
		filepath.Join(tr, "t0000001.txt"):                       "Neutral tool output.\n",
	}
	for p, c := range files {
		if err := os.WriteFile(p, []byte(c), 0o644); err != nil {
			return err
		}
	}
	return nil
}
