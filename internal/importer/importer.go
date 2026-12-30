// Package importer migrates claude-box sessions into ai-box boxes. It uses
// the box Store and the Claude adapter like a normal launch does; the rest of
// ai-box has no knowledge of claude-box.
package importer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/johanrosenkilde/ai-box/internal/box"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/harness/claude"
	"github.com/johanrosenkilde/ai-box/internal/mount"
	"github.com/johanrosenkilde/ai-box/internal/repo"
)

// Source is the value of ImportedFrom.Source.
const Source = "claude-box"

// Actions of a plan item.
const (
	ActImport   = "import"
	ActExists   = "exists"
	ActRefuse   = "refuse"
	ActSkip     = "skip"
	ActFailed   = "failed"
	workPrefix  = "-work-"
	historyProg = "claude-box"
)

// Options configures one run.
type Options struct {
	HistoryFile string
	ProjectsDir string
	// Maps maps the NAME of a -work-NAME folder to a host path.
	Maps    map[string]string
	DryRun  bool
	Store   *box.Store
	Adapter harness.Adapter
	Host    harness.HostInfo
	Git     repo.Git
}

// Item is one line of the plan.
type Item struct {
	Action  string
	Session string
	Host    string
	Title   string
	Notes   []string
	BoxID   string // set after a real import
	Subject string // what a skipped item is about, when it has no session
	Folder  string // folder name of a refused transcript, from -work-NAME
	box     box.Box
	src     string // transcript path
	memory  string // memory folder to copy, or ""
	sidecar string
}

// Result is the outcome of a run.
type Result struct {
	Items []Item
}

// Count returns the number of items with the action.
func (r Result) Count(action string) int {
	n := 0
	for _, it := range r.Items {
		if it.Action == action {
			n++
		}
	}
	return n
}

type entry struct {
	ID      string   `json:"id"`
	TS      string   `json:"ts"`
	Prog    string   `json:"prog"`
	Cwd     string   `json:"cwd"`
	Args    []string `json:"args"`
	Session string   `json:"session"`
	time    time.Time
}

type transcript struct {
	session string
	folder  string // folder name under the projects dir
	path    string
	mtime   time.Time
}

// Run plans the import and, unless DryRun is set, carries it out.
func Run(ctx context.Context, o Options) (Result, error) {
	items, err := Plan(ctx, o)
	if err != nil {
		return Result{}, err
	}
	res := Result{Items: items}
	if o.DryRun {
		return res, nil
	}
	for i := range res.Items {
		it := &res.Items[i]
		if it.Action != ActImport {
			continue
		}
		if err := apply(o, it); err != nil {
			it.Action = ActFailed
			it.Notes = append(it.Notes, err.Error())
		}
	}
	return res, nil
}

