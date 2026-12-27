package paths

import "testing"

func TestDefaults(t *testing.T) {
	p := Resolve("/home/u", func(string) string { return "" })
	want := Paths{
		Data:   "/home/u/.local/share/ai-box",
		Config: "/home/u/.config/ai-box",
		Cache:  "/home/u/.cache/ai-box",
	}
	if p != want {
		t.Fatalf("got %+v, want %+v", p, want)
	}
}

func TestOverrides(t *testing.T) {
	env := map[string]string{EnvData: "/d", EnvConfig: "/c", EnvCache: "/k"}
	p := Resolve("/home/u", func(k string) string { return env[k] })
	if p.Data != "/d" || p.Config != "/c" || p.Cache != "/k" {
		t.Fatalf("overrides not honoured: %+v", p)
	}
	if got := p.BoxDir("x"); got != "/d/boxes/x" {
		t.Fatalf("BoxDir = %q", got)
	}
	if got := p.RunDir("x"); got != "/k/run/x" {
		t.Fatalf("RunDir = %q", got)
	}
}

func TestOverrideEachIndependently(t *testing.T) {
	p := Resolve("/h", func(k string) string {
		if k == EnvConfig {
			return "/only-config"
		}
		return ""
	})
	if p.Data != "/h/.local/share/ai-box" || p.Config != "/only-config" {
		t.Fatalf("%+v", p)
	}
}
