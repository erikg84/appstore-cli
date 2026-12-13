package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadProfileSeedAndOverride(t *testing.T) {
	dir := t.TempDir()
	p, ok := LoadProfile(dir, "weekend-playbook")
	if !ok || p.Source != "seed" || p.Android == nil || p.Android.Keystore.ExpectedSHA1 == "" {
		t.Fatalf("seed: %v %+v", ok, p.Source)
	}
	if _, ok := LoadProfile(dir, "no-such-app"); ok {
		t.Fatal("unknown app must have no profile")
	}
	p.Android.Module = "changed"
	path, err := SaveProfile(dir, p)
	if err != nil {
		t.Fatal(err)
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("profile mode %v", st.Mode())
	}
	if filepath.Dir(path) != ProfilesDir(dir) {
		t.Fatalf("path %s", path)
	}
	got, ok := LoadProfile(dir, "weekend-playbook")
	if !ok || got.Source != "file" || got.Android.Module != "changed" {
		t.Fatalf("override: %+v", got.Source)
	}
	// seeds are not mutated by editing a loaded copy
	again, _ := LoadProfile(t.TempDir(), "weekend-playbook")
	if again.Android.Module == "changed" {
		t.Fatal("seed mutated")
	}
	if len(SeedAliases()) < 2 {
		t.Fatal("seeds missing")
	}
}

func TestRepoPathPerHost(t *testing.T) {
	t.Setenv("APPCTL_HOST", "hosta")
	p := Profile{Repos: map[string]string{"hosta": "/a", "*": "/any"}}
	if p.RepoPath() != "/a" {
		t.Fatalf("%s", p.RepoPath())
	}
	t.Setenv("APPCTL_HOST", "other")
	if p.RepoPath() != "/any" {
		t.Fatalf("%s", p.RepoPath())
	}
}