// Plan decides what happens to every history entry and transcript. It
// writes nothing.
func Plan(ctx context.Context, o Options) ([]Item, error) {
	data, err := os.ReadFile(o.HistoryFile)
	if err != nil {
		return nil, err
	}
	var hist []entry
	if err := json.Unmarshal(data, &hist); err != nil {
		return nil, fmt.Errorf("reading %s: %w", o.HistoryFile, err)
	}
	for i := range hist {
		hist[i].time, _ = time.Parse(time.RFC3339, hist[i].TS)
	}
	byFolder, bySession, err := scanProjects(o.ProjectsDir)
	if err != nil {
		return nil, err
	}
	existing := map[string]bool{}
	boxes, err := o.Store.List()
	if err != nil {
		return nil, err
	}
	for _, b := range boxes {
		if b.ImportedFrom != nil && b.ImportedFrom.Source == Source {
			existing[b.ImportedFrom.Session] = true
		}
	}

	var items []Item
	used := map[string]bool{}
	var order []string
	groups := map[string][]entry{}
	for _, e := range hist {
		if e.Prog != historyProg {
			items = append(items, Item{Action: ActSkip, Session: e.Session, Host: e.Cwd,
				Notes: []string{fmt.Sprintf("program %q is not supported", e.Prog)}})
			continue
		}
		if e.Session == "" {
			items = append(items, Item{Action: ActSkip, Host: e.Cwd,
				Notes: []string{"no session recorded"}})
			continue
		}
		if _, ok := groups[e.Session]; !ok {
			order = append(order, e.Session)
		}
		groups[e.Session] = append(groups[e.Session], e)
	}
	for _, sid := range order {
		es := groups[sid]
		sort.SliceStable(es, func(i, j int) bool { return es[i].time.Before(es[j].time) })
		newest, oldest := es[len(es)-1], es[0]
		used[sid] = true
		it := Item{Session: sid, Host: newest.Cwd}
		tr, ok := bySession[sid]
		if !ok {
			it.Action = ActSkip
			it.Notes = append(it.Notes, "no transcript found")
			items = append(items, it)
			continue
		}
		if existing[sid] {
			it.Action = ActExists
			it.Notes = append(it.Notes, "already imported")
			items = append(items, it)
			continue
		}
		it.Action = ActImport
		args, notes := parseArgs(newest.Args)
		it.Notes = append(it.Notes, notes...)
		if len(es) > 1 {
			it.Notes = append(it.Notes, fmt.Sprintf("%d history entries", len(es)))
		}
		if newest.Cwd == "" || !filepath.IsAbs(newest.Cwd) {
			it.Action = ActSkip
			it.Notes = append(it.Notes, "history has no absolute host path")
			items = append(items, it)
			continue
		}
		b, notes := newBox(ctx, o, newest.Cwd, args)
		it.Notes = append(it.Notes, notes...)
		b.ImportedFrom = &box.ImportedFrom{Source: Source, OldID: newest.ID, Session: sid, File: tr.path}
		b.SessionID = sid
		first, last := transcriptTimes(tr)
		created, active := oldest.time, newest.time
		if created.IsZero() {
			created = first
		}
		if active.IsZero() || last.After(active) {
			active = last
		}
		if created.IsZero() {
			created = active
		}
		b.CreatedAt, b.LastActiveAt = created, active
		fillFromTranscript(&it, o, tr)
		b.Title = it.Title
		finish(&it, b, tr, byFolder)
		items = append(items, it)
	}

	// Transcripts without a history entry.
	folders := make([]string, 0, len(byFolder))
	for f := range byFolder {
		folders = append(folders, f)
	}
	sort.Strings(folders)
	usedMaps := map[string]bool{}
	for _, f := range folders {
		var orphans []transcript
		for _, t := range byFolder[f] {
			if !used[t.session] {
				orphans = append(orphans, t)
			}
		}
		if len(orphans) == 0 {
			continue
		}
		name, isWork := strings.CutPrefix(f, workPrefix)
		if !isWork {
			items = append(items, Item{Action: ActSkip, Subject: f,
				Notes: []string{fmt.Sprintf("%d host Claude session(s), not claude-box sessions", len(orphans))}})
			continue
		}
		for _, t := range orphans {
			it := Item{Session: t.session, Folder: name, Subject: f}
			host, ok := o.Maps[name]
			if !ok {
				it.Action = ActRefuse
				it.Notes = append(it.Notes, fmt.Sprintf("no history entry; map the folder with --map %s=HOSTPATH", name))
				items = append(items, it)
				continue
			}
			usedMaps[name] = true
			it.Action, it.Host = ActImport, host
			if existing[t.session] {
				it.Action = ActExists
				it.Notes = append(it.Notes, "already imported")
				items = append(items, it)
				continue
			}
			it.Notes = append(it.Notes, "from --map "+name)
			b, notes := newBox(ctx, o, host, parsed{})
			it.Notes = append(it.Notes, notes...)
			b.ImportedFrom = &box.ImportedFrom{Source: Source, Session: t.session, File: t.path}
			b.SessionID = t.session
			first, last := transcriptTimes(t)
			if first.IsZero() {
				first = t.mtime
			}
			if last.IsZero() {
				last = t.mtime
			}
			b.CreatedAt, b.LastActiveAt = first, last
			fillFromTranscript(&it, o, t)
			b.Title = it.Title
			finish(&it, b, t, byFolder)
			items = append(items, it)
		}
	}
	var unused []string
	for n := range o.Maps {
		if !usedMaps[n] {
			unused = append(unused, n)
		}
	}
	sort.Strings(unused)
	for _, n := range unused {
		items = append(items, Item{Action: ActSkip, Subject: "--map " + n,
			Notes: []string{"matches no transcript without a history entry"}})
	}
	return items, nil
}

func finish(it *Item, b box.Box, t transcript, byFolder map[string][]transcript) {
	it.box = b
	it.src = t.path
	if m := filepath.Join(filepath.Dir(t.path), "memory"); isDir(m) {
		it.memory = m
	}
	if s := strings.TrimSuffix(t.path, ".jsonl"); isDir(s) {
		it.sidecar = s
	}
}

