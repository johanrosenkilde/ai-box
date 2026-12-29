// Package image builds the three image layers of a box: the base, the
// harness layer and the optional profile layer. Each image has a tag that
// contains a hash of its inputs, so an unchanged launch builds nothing.
package image

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/johanrosenkilde/ai-box/assets"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness"
	"github.com/johanrosenkilde/ai-box/internal/paths"
)

// KeepPrevious is the number of older tags kept for each repository.
const KeepPrevious = 2

// Builder makes sure the images of a launch exist.
type Builder struct {
	Runner docker.Runner
	Paths  paths.Paths
	Now    func() time.Time
	// Out receives build output and progress lines. It may be nil.
	Out io.Writer
}

// Request says which images are wanted.
type Request struct {
	Adapter harness.Adapter
	Profile *config.Resolved
	// BaseDockerfile replaces the embedded base Dockerfile when set.
	BaseDockerfile string
	// Version is the harness version. When empty, the recorded version is
	// used, and the newest version when nothing is recorded.
	Version string
}

// Result describes the images of a launch.
type Result struct {
	// Tag is the image to run.
	Tag string
	// Built lists the tags that were built, in order.
	Built []string
}

func (b *Builder) now() time.Time {
	if b.Now != nil {
		return b.Now()
	}
	return time.Now()
}

func (b *Builder) logf(format string, args ...any) {
	if b.Out != nil {
		fmt.Fprintf(b.Out, format+"\n", args...)
	}
}

// Ensure returns the tag of the image to run, building the layers whose tags
// don't exist yet.
func (b *Builder) Ensure(ctx context.Context, req Request) (Result, error) {
	st, err := LoadState(b.Paths.ImagesFile())
	if err != nil {
		return Result{}, fmt.Errorf("reading images.json: %w", err)
	}
	var res Result
	var recorded [][2]string // repository and tag of what this call built
	var firstVersion *HarnessRecord

	build := func(repo, tag string, spec docker.BuildSpec) error {
		ok, err := b.Runner.ImageExists(ctx, tag)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
		b.logf("ai-box: building image %s", tag)
		spec.Tag, spec.Out = tag, b.Out
		if err := b.Runner.Build(ctx, spec); err != nil {
			return err
		}
		res.Built = append(res.Built, tag)
		for _, old := range st.Record(repo, tag, KeepPrevious) {
			if err := b.Runner.RemoveImage(ctx, old); err != nil {
				b.logf("warn: removing old image %s: %v", old, err)
			}
		}
		recorded = append(recorded, [2]string{repo, tag})
		return nil
	}

	// Base.
	baseDF, baseCtx, baseData, err := b.baseInputs(req.BaseDockerfile)
	if err != nil {
		return Result{}, err
	}
	baseTag := "ai-box-base:" + hashOf("base", string(baseData))
	if err := build("ai-box-base", baseTag, docker.BuildSpec{ContextDir: baseCtx, Dockerfile: baseDF}); err != nil {
		return Result{}, err
	}

	// Harness.
	layer := req.Adapter.Layer()
	version := req.Version
	if version == "" {
		rec, ok := st.Harnesses[req.Adapter.Name()]
		if ok && rec.Version != "" {
			version = rec.Version
		} else {
			b.logf("ai-box: looking up the newest %s version", req.Adapter.Name())
			version, err = req.Adapter.LatestVersion(ctx)
			if err != nil {
				return Result{}, fmt.Errorf("finding the %s version: %w", req.Adapter.Name(), err)
			}
			firstVersion = &HarnessRecord{Version: version, Checked: b.now().UTC()}
		}
	}
	files, err := layerFiles(layer)
	if err != nil {
		return Result{}, err
	}
	args := map[string]string{"BASE_IMAGE": baseTag}
	for k, v := range layer.Args {
		args[k] = v
	}
	args[strings.ToUpper(req.Adapter.Name())+"_VERSION"] = version
	hctx, err := b.writeContext(req.Adapter.Name(), files)
	if err != nil {
		return Result{}, err
	}
	harnessRepo := "ai-box-" + req.Adapter.Name()
	harnessTag := harnessRepo + ":" + version + "-" + hashOf(append([]string{baseTag, version}, fileParts(files)...)...)
	if err := build(harnessRepo, harnessTag, docker.BuildSpec{
		ContextDir: hctx, Dockerfile: filepath.Join(hctx, "Dockerfile"), Args: args,
	}); err != nil {
		return Result{}, err
	}
	res.Tag = harnessTag

	// Profile.
	if req.Profile != nil && req.Profile.CustomDockerfile != "" {
		df := req.Profile.CustomDockerfile
		data, err := os.ReadFile(df)
		if err != nil {
			return Result{}, fmt.Errorf("profile %q custom_dockerfile: %w", req.Profile.Name, err)
		}
		pctx := filepath.Dir(df)
		listing, err := contextListing(pctx)
		if err != nil {
			return Result{}, err
		}
		repo := "ai-box-profile-" + repoSafe(req.Profile.Name)
		tag := repo + ":" + hashOf("profile", string(data), harnessTag, listing)
		if err := build(repo, tag, docker.BuildSpec{
			ContextDir: pctx, Dockerfile: df, Args: map[string]string{"BASE_IMAGE": harnessTag},
		}); err != nil {
			return Result{}, err
		}
		res.Tag = tag
	}

	if len(recorded) > 0 || firstVersion != nil {
		// Another process may have written images.json meanwhile, so the
		// changes of this call are applied to the current file.
		err := UpdateState(b.Paths.ImagesFile(), func(cur *State) {
			for _, r := range recorded {
				cur.Record(r[0], r[1], KeepPrevious)
			}
			if name := req.Adapter.Name(); firstVersion != nil && cur.Harnesses[name].Version == "" {
				cur.Harnesses[name] = *firstVersion
			}
		})
		if err != nil {
			return Result{}, err
		}
	}
	return res, nil
}

