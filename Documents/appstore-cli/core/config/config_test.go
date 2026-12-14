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

func TestResolveFirebasePrecedence(t *testing.T) {
	app := App{FirebaseProjectID: "reg-project-1", GA4PropertyID: "111111"}
	prof := &Profile{FirebaseProject: "prof-project-1", GA4Property: "222222"}
	t.Setenv("FIREBASE_PROJECT_ID", "")
	if g := ResolveFirebase("my-app", app, nil); g.Project != "reg-project-1" || g.ProjectSource != "registry" || g.Property != "111111" || g.PropertySource != "registry" {
		t.Fatalf("registry: %+v", g)
	}
	if g := ResolveFirebase("my-app", app, prof); g.ProjectSource != "profile" || g.Property != "222222" {
		t.Fatalf("profile: %+v", g)
	}
	t.Setenv("APPCTL_FIREBASE_PROJECT_MY_APP", "env-project-1")
	t.Setenv("APPCTL_GA4_PROPERTY_MY_APP", "333333")
	if g := ResolveFirebase("my-app", app, prof); g.Project != "env-project-1" || g.ProjectSource != "env" || g.Property != "333333" {
		t.Fatalf("env: %+v", g)
	}
	t.Setenv("FIREBASE_PROJECT_ID", "global-project")
	if g := ResolveFirebase("other", App{}, nil); g.Project != "global-project" || g.ProjectSource != "env-global" || g.Property != "" {
		t.Fatalf("global: %+v", g)
	}
	if !ValidFirebaseProject("iss-spotter-f1cb2") || ValidFirebaseProject("AIzaSyD-not-a-project") || !ValidGA4Property("123456789") || ValidGA4Property("abc") {
		t.Fatal("id validators")
	}
}