func fillFromTranscript(it *Item, o Options, t transcript) {
	title, err := o.Adapter.Title(harness.Session{ID: t.session, Files: []string{t.path}})
	if err != nil {
		it.Notes = append(it.Notes, "title unreadable: "+err.Error())
	}
	it.Title = title
}

// scanProjects lists the transcripts under the projects folder, by folder
// and by session ID. A session in several folders resolves to the newest file.
func scanProjects(dir string) (map[string][]transcript, map[string]transcript, error) {
	byFolder := map[string][]transcript{}
	bySession := map[string]transcript{}
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, err
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		files, _ := filepath.Glob(filepath.Join(dir, e.Name(), "*.jsonl"))
		for _, p := range files {
			t := transcript{session: strings.TrimSuffix(filepath.Base(p), ".jsonl"), folder: e.Name(), path: p}
			if info, err := os.Stat(p); err == nil {
				t.mtime = info.ModTime()
			}
			byFolder[e.Name()] = append(byFolder[e.Name()], t)
			if old, ok := bySession[t.session]; !ok || t.mtime.After(old.mtime) {
				bySession[t.session] = t
			}
		}
	}
	return byFolder, bySession, nil
}

type parsed struct {
	mounts  []string
	profile string
}

// flagsWithValue are claude-box flags that take a value.
var flagsWithValue = map[string]bool{"-m": true, "-p": true, "-n": true, "--name": true, "--label": true}

// parseArgs reads the claude-box flags before "--". It returns the mounts
// and profile and a note for each flag ai-box doesn't have.
func parseArgs(args []string) (parsed, []string) {
	var p parsed
	var notes []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		name, val, hasVal := strings.Cut(a, "=")
		if !strings.HasPrefix(a, "-") {
			notes = append(notes, fmt.Sprintf("ignored argument %q", a))
			continue
		}
		if flagsWithValue[name] && !hasVal && i+1 < len(args) {
			i++
			val = args[i]
		}
		switch name {
		case "-m", "--mount":
			p.mounts = append(p.mounts, val)
		case "-p", "--profile":
			p.profile = val
		default:
			notes = append(notes, "dropped "+name)
		}
	}
	return p, notes
}

func newBox(ctx context.Context, o Options, host string, p parsed) (box.Box, []string) {
	var notes []string
	b := box.Box{Harness: claude.Name, Profile: p.profile}
	if b.Profile == "" {
		b.Profile = config.DefaultProfileName
	}
	host = filepath.Clean(host)
	taken := map[string]bool{}
	b.Primary = box.Mount{Host: host, Box: mount.BoxPath(host, taken), Mode: box.ModeRW}
	taken[b.Primary.Box] = true
	if !isDir(host) {
		notes = append(notes, "host folder is gone; resume will ask for a replacement")
	}
	for _, arg := range p.mounts {
		h, mode, err := mount.ParseSpec(arg, host)
		if err != nil {
			notes = append(notes, fmt.Sprintf("dropped -m %s: %v", arg, err))
			continue
		}
		bp := mount.BoxPath(h, taken)
		taken[bp] = true
		b.Mounts = append(b.Mounts, box.Mount{Host: h, Box: bp, Mode: mode})
	}
	r := repo.Detect(ctx, o.Git, host)
	b.Repo = &r
	return b, notes
}

// apply creates the box and copies the session files into its state.
func apply(o Options, it *Item) (err error) {
	created, err := o.Store.Create(it.box)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			o.Store.Delete(created.ID)
		}
	}()
	state := o.Store.StateDir(created.ID)
	if err := o.Adapter.InitState(state, created, o.Host); err != nil {
		return err
	}
	dest := filepath.Join(state, ".claude", "projects", claude.EncodePath(created.Primary.Box))
	if err := os.MkdirAll(dest, 0o755); err != nil {
		return err
	}
	if err := copyFile(it.src, filepath.Join(dest, filepath.Base(it.src))); err != nil {
		return err
	}
	if it.sidecar != "" {
		if err := copyTree(it.sidecar, filepath.Join(dest, filepath.Base(it.sidecar))); err != nil {
			return err
		}
	}
	if it.memory != "" {
		if err := copyTree(it.memory, filepath.Join(dest, "memory")); err != nil {
			return err
		}
	}
	s, ok, err := o.Adapter.Session(state)
	if err != nil {
		return err
	}
	if !ok || s.ID != created.SessionID {
		return fmt.Errorf("the imported transcript isn't found as the box's session")
	}
	prep, err := o.Adapter.PrepareForNewAccount(s, harness.PrepareOptions{
		StateDir: state, OriginalsDir: originalsDir(o.Store, created.ID)})
	if err != nil {
		return fmt.Errorf("rewriting the session for a new account: %w", err)
	}
	if err := markRewritten(o, created.ID); err != nil {
		return err
	}
	if prep.Removed > 0 {
		it.Notes = append(it.Notes, fmt.Sprintf("rewrote %d file(s), removed %d block(s), dropped %d record(s)", prep.Files, prep.Removed, prep.Dropped))
	}
	it.BoxID = created.ID
	return nil
}

