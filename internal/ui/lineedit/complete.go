// Package lineedit reads one line from a terminal with Tab path completion.
package lineedit

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Complete completes the path in input. It returns the longer input that
// every candidate shares, and the candidate names. A folder candidate ends in
// a slash. A leading "~" is looked up in home and kept in the result.
func Complete(input, home string) (completed string, candidates []string) {
	dirPart, prefix := splitLast(input)
	lookup := dirPart
	switch {
	case lookup == "~" || strings.HasPrefix(lookup, "~/"):
		lookup = filepath.Join(home, strings.TrimPrefix(lookup, "~"))
	case lookup == "":
		lookup = "."
	}
	if input == "~" {
		return "~/", []string{"~/"}
	}
	entries, err := os.ReadDir(lookup)
	if err != nil {
		return input, nil
	}
	for _, e := range entries {
		name := e.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		if strings.HasPrefix(name, ".") && !strings.HasPrefix(prefix, ".") {
			continue
		}
		if isDir(filepath.Join(lookup, name)) {
			name += "/"
		}
		candidates = append(candidates, name)
	}
	sort.Strings(candidates)
	switch len(candidates) {
	case 0:
		return input, nil
	case 1:
		return dirPart + candidates[0], candidates
	}
	return dirPart + commonPrefix(candidates), candidates
}

func splitLast(p string) (dir, base string) {
	i := strings.LastIndex(p, "/")
	return p[:i+1], p[i+1:]
}

func isDir(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func commonPrefix(names []string) string {
	p := names[0]
	for _, n := range names[1:] {
		for !strings.HasPrefix(n, p) {
			p = p[:len(p)-1]
		}
	}
	return p
}
