package prompt

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Import is a file that the host's instructions file pulls in with @. Host is
// where it is on the host, Box is where Claude Code looks for it in the box.
type Import struct {
	Host string
	Box  string
}

// maxImportDepth is how many levels of imports Claude Code follows.
const maxImportDepth = 5

var importRef = regexp.MustCompile("(?:^|\\s)@(\\S+)")

// BoxHome is the home folder of the container user.
const BoxHome = "/home/user"

// BoxPathOf maps a host path to the path where the same file is expected in
// the box. Files under the host's home are found under /home/user, and other
// paths stay as they are.
func BoxPathOf(host, hostHome string) string {
	if rel, err := filepath.Rel(hostHome, host); err == nil && !strings.HasPrefix(rel, "..") {
		return filepath.ToSlash(filepath.Join(BoxHome, rel))
	}
	return host
}

// ResolveImports finds the files that the instructions file at hostFile
// imports, directly and through other imported files. A missing file is
// reported in warnings and skipped, and a file that is imported again is
// followed once. Lines inside fenced code blocks are ignored.
func ResolveImports(hostFile, hostHome string) (imports []Import, warnings []string) {
	seen := map[string]bool{}
	if abs, err := filepath.EvalSymlinks(hostFile); err == nil {
		seen[abs] = true
	}
	var walk func(file string, depth int)
	walk = func(file string, depth int) {
		if depth >= maxImportDepth {
			return
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return
		}
		inFence := false
		for _, line := range strings.Split(string(data), "\n") {
			if strings.HasPrefix(strings.TrimSpace(line), "```") {
				inFence = !inFence
				continue
			}
			if inFence {
				continue
			}
			for _, m := range importRef.FindAllStringSubmatch(line, -1) {
				ref := strings.TrimRight(m[1], ".,;:)")
				target := resolveRef(ref, filepath.Dir(file), hostHome)
				real, err := filepath.EvalSymlinks(target)
				if err != nil {
					if strings.Contains(ref, "/") {
						warnings = append(warnings, "imported file "+target+" does not exist")
					}
					continue
				}
				if seen[real] {
					continue
				}
				seen[real] = true
				imports = append(imports, Import{Host: real, Box: BoxPathOf(target, hostHome)})
				walk(target, depth+1)
			}
		}
	}
	walk(hostFile, 0)
	return imports, warnings
}

func resolveRef(ref, dir, home string) string {
	switch {
	case ref == "~" || strings.HasPrefix(ref, "~/"):
		return filepath.Join(home, strings.TrimPrefix(strings.TrimPrefix(ref, "~"), "/"))
	case filepath.IsAbs(ref):
		return filepath.Clean(ref)
	}
	return filepath.Join(dir, ref)
}
