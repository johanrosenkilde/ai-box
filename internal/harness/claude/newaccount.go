package claude

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"

	"github.com/johanrosenkilde/ai-box/internal/harness"
)

// newAccountRules is the version of the rules below. It increases whenever a
// rule is added or changed, so that already rewritten boxes are rewritten again.
//
// Rules, applied to every record whose message.content is an array (assistant
// records and api-request-blob records alike):
//
//  1. Blocks of type thinking and redacted_thinking are removed. Their
//     signatures are verified against the organization that created them.
//  2. Blocks of the server-side tool types in serverBlockTypes are removed.
//     They hold encrypted content or IDs that are bound to the organization.
//  3. The citations field of text blocks is removed, because it can hold
//     encrypted indices.
//
// Everything else stays as it is. A record that rule 1 to 3 leave with empty
// content is dropped when only parentUuid fields of other records refer to
// its uuid; those records then point to its parent. Otherwise it keeps a
// placeholder text block.
const newAccountRules = 1

var removedTypes = map[string]bool{"thinking": true, "redacted_thinking": true}

var serverBlockTypes = map[string]bool{
	"server_tool_use":                        true,
	"web_search_tool_result":                 true,
	"web_fetch_tool_result":                  true,
	"code_execution_tool_result":             true,
	"bash_code_execution_tool_result":        true,
	"text_editor_code_execution_tool_result": true,
	"tool_search_tool_result":                true,
}

const placeholderContent = `[{"type":"text","text":"(omitted)"}]`

// NewAccountRules returns the version of the rewrite rules.
func (*Adapter) NewAccountRules() int { return newAccountRules }

// PrepareForNewAccount rewrites the session's transcript and the transcripts
// in its sidecar folder, as described at newAccountRules. A file is copied to
// o.OriginalsDir before it changes, unless a copy exists. Symlinked
// transcripts are refused.
func (*Adapter) PrepareForNewAccount(s harness.Session, o harness.PrepareOptions) (harness.Prepared, error) {
	var total harness.Prepared
	var files []string
	for _, f := range s.Files {
		info, err := os.Lstat(f)
		if err != nil {
			return total, err
		}
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			return total, fmt.Errorf("claude: refusing symlink %s", f)
		case info.IsDir():
			err := filepath.WalkDir(f, func(p string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if d.IsDir() || !strings.HasSuffix(p, ".jsonl") {
					return nil
				}
				if !d.Type().IsRegular() {
					return fmt.Errorf("claude: refusing %s, which isn't a regular file", p)
				}
				files = append(files, p)
				return nil
			})
			if err != nil {
				return total, err
			}
		case info.Mode().IsRegular():
			files = append(files, f)
		default:
			return total, fmt.Errorf("claude: refusing %s, which isn't a regular file", f)
		}
	}
	for _, p := range files {
		res, changed, err := rewriteFile(p, o)
		if err != nil {
			return total, fmt.Errorf("%s: %w", p, err)
		}
		if changed {
			total.Files++
		}
		total.Removed += res.Removed
		total.Dropped += res.Dropped
		total.Kept += res.Kept
	}
	return total, nil
}

// readRegular reads a regular file without following a symlink.
func readRegular(path string) ([]byte, os.FileInfo, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, fmt.Errorf("not a regular file")
	}
	data, err := io.ReadAll(f)
	return data, info, err
}

type lineEdit struct {
	start, end int    // span of message.content in the line
	content    []byte // new content
	emptied    bool
	removed    int
	kept       int
	uuid       string
	parent     *string
	isAsst     bool
	drop       bool
}

