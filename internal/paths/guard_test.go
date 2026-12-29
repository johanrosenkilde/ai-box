package paths

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestFromEnvRefusesFoldersOutsideTheTempFolder(t *testing.T) {
	root := t.TempDir()
	set := func(home, data, config, cache string) {
		t.Setenv("HOME", home)
		t.Setenv(EnvData, data)
		t.Setenv(EnvConfig, config)
		t.Setenv(EnvCache, cache)
	}
	tmp := func(name string) string { return filepath.Join(root, name) }

	set(tmp("home"), tmp("d"), tmp("c"), tmp("k"))
	if _, err := FromEnv(); err != nil {
		t.Fatalf("folders in the temp folder: %v", err)
	}
	// A default under a home folder in the temp folder is fine.
	set(tmp("home"), "", "", "")
	if _, err := FromEnv(); err != nil {
		t.Fatalf("defaults under a temp home: %v", err)
	}
	for name, env := range map[string][4]string{
		"data":     {tmp("home"), "/var/lib/ai-box", tmp("c"), tmp("k")},
		"config":   {tmp("home"), tmp("d"), "/etc/ai-box", tmp("k")},
		"cache":    {tmp("home"), tmp("d"), tmp("c"), "/var/cache/ai-box"},
		"defaults": {"/home/someone", "", "", ""},
	} {
		set(env[0], env[1], env[2], env[3])
		if _, err := FromEnv(); err == nil || !strings.Contains(err.Error(), "test guard") {
			t.Errorf("%s: error = %v, want a refusal", name, err)
		}
	}
}