func originalsDir(st *box.Store, id string) string {
	return filepath.Join(st.Dir(id), "imported", "original")
}

func markRewritten(o Options, id string) error {
	_, err := o.Store.Update(id, func(b *box.Box) {
		if b.ImportedFrom != nil {
			b.ImportedFrom.Rewrite = &box.Rewrite{Rules: o.Adapter.NewAccountRules(), At: time.Now().UTC()}
		}
	})
	return err
}

// Actions of a rewrite item.
const (
	RwRewrite = "rewrite"
	RwCurrent = "current"
	RwRunning = "running"
	RwFailed  = "failed"
)

// RewriteItem is one line of RewriteExisting's result.
type RewriteItem struct {
	BoxID    string
	Title    string
	Action   string
	Note     string
	Prepared harness.Prepared
}

// RewriteExisting applies the adapter's new-account rewrite to the imported
// boxes that don't have the current rule version. It skips running boxes.
// With DryRun it writes nothing.
func RewriteExisting(o Options) ([]RewriteItem, error) {
	boxes, err := o.Store.List()
	if err != nil {
		return nil, err
	}
	var items []RewriteItem
	for _, b := range boxes {
		if b.ImportedFrom == nil || b.ImportedFrom.Source != Source || b.Harness != o.Adapter.Name() {
			continue
		}
		it := RewriteItem{BoxID: b.ID, Title: b.Title}
		switch {
		case b.ImportedFrom.Rewrite != nil && b.ImportedFrom.Rewrite.Rules >= o.Adapter.NewAccountRules():
			it.Action = RwCurrent
		case o.Store.IsRunning(b.ID):
			it.Action, it.Note = RwRunning, "box is running; stop it first"
		default:
			it.Action, it.Note, it.Prepared = rewriteBox(o, b)
		}
		items = append(items, it)
	}
	return items, nil
}

func rewriteBox(o Options, b *box.Box) (action, note string, prep harness.Prepared) {
	lock, err := o.Store.Lock(b.ID)
	if err != nil {
		return RwRunning, "box is running; stop it first", prep
	}
	defer lock.Release()
	state := o.Store.StateDir(b.ID)
	s, ok, err := o.Adapter.Session(state)
	if err != nil {
		return RwFailed, err.Error(), prep
	}
	if !ok {
		return RwFailed, "no session found", prep
	}
	prep, err = o.Adapter.PrepareForNewAccount(s, harness.PrepareOptions{
		StateDir: state, OriginalsDir: originalsDir(o.Store, b.ID), DryRun: o.DryRun})
	if err != nil {
		return RwFailed, err.Error(), prep
	}
	if !o.DryRun {
		if err := markRewritten(o, b.ID); err != nil {
			return RwFailed, err.Error(), prep
		}
	}
	return RwRewrite, "", prep
}