func rewriteFile(path string, o harness.PrepareOptions) (harness.Prepared, bool, error) {
	data, info, err := readRegular(path)
	if err != nil {
		return harness.Prepared{}, false, err
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	edits := map[int]*lineEdit{}
	var res harness.Prepared
	for i, line := range lines {
		if !bytes.Contains(line, []byte(`"thinking"`)) && !bytes.Contains(line, []byte(`"redacted_thinking"`)) &&
			!bytes.Contains(line, []byte(`_tool_result"`)) && !bytes.Contains(line, []byte(`"server_tool_use"`)) &&
			!bytes.Contains(line, []byte(`"citations"`)) {
			res.Kept += countBlocks(line)
			continue
		}
		if e := planLine(line); e != nil {
			edits[i] = e
			res.Removed += e.removed
			res.Kept += e.kept
		} else {
			res.Kept += countBlocks(line)
		}
	}
	if len(edits) == 0 {
		return res, false, nil
	}
	// Decide which emptied records can be dropped.
	dropped := map[string]*string{}
	candidates := map[string]bool{}
	for _, e := range edits {
		if e.emptied && e.isAsst && e.uuid != "" {
			candidates[e.uuid] = true
		}
	}
	var counts uuidCounts
	if len(candidates) > 0 {
		counts = countUUIDs(data, candidates)
	}
	for _, e := range edits {
		if !candidates[e.uuid] || !e.emptied || !e.isAsst {
			continue
		}
		own, refs := counts.own[e.uuid], counts.refs[e.uuid]
		if own == 1 && counts.total[e.uuid] == own+refs {
			e.drop = true
			dropped[e.uuid] = e.parent
		}
	}
	resolve := func(u string) *string {
		p := dropped[u]
		for p != nil {
			next, ok := dropped[*p]
			if !ok {
				break
			}
			p = next
		}
		return p
	}
	var out bytes.Buffer
	pat := []byte(`"parentUuid":"`)
	for i, line := range lines {
		e := edits[i]
		if e != nil && e.drop {
			res.Dropped++
			res.Removed -= 0
			continue
		}
		if e != nil {
			content := e.content
			if e.emptied {
				content = []byte(placeholderContent)
			}
			line = append(append(append([]byte{}, line[:e.start]...), content...), line[e.end:]...)
		}
		if len(dropped) > 0 {
			if at := bytes.Index(line, pat); at >= 0 {
				from := at + len(pat)
				if n := bytes.IndexByte(line[from:], '"'); n >= 0 {
					u := string(line[from : from+n])
					if _, ok := dropped[u]; ok {
						repl := []byte("null")
						if p := resolve(u); p != nil {
							repl = []byte(`"` + *p + `"`)
						}
						line = append(append(append([]byte{}, line[:at+len(pat)-1]...), repl...), line[from+n+1:]...)
					}
				}
			}
		}
		out.Write(line)
	}
	if o.DryRun {
		return res, true, nil
	}
	if err := saveOriginal(path, o); err != nil {
		return res, false, err
	}
	if err := writeAtomic(path, out.Bytes(), info); err != nil {
		return res, false, err
	}
	return res, true, nil
}

// planLine returns the edit for a record line, or nil when it stays as is.
func planLine(line []byte) *lineEdit {
	start, end, ok := findContent(line)
	if !ok || line[start] != '[' {
		return nil
	}
	var blocks []json.RawMessage
	if json.Unmarshal(line[start:end], &blocks) != nil {
		return nil
	}
	e := &lineEdit{start: start, end: end}
	var kept []json.RawMessage
	for _, b := range blocks {
		var h struct {
			Type      string          `json:"type"`
			Citations json.RawMessage `json:"citations"`
		}
		if json.Unmarshal(b, &h) != nil {
			kept = append(kept, b)
			continue
		}
		switch {
		case removedTypes[h.Type] || serverBlockTypes[h.Type]:
			e.removed++
		case h.Type == "text" && h.Citations != nil:
			var m map[string]json.RawMessage
			if json.Unmarshal(b, &m) != nil {
				kept = append(kept, b)
				continue
			}
			delete(m, "citations")
			nb, err := json.Marshal(m)
			if err != nil {
				kept = append(kept, b)
				continue
			}
			kept = append(kept, nb)
			e.removed++
		default:
			kept = append(kept, b)
		}
	}
	if e.removed == 0 {
		return nil
	}
	e.content = append(append([]byte("["), bytes.Join(rawStrings(kept), []byte(","))...), ']')
	e.emptied = len(kept) == 0
	e.kept = len(kept)
	var h struct {
		Type   string  `json:"type"`
		UUID   string  `json:"uuid"`
		Parent *string `json:"parentUuid"`
	}
	if json.Unmarshal(line, &h) == nil {
		e.uuid, e.parent, e.isAsst = h.UUID, h.Parent, h.Type == "assistant"
	}
	return e
}

func rawStrings(in []json.RawMessage) [][]byte {
	out := make([][]byte, len(in))
	for i, r := range in {
		out[i] = r
	}
	return out
}

// findContent returns the byte span of the top-level message.content value.
func findContent(line []byte) (start, end int, ok bool) {
	ms, me, ok := findKey(line, 0, len(line), "message")
	if !ok {
		return 0, 0, false
	}
	return findKey(line, ms, me, "content")
}

// findKey finds the value of key in the JSON object at line[from:to].
func findKey(line []byte, from, to int, key string) (int, int, bool) {
	dec := json.NewDecoder(bytes.NewReader(line[from:to]))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return 0, 0, false
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return 0, 0, false
		}
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return 0, 0, false
		}
		if k, _ := t.(string); k == key {
			e := from + int(dec.InputOffset())
			return e - len(raw), e, true
		}
	}
	return 0, 0, false
}

