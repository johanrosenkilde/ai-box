package image

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/johanrosenkilde/ai-box/assets"
	"github.com/johanrosenkilde/ai-box/internal/config"
	"github.com/johanrosenkilde/ai-box/internal/docker"
	"github.com/johanrosenkilde/ai-box/internal/harness/claude"
	"github.com/johanrosenkilde/ai-box/internal/paths"
)

func newBuilder(t *testing.T) (*Builder, *docker.Fake) {
	t.Helper()
	root := t.TempDir()
	fake := &docker.Fake{}
	return &Builder{Runner: fake, Paths: paths.Paths{Data: filepath.Join(root, "data"), Config: filepath.Join(root, "config"), Cache: filepath.Join(root, "cache")}}, fake
}

func request(t *testing.T) Request {
	t.Helper()
	cfg, err := config.Parse(nil, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prof, err := cfg.Resolve("default")
	if err != nil {
		t.Fatal(err)
	}
	return Request{Adapter: &claude.Adapter{}, Profile: prof, Version: "1.2.3"}
}

func TestNoBuildWhenTagsExist(t *testing.T) {
	b, fake := newBuilder(t)
	req := request(t)
	first, err := b.Ensure(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(first.Built) != 2 {
		t.Fatalf("built %v, want base and harness", first.Built)
	}
	n := len(fake.CallsTo("Build"))
	second, err := b.Ensure(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.CallsTo("Build")) != n || len(second.Built) != 0 || second.Tag != first.Tag {
		t.Fatalf("second ensure built %v", second.Built)
	}
	if !strings.HasPrefix(first.Tag, "ai-box-claude:1.2.3-") {
		t.Fatalf("tag = %s", first.Tag)
	}
}

func TestChangedBaseDockerfileGivesNewTags(t *testing.T) {
	b, _ := newBuilder(t)
	req := request(t)
	df := filepath.Join(t.TempDir(), "base.Dockerfile")
	os.WriteFile(df, []byte("FROM alpine\n"), 0o644)
	req.BaseDockerfile = df
	one, err := b.Ensure(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(df, []byte("FROM alpine:3.20\n"), 0o644)
	two, err := b.Ensure(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if one.Tag == two.Tag || len(two.Built) != 2 {
		t.Fatalf("tags %s %s, built %v", one.Tag, two.Tag, two.Built)
	}
	embedded, _ := newBuilder(t)
	req.BaseDockerfile = ""
	three, _ := embedded.Ensure(context.Background(), req)
	if three.Tag == one.Tag {
		t.Fatal("custom base gave the same tag as the embedded base")
	}
}

func TestBaseDockerfileIsUsedWithItsFolderAsContext(t *testing.T) {
	b, fake := newBuilder(t)
	req := request(t)
	dir := t.TempDir()
	df := filepath.Join(dir, "base.Dockerfile")
	os.WriteFile(df, []byte("FROM alpine\n"), 0o644)
	req.BaseDockerfile = df
	if _, err := b.Ensure(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	first := fake.CallsTo("Build")[0]
	if first.Args[1] != dir || first.Args[2] != df {
		t.Fatalf("build call = %v", first)
	}
}

func profileRequest(t *testing.T, dir string) Request {
	t.Helper()
	df := filepath.Join(dir, "Dockerfile.p")
	os.WriteFile(df, []byte("ARG BASE_IMAGE\nFROM ${BASE_IMAGE}\n"), 0o644)
	cfg, err := config.Parse([]byte("[profiles.p]\nharness = \"claude\"\ncustom_dockerfile = \""+df+"\"\n"), dir)
	if err != nil {
		t.Fatal(err)
	}
	prof, err := cfg.Resolve("p")
	if err != nil {
		t.Fatal(err)
	}
	return Request{Adapter: &claude.Adapter{}, Profile: prof, Version: "1.2.3"}
}

func TestProfileHashChangesWithContextFiles(t *testing.T) {
	b, _ := newBuilder(t)
	dir := t.TempDir()
	req := profileRequest(t, dir)
	one, err := b.Ensure(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(one.Tag, "ai-box-profile-p:") {
		t.Fatalf("tag = %s", one.Tag)
	}
	os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("x"), 0o644)
	two, err := b.Ensure(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if one.Tag == two.Tag {
		t.Fatal("tag did not change when a context file was added")
	}
	os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("longer"), 0o644)
	three, _ := b.Ensure(context.Background(), req)
	if two.Tag == three.Tag {
		t.Fatal("tag did not change when a context file changed size")
	}
}

func TestPruneKeepsTwoPreviousTags(t *testing.T) {
	b, fake := newBuilder(t)
	req := request(t)
	var harnessTags []string
	for _, v := range []string{"1", "2", "3", "4"} {
		req.Version = v
		res, err := b.Ensure(context.Background(), req)
		if err != nil {
			t.Fatal(err)
		}
		harnessTags = append(harnessTags, res.Tag)
	}
	if fake.Images[harnessTags[0]] {
		t.Errorf("oldest tag %s should be removed", harnessTags[0])
	}
	for _, tag := range harnessTags[1:] {
		if !fake.Images[tag] {
			t.Errorf("tag %s should be kept", tag)
		}
	}
	st, _ := LoadState(b.Paths.ImagesFile())
	if len(st.Tags["ai-box-claude"]) != 3 {
		t.Errorf("recorded tags = %v", st.Tags["ai-box-claude"])
	}
}

func TestVersionComesFromRecordThenRegistry(t *testing.T) {
	b, _ := newBuilder(t)
	st := &State{Harnesses: map[string]HarnessRecord{"claude": {Version: "9.9.9"}}, Tags: map[string][]string{}}
	if err := st.Save(b.Paths.ImagesFile()); err != nil {
		t.Fatal(err)
	}
	req := request(t)
	req.Version = ""
	res, err := b.Ensure(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(res.Tag, "ai-box-claude:9.9.9-") {
		t.Fatalf("tag = %s", res.Tag)
	}
}

var forbidden = regexp.MustCompile(`\b(apt|apt-get|apk|useradd|adduser)\b`)

func TestHarnessLayerFollowsTheBaseImageContract(t *testing.T) {
	for _, name := range []string{"docker/claude.Dockerfile", "docker/entrypoint.sh", "docker/ai-box-status"} {
		data, err := assets.FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		if m := forbidden.Find(data); m != nil {
			t.Errorf("%s mentions %q", name, m)
		}
	}
}