// PrintRewrite writes a table with one row per box and a summary.
func PrintRewrite(w io.Writer, items []RewriteItem, dryRun bool) {
	n := map[string]int{}
	var sum harness.Prepared
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintf(tw, "STATUS\tBOX\t%5s\t%7s\t%7s\t%7s\tTITLE / NOTE\n", "FILES", "KEPT", "REMOVED", "DROPPED")
	for _, it := range items {
		act := strings.ToUpper(it.Action)
		if dryRun && it.Action == RwRewrite {
			act = "WOULD REWRITE"
		}
		n[it.Action]++
		id := it.BoxID
		if len(id) > 8 {
			id = id[:8]
		}
		p := it.Prepared
		sum.Files += p.Files
		sum.Kept += p.Kept
		sum.Removed += p.Removed
		sum.Dropped += p.Dropped
		cells := fmt.Sprintf("%5s\t%7s\t%7s\t%7s", "-", "-", "-", "-")
		if it.Action == RwRewrite {
			cells = fmt.Sprintf("%5d\t%7d\t%7d\t%7d", p.Files, p.Kept, p.Removed, p.Dropped)
		}
		text := fmt.Sprintf("%q", box.DisplayTitle(it.Title))
		if it.Note != "" {
			text += "  " + it.Note
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", act, id, cells, text)
	}
	fmt.Fprintf(tw, "TOTAL\t\t%5d\t%7d\t%7d\t%7d\t\n", sum.Files, sum.Kept, sum.Removed, sum.Dropped)
	tw.Flush()
	verb := "rewritten"
	if dryRun {
		verb = "would rewrite"
	}
	fmt.Fprintf(w, "\nSummary: %d %s, %d already current, %d running (skipped), %d failed\n",
		n[RwRewrite], verb, n[RwCurrent], n[RwRunning], n[RwFailed])
	if dryRun {
		fmt.Fprintln(w, "Dry run: nothing was written.")
	}
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	return os.Chtimes(dst, info.ModTime(), info.ModTime())
}

// copyTree copies regular files and folders; other entries are skipped.
func copyTree(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		target := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(target, 0o755)
		case d.Type().IsRegular():
			return copyFile(p, target)
		}
		return nil
	})
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// transcriptTimes returns the first and last record timestamps.
func transcriptTimes(t transcript) (first, last time.Time) {
	f, err := os.Open(t.path)
	if err != nil {
		return
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 1<<20)
	for {
		line, err := r.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"timestamp"`)) {
			var rec struct {
				Timestamp time.Time `json:"timestamp"`
			}
			if json.Unmarshal(line, &rec) == nil && !rec.Timestamp.IsZero() {
				if first.IsZero() {
					first = rec.Timestamp
				}
				last = rec.Timestamp
			}
		}
		if err != nil {
			return
		}
	}
}

// Print writes the plan, one line per item, and a summary.
func Print(w io.Writer, res Result, dryRun bool) {
	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	for _, it := range ordered(res.Items) {
		act := strings.ToUpper(it.Action)
		if dryRun && it.Action == ActImport {
			act = "WOULD IMPORT"
		}
		sess := it.Session
		if len(sess) > 8 {
			sess = sess[:8]
		}
		what := it.Host
		if what == "" {
			what = it.Subject
		}
		title := box.DisplayTitle(it.Title)
		if title != "" {
			title = `"` + title + `"`
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", act, sess, what, title, strings.Join(it.Notes, "; "))
	}
	tw.Flush()
	verb := "imported"
	if dryRun {
		verb = "would import"
	}
	fmt.Fprintf(w, "\nSummary: %d %s, %d already imported, %d refused (no history entry, no --map), %d skipped",
		res.Count(ActImport), verb, res.Count(ActExists), res.Count(ActRefuse), res.Count(ActSkip))
	if n := res.Count(ActFailed); n > 0 {
		fmt.Fprintf(w, ", %d failed", n)
	}
	fmt.Fprintln(w)
	if dryRun {
		fmt.Fprintln(w, "Dry run: nothing was written.")
	}
}

// ordered sorts items by host path. Items without a host path follow, except
// refused transcripts, which go right after the last item whose host folder
// has the same name, so they appear next to the folder they likely belong to.
func ordered(items []Item) []Item {
	var hosted, refused, rest []Item
	for _, it := range items {
		switch {
		case it.Host != "":
			hosted = append(hosted, it)
		case it.Action == ActRefuse:
			refused = append(refused, it)
		default:
			rest = append(rest, it)
		}
	}
	sort.SliceStable(hosted, func(i, j int) bool { return hosted[i].Host < hosted[j].Host })
	after := map[int][]Item{} // index in hosted -> refused items following it
	var unmatched []Item
	for _, r := range refused {
		at := -1
		for i, h := range hosted {
			if filepath.Base(h.Host) == r.Folder {
				at = i
			}
		}
		if at < 0 {
			unmatched = append(unmatched, r)
			continue
		}
		after[at] = append(after[at], r)
	}
	out := make([]Item, 0, len(items))
	for i, h := range hosted {
		out = append(out, h)
		out = append(out, after[i]...)
	}
	out = append(out, unmatched...)
	return append(out, rest...)
}