// saveOriginal copies the file to OriginalsDir unless a copy exists.
func saveOriginal(path string, o harness.PrepareOptions) error {
	rel, err := filepath.Rel(o.StateDir, path)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return fmt.Errorf("%s isn't inside the state folder", path)
	}
	dst := filepath.Join(o.OriginalsDir, rel)
	if _, err := os.Lstat(dst); err == nil {
		return nil
	}
	data, info, err := readRegular(path)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := out.Write(data); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

// writeAtomic replaces path through a temporary file in the same folder,
// keeping the mode and modification time.
func writeAtomic(path string, data []byte, info os.FileInfo) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".rewrite-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	fail := func(err error) error { tmp.Close(); os.Remove(name); return err }
	if _, err := tmp.Write(data); err != nil {
		return fail(err)
	}
	if err := tmp.Chmod(info.Mode().Perm()); err != nil {
		return fail(err)
	}
	if err := tmp.Close(); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Chtimes(name, info.ModTime(), info.ModTime()); err != nil {
		os.Remove(name)
		return err
	}
	if err := os.Rename(name, path); err != nil {
		os.Remove(name)
		return err
	}
	return nil
}

// uuidCounts holds, per UUID, how often it appears quoted anywhere in a file,
// as a record's own "uuid" and as a "parentUuid".
type uuidCounts struct {
	total, own, refs map[string]int
}

var (
	keyedID = regexp.MustCompile(`"(uuid|parentUuid)":"([^"\\]{1,64})"`)
)

// countUUIDs counts how often each candidate ID appears quoted in the file,
// in one pass for each kind of occurrence.
func countUUIDs(data []byte, candidates map[string]bool) uuidCounts {
	c := uuidCounts{total: map[string]int{}, own: map[string]int{}, refs: map[string]int{}}
	// Every quote can start a candidate, so overlapping matches count the
	// same way bytes.Count of the quoted ID does.
	for i := 0; i < len(data); i++ {
		if data[i] != '"' {
			continue
		}
		end := bytes.IndexByte(data[i+1:min(len(data), i+66)], '"')
		if end > 0 && candidates[string(data[i+1:i+1+end])] {
			c.total[string(data[i+1:i+1+end])]++
		}
	}
	for _, m := range keyedID.FindAllSubmatch(data, -1) {
		if string(m[1]) == "uuid" {
			c.own[string(m[2])]++
		} else {
			c.refs[string(m[2])]++
		}
	}
	return c
}

// countBlocks returns the number of content blocks in a record whose
// message.content is an array, and 0 for any other line.
func countBlocks(line []byte) int {
	if !bytes.Contains(line, []byte(`"content":[`)) {
		return 0
	}
	start, end, ok := findContent(line)
	if !ok || line[start] != '[' {
		return 0
	}
	var blocks []json.RawMessage
	if json.Unmarshal(line[start:end], &blocks) != nil {
		return 0
	}
	return len(blocks)
}
