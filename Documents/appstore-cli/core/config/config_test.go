package config

import "testing"

func TestUploadKeySHA1EnvOverridesRegistry(t *testing.T) {
	old := Apps["zz-app"]
	Apps["zz-app"] = App{UploadKeySHA1: "AA:BB"}
	t.Cleanup(func() {
		if old.Name == "" {
			delete(Apps, "zz-app")
		}
	})
	if got := UploadKeySHA1("zz-app"); got != "AA:BB" {
		t.Fatal(got)
	}
	t.Setenv("APPCTL_UPLOAD_KEY_SHA1_ZZ_APP", "CC:DD")
	if got := UploadKeySHA1("zz-app"); got != "CC:DD" {
		t.Fatal(got)
	}
	if UploadKeySHA1("nope") != "" {
		t.Fatal("unknown alias must be empty")
	}
}
