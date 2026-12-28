package claude

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// record is the part of a transcript line that ai-box reads.
type record struct {
	Type                 string    `json:"type"`
	CustomTitle          string    `json:"customTitle"`
	AITitle              string    `json:"aiTitle"`
	ContinuedInSessionID string    `json:"continuedInSessionId"`
	IsMeta               bool      `json:"isMeta"`
	IsSidechain          bool      `json:"isSidechain"`
	Timestamp            time.Time `json:"timestamp"`
	Message              struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	} `json:"message"`
}

type block struct {
	Type  string          `json:"type"`
	Text  string          `json:"text"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// forEachLine calls fn with each line of the file. Lines can be several
// megabytes long, so it doesn't use a fixed buffer.
func forEachLine(path string, fn func(line []byte) bool) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 && !fn(line) {
			return nil
		}
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

type transcript struct {
	id        string
	path      string
	last      time.Time
	mtime     time.Time
	continued []string
}

// Session finds the box's conversation: the newest transcript under
// .claude/projects that no other transcript continues into.
func (*Adapter) Session(stateDir string) (harness.Session, bool, error) {
	paths, err := filepath.Glob(filepath.Join(stateDir, ".claude", "projects", "*", "*.jsonl"))
	if err != nil {
		return harness.Session{}, false, err
	}
	ts := map[string]*transcript{}
	for _, p := range paths {
		id := strings.TrimSuffix(filepath.Base(p), ".jsonl")
		t := &transcript{id: id, path: p}
		if info, err := os.Stat(p); err == nil {
			t.mtime = info.ModTime()
		}
		t.last = lastTimestamp(p)
		forEachLine(p, func(line []byte) bool {
			if bytes.Contains(line, []byte(`"continued-in"`)) {
				var r record
				if json.Unmarshal(line, &r) == nil && r.Type == "continued-in" && r.ContinuedInSessionID != "" {
					t.continued = append(t.continued, r.ContinuedInSessionID)
				}
			}
			return true
		})
		ts[id] = t
	}
	if len(ts) == 0 {
		return harness.Session{}, false, nil
	}
	superseded := map[string]bool{}
	for id, t := range ts {
		for _, next := range t.continued {
			if _, ok := ts[next]; ok && next != id {
				superseded[id] = true
			}
		}
	}
	var heads []*transcript
	for id, t := range ts {
		if !superseded[id] {
			heads = append(heads, t)
		}
	}
	if len(heads) == 0 {
		for _, t := range ts {
			heads = append(heads, t)
		}
	}
	sort.Slice(heads, func(i, j int) bool {
		a, b := heads[i], heads[j]
		if !a.last.Equal(b.last) {
			return a.last.After(b.last)
		}
		if !a.mtime.Equal(b.mtime) {
			return a.mtime.After(b.mtime)
		}
		return a.id < b.id
	})
	h := heads[0]
	s := harness.Session{ID: h.id, Files: []string{h.path}}
	if side := strings.TrimSuffix(h.path, ".jsonl"); isDir(side) {
		s.Files = append(s.Files, side)
	}
	return s, true, nil
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// lastTimestamp reads the time of the last record that has one, from the tail
// of the file.
func lastTimestamp(path string) time.Time {
	f, err := os.Open(path)
	if err != nil {
		return time.Time{}
	}
	defer f.Close()
	const tail = 256 << 10
	info, err := f.Stat()
	if err != nil {
		return time.Time{}
	}
	off := info.Size() - tail
	if off < 0 {
		off = 0
	}
	buf := make([]byte, info.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil && err != io.EOF {
		return time.Time{}
	}
	lines := bytes.Split(buf, []byte{'\n'})
	for i := len(lines) - 1; i >= 0; i-- {
		var r struct {
			Timestamp time.Time `json:"timestamp"`
		}
		if json.Unmarshal(lines[i], &r) == nil && !r.Timestamp.IsZero() {
			return r.Timestamp
		}
	}
	return time.Time{}
}

// Title is the last custom title, else the last generated title, else the
// first user prompt of more than a few words.
func (*Adapter) Title(s harness.Session) (string, error) {
	if len(s.Files) == 0 {
		return "", errors.New("session has no transcript")
	}
	var custom, ai, prompt string
	err := forEachLine(s.Files[0], func(line []byte) bool {
		isTitle := bytes.Contains(line, []byte(`"custom-title"`)) || bytes.Contains(line, []byte(`"ai-title"`))
		needPrompt := prompt == "" && bytes.Contains(line, []byte(`"user"`))
		if !isTitle && !needPrompt {
			return true
		}
		var r record
		if json.Unmarshal(line, &r) != nil {
			return true
		}
		switch r.Type {
		case "custom-title":
			custom = r.CustomTitle
		case "ai-title":
			ai = r.AITitle
		case "user":
			if prompt == "" && !r.IsMeta && !r.IsSidechain {
				for _, t := range userTexts(r) {
					if len(strings.Fields(t)) >= 4 {
						prompt = shorten(t, 80)
						break
					}
				}
			}
		}
		return true
	})
	if err != nil {
		return "", err
	}
	switch {
	case custom != "":
		return custom, nil
	case ai != "":
		return ai, nil
	}
	return prompt, nil
}

func shorten(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

var injectedPrefixes = []string{
	"<system-reminder", "<command-name", "<command-message", "<command-args",
	"<bash-input", "<bash-stdout", "<bash-stderr", "<local-command", "<ide_", "<user-prompt-submit-hook",
}

func injected(text string) bool {
	t := strings.TrimSpace(text)
	for _, p := range injectedPrefixes {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// userTexts returns the text a person typed in a user record. Tool results
// and injected context are left out.
func userTexts(r record) []string {
	var s string
	if json.Unmarshal(r.Message.Content, &s) == nil {
		if injected(s) {
			return nil
		}
		return []string{s}
	}
	var blocks []block
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		return nil
	}
	var out []string
	for _, b := range blocks {
		if b.Type == "text" && !injected(b.Text) {
			out = append(out, b.Text)
		}
	}
	return out
}

// Messages yields the conversation: what the user typed, what the assistant
// answered, and one line per tool call.
func (*Adapter) Messages(s harness.Session) iter.Seq2[harness.Message, error] {
	return func(yield func(harness.Message, error) bool) {
		if len(s.Files) == 0 {
			yield(harness.Message{}, errors.New("session has no transcript"))
			return
		}
		stopped := false
		err := forEachLine(s.Files[0], func(line []byte) bool {
			var r record
			if json.Unmarshal(line, &r) != nil {
				return true
			}
			if r.IsMeta || r.IsSidechain || (r.Type != "user" && r.Type != "assistant") {
				return true
			}
			var msgs []harness.Message
			if r.Type == "user" {
				for _, t := range userTexts(r) {
					msgs = append(msgs, harness.Message{Role: "user", Text: t, Time: r.Timestamp})
				}
			} else {
				msgs = assistantMessages(r)
			}
			for _, m := range msgs {
				if !yield(m, nil) {
					stopped = true
					return false
				}
			}
			return true
		})
		if err != nil && !stopped {
			yield(harness.Message{}, err)
		}
	}
}

func assistantMessages(r record) []harness.Message {
	var blocks []block
	if json.Unmarshal(r.Message.Content, &blocks) != nil {
		var s string
		if json.Unmarshal(r.Message.Content, &s) == nil && s != "" {
			return []harness.Message{{Role: "assistant", Text: s, Time: r.Timestamp}}
		}
		return nil
	}
	var out []harness.Message
	for _, b := range blocks {
		switch b.Type {
		case "text":
			if strings.TrimSpace(b.Text) != "" {
				out = append(out, harness.Message{Role: "assistant", Text: b.Text, Time: r.Timestamp})
			}
		case "tool_use":
			out = append(out, harness.Message{Role: "tool", Text: toolLine(b), Time: r.Timestamp})
		}
	}
	return out
}

// toolHintKeys are the tool input fields that make a good one-line hint.
var toolHintKeys = []string{"command", "file_path", "path", "notebook_path", "url", "pattern", "query", "description"}

func toolLine(b block) string {
	var in map[string]any
	json.Unmarshal(b.Input, &in)
	for _, k := range toolHintKeys {
		if v, ok := in[k].(string); ok && v != "" {
			return b.Name + ": " + shorten(v, 100)
		}
	}
	return b.Name
}

// Status reads the status file that Claude Code keeps for each running
// process under .claude/sessions.
func (*Adapter) Status(stateDir string) (harness.Status, error) {
	paths, err := filepath.Glob(filepath.Join(stateDir, ".claude", "sessions", "*.json"))
	if err != nil {
		return harness.Status{}, err
	}
	best := harness.Status{State: "unknown"}
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return harness.Status{}, err
		}
		var f struct {
			Status          string `json:"status"`
			StatusUpdatedAt int64  `json:"statusUpdatedAt"`
			UpdatedAt       int64  `json:"updatedAt"`
		}
		if json.Unmarshal(data, &f) != nil {
			continue
		}
		ms := f.StatusUpdatedAt
		if ms == 0 {
			ms = f.UpdatedAt
		}
		t := time.UnixMilli(ms).UTC()
		if t.After(best.Updated) {
			best = harness.Status{State: "unknown", Updated: t}
			if f.Status == "busy" || f.Status == "idle" {
				best.State = f.Status
			}
		}
	}
	return best, nil
}