// baseInputs returns the Dockerfile path, the build context and the
// Dockerfile's content of the base image.
func (b *Builder) baseInputs(custom string) (dockerfile, ctxDir string, data []byte, err error) {
	if custom != "" {
		data, err = os.ReadFile(custom)
		if err != nil {
			return "", "", nil, fmt.Errorf("base_dockerfile: %w", err)
		}
		return custom, filepath.Dir(custom), data, nil
	}
	data, err = assets.FS.ReadFile("docker/base.Dockerfile")
	if err != nil {
		return "", "", nil, err
	}
	ctxDir, err = b.writeContext("base", map[string][]byte{"Dockerfile": data})
	if err != nil {
		return "", "", nil, err
	}
	return filepath.Join(ctxDir, "Dockerfile"), ctxDir, data, nil
}

// layerFiles collects the build context of a harness layer: its Dockerfile
// as "Dockerfile", the entrypoint and the status script from the embedded
// assets, and any other files of the layer's own FS.
func layerFiles(l harness.ImageLayer) (map[string][]byte, error) {
	files := map[string][]byte{}
	for _, name := range []string{"entrypoint.sh", "ai-box-status"} {
		data, err := assets.FS.ReadFile("docker/" + name)
		if err != nil {
			return nil, err
		}
		files[name] = data
	}
	var fsys fs.FS = assets.FS
	if l.FS != nil {
		fsys = l.FS
	}
	df, err := fs.ReadFile(fsys, l.Dockerfile)
	if err != nil {
		return nil, fmt.Errorf("harness Dockerfile %s: %w", l.Dockerfile, err)
	}
	files["Dockerfile"] = df
	if l.FS != nil {
		err := fs.WalkDir(l.FS, ".", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || p == l.Dockerfile {
				return err
			}
			data, err := fs.ReadFile(l.FS, p)
			if err != nil {
				return err
			}
			files[p] = data
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

// writeContext writes files to <cache>/build/<name> and returns the folder.
// Files that are no longer part of the context are removed.
func (b *Builder) writeContext(name string, files map[string][]byte) (string, error) {
	dir := filepath.Join(b.Paths.BuildDir(), name)
	if err := os.RemoveAll(dir); err != nil {
		return "", err
	}
	for rel, data := range files {
		p := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return "", err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(rel, ".sh") || rel == "ai-box-status" {
			mode = 0o755
		}
		if err := os.WriteFile(p, data, mode); err != nil {
			return "", err
		}
	}
	return dir, nil
}

func fileParts(files map[string][]byte) []string {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	sort.Strings(names)
	var parts []string
	for _, n := range names {
		parts = append(parts, n, string(files[n]))
	}
	return parts
}

// contextListing describes a build context by the names, sizes and
// modification times of its files.
func contextListing(dir string) (string, error) {
	var sb strings.Builder
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		fmt.Fprintf(&sb, "%s %d %d\n", rel, info.Size(), info.ModTime().UnixNano())
		return nil
	})
	return sb.String(), err
}

// hashOf returns a short hash of the parts.
func hashOf(parts ...string) string {
	h := sha256.New()
	for _, p := range parts {
		fmt.Fprintf(h, "%d:", len(p))
		h.Write([]byte(p))
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

var unsafeRepo = regexp.MustCompile(`[^a-z0-9._-]+`)

func repoSafe(name string) string {
	s := unsafeRepo.ReplaceAllString(strings.ToLower(name), "-")
	return strings.Trim(s, "-._")
}
