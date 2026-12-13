package play

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadBundleInfo(t *testing.T) {
	info, err := ReadBundleInfo(writeAAB(t, "org.example.app", "3.1.4", "314"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Package != "org.example.app" || info.VersionName != "3.1.4" || info.VersionCode != 314 {
		t.Fatalf("unexpected %#v", info)
	}
}

func TestReadBundleInfoRejectsNonBundles(t *testing.T) {
	notZip := filepath.Join(t.TempDir(), "x.aab")
	os.WriteFile(notZip, []byte("nope"), 0o600)
	if _, err := ReadBundleInfo(notZip); err == nil || !strings.Contains(err.Error(), "not a valid .aab") {
		t.Fatalf("expected zip error, got %v", err)
	}
}

func TestResolveUploadLocalChecks(t *testing.T) {
	aab := writeAAB(t, "org.example.app", "3.1.4", "314")
	o, info, err := ResolveUpload(UploadOptions{Package: "org.example.app", File: aab, Track: "production"})
	if err != nil {
		t.Fatal(err)
	}
	if o.Status != "draft" || o.ReleaseName != "3.1.4" || o.NotesLang != "en-US" || info.VersionCode != 314 {
		t.Fatalf("defaults wrong: %#v %#v", o, info)
	}
	if o, _, _ := ResolveUpload(UploadOptions{Package: "org.example.app", File: aab, Track: "internal"}); o.Status != "completed" {
		t.Fatalf("internal default status %q", o.Status)
	}
	cases := []struct {
		name string
		o    UploadOptions
		want string
	}{
		{"wrong package", UploadOptions{Package: "org.other", File: aab, Track: "internal"}, "does not match"},
		{"bad track", UploadOptions{Package: "org.example.app", File: aab, Track: "prod"}, "invalid track"},
		{"bad status", UploadOptions{Package: "org.example.app", File: aab, Track: "internal", Status: "inProgress"}, "invalid status"},
		{"long notes", UploadOptions{Package: "org.example.app", File: aab, Track: "internal", Notes: strings.Repeat("x", 501)}, "at most 500"},
		{"missing file", UploadOptions{Package: "org.example.app", File: "/nonexistent.aab", Track: "internal"}, "no such file"},
	}
	for _, tc := range cases {
		if _, _, err := ResolveUpload(tc.o); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: want %q, got %v", tc.name, tc.want, err)
		}
	}
}

func TestUploadBundleWithoutCommitValidatesThenDeletes(t *testing.T) {
	client, fake := newFakePlay(t)
	aab := writeAAB(t, "org.example.app", "3.1.4", "314")
	report, err := client.UploadBundle(t.Context(), UploadOptions{
		Package: "org.example.app", File: aab, Track: "internal", Notes: "Bug fixes", NotesLang: "en-US",
	})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Validated || report.Committed || report.VersionCode != 42 || report.ReleaseName != "3.1.4" {
		t.Fatalf("report %#v", report)
	}
	if fake.has("POST", ":commit") {
		t.Fatal("commit must not run without Commit")
	}
	if !fake.has("DELETE", "/edits/edit1") || !fake.has("POST", ":validate") {
		t.Fatalf("expected validate then delete: %v", fake.summary())
	}
	track := fake.bodyOf("PUT", "/tracks/internal")
	releases := track["releases"].([]any)
	rel := releases[0].(map[string]any)
	if rel["name"] != "3.1.4" || rel["status"] != "completed" {
		t.Fatalf("release %#v", rel)
	}
	if codes := rel["versionCodes"].([]any); len(codes) != 1 || codes[0] != "42" {
		t.Fatalf("versionCodes %#v", codes)
	}
	notes := rel["releaseNotes"].([]any)[0].(map[string]any)
	if notes["language"] != "en-US" || notes["text"] != "Bug fixes" {
		t.Fatalf("notes %#v", notes)
	}
}

func TestUploadBundleCommitsOnlyWithCommit(t *testing.T) {
	client, fake := newFakePlay(t)
	aab := writeAAB(t, "org.example.app", "3.1.4", "314")
	report, err := client.UploadBundle(t.Context(), UploadOptions{Package: "org.example.app", File: aab, Track: "beta", Commit: true})
	if err != nil {
		t.Fatal(err)
	}
	if !report.Committed {
		t.Fatalf("report %#v", report)
	}
	order := strings.Join(fake.summary(), "\n")
	validate, commit := strings.Index(order, ":validate"), strings.Index(order, ":commit")
	if validate < 0 || commit < validate {
		t.Fatalf("commit must follow validate:\n%s", order)
	}
	if fake.has("DELETE", "/edits/edit1") {
		t.Fatal("a committed edit must not be deleted")
	}
}

func TestUploadBundleCleansUpEditOnFailure(t *testing.T) {
	client, fake := newFakePlay(t)
	fake.FailPath = "/tracks/internal"
	aab := writeAAB(t, "org.example.app", "3.1.4", "314")
	// GET of the track fails with 400 (not a 404), so the upload aborts.
	_, err := client.UploadBundle(t.Context(), UploadOptions{Package: "org.example.app", File: aab, Track: "internal", Commit: true})
	if err == nil || !strings.Contains(err.Error(), "fake failure") {
		t.Fatalf("expected failure, got %v", err)
	}
	if fake.has("POST", ":commit") || !fake.has("DELETE", "/edits/edit1") {
		t.Fatalf("failed run must delete the edit and never commit: %v", fake.summary())
	}
}

func TestUploadBundleRefusesActiveRollout(t *testing.T) {
	client, fake := newFakePlay(t)
	fake.Tracks["production"] = `{"track":"production","releases":[{"status":"inProgress","userFraction":0.2,"versionCodes":["40"]}]}`
	aab := writeAAB(t, "org.example.app", "3.1.4", "314")
	_, err := client.UploadBundle(t.Context(), UploadOptions{Package: "org.example.app", File: aab, Track: "production", Commit: true})
	if err == nil || !strings.Contains(err.Error(), "inProgress") {
		t.Fatalf("expected rollout refusal, got %v", err)
	}
	if fake.has("POST", "/bundles") || fake.has("POST", ":commit") {
		t.Fatalf("nothing may be uploaded or committed: %v", fake.summary())
	}
}

func TestPromoteCopiesLatestRelease(t *testing.T) {
	client, fake := newFakePlay(t)
	fake.Tracks["internal"] = `{"track":"internal","releases":[
	  {"name":"old","status":"completed","versionCodes":["10"]},
	  {"name":"3.1.4","status":"completed","versionCodes":["42","43"],"releaseNotes":[{"language":"en-US","text":"notes"}]}]}`
	report, err := client.PromoteRelease(t.Context(), PromoteOptions{Package: "org.example.app", From: "internal", To: "alpha"})
	if err != nil {
		t.Fatal(err)
	}
	if report.ReleaseName != "3.1.4" || len(report.VersionCodes) != 2 || report.Committed || !report.Validated {
		t.Fatalf("report %#v", report)
	}
	rel := fake.bodyOf("PUT", "/tracks/alpha")["releases"].([]any)[0].(map[string]any)
	if rel["name"] != "3.1.4" || rel["status"] != "completed" || rel["releaseNotes"] == nil {
		t.Fatalf("release %#v", rel)
	}
	if fake.has("POST", ":commit") || !fake.has("DELETE", "/edits/edit1") {
		t.Fatalf("uncommitted promote must delete the edit: %v", fake.summary())
	}
}

func TestPromoteToProductionDefaultsToDraftAndCommits(t *testing.T) {
	client, fake := newFakePlay(t)
	fake.Tracks["beta"] = `{"track":"beta","releases":[{"name":"3.1.4","status":"completed","versionCodes":["42"]}]}`
	report, err := client.PromoteRelease(t.Context(), PromoteOptions{Package: "org.example.app", From: "beta", To: "production", Commit: true})
	if err != nil {
		t.Fatal(err)
	}
	if report.Status != "draft" || !report.Committed {
		t.Fatalf("report %#v", report)
	}
}

func TestPromoteErrors(t *testing.T) {
	client, fake := newFakePlay(t)
	if _, err := client.PromoteRelease(t.Context(), PromoteOptions{Package: "p", From: "internal", To: "internal"}); err == nil {
		t.Error("same track must be refused")
	}
	_, err := client.PromoteRelease(t.Context(), PromoteOptions{Package: "p", From: "internal", To: "alpha"})
	if err == nil || !strings.Contains(err.Error(), "no release to promote") {
		t.Errorf("empty source track: %v", err)
	}
	if !fake.has("DELETE", "/edits/edit1") {
		t.Error("failed promote must delete its edit")
	}
}

func TestChangeRolloutSetHaltComplete(t *testing.T) {
	track := `{"track":"production","releases":[
	  {"name":"3.1.4","status":"inProgress","userFraction":0.1,"versionCodes":["42"]},
	  {"name":"3.1.3","status":"completed","versionCodes":["40"]}]}`

	t.Run("set 25 percent keeps other releases", func(t *testing.T) {
		client, fake := newFakePlay(t)
		fake.Tracks["production"] = track
		report, err := client.ChangeRollout(t.Context(), RolloutOptions{Package: "p", Track: "production", Action: RolloutSet, Fraction: 0.25, Commit: true})
		if err != nil {
			t.Fatal(err)
		}
		if report.ToStatus != "inProgress" || report.UserFraction == nil || *report.UserFraction != 0.25 || !report.Committed {
			t.Fatalf("report %#v", report)
		}
		releases := fake.bodyOf("PUT", "/tracks/production")["releases"].([]any)
		if len(releases) != 2 {
			t.Fatalf("must send both releases back, got %d", len(releases))
		}
		first := releases[0].(map[string]any)
		if first["userFraction"] != 0.25 || first["status"] != "inProgress" {
			t.Fatalf("first release %#v", first)
		}
	})
	t.Run("set 100 completes", func(t *testing.T) {
		client, fake := newFakePlay(t)
		fake.Tracks["production"] = track
		report, err := client.ChangeRollout(t.Context(), RolloutOptions{Package: "p", Track: "production", Action: RolloutSet, Fraction: 1})
		if err != nil || report.ToStatus != "completed" {
			t.Fatalf("report %#v err %v", report, err)
		}
		first := fake.bodyOf("PUT", "/tracks/production")["releases"].([]any)[0].(map[string]any)
		if _, has := first["userFraction"]; has {
			t.Fatalf("completed release must not carry userFraction: %#v", first)
		}
	})
	t.Run("halt", func(t *testing.T) {
		client, fake := newFakePlay(t)
		fake.Tracks["production"] = track
		report, err := client.ChangeRollout(t.Context(), RolloutOptions{Package: "p", Track: "production", Action: RolloutHalt, Commit: true})
		if err != nil || report.ToStatus != "halted" || report.FromStatus != "inProgress" {
			t.Fatalf("report %#v err %v", report, err)
		}
		first := fake.bodyOf("PUT", "/tracks/production")["releases"].([]any)[0].(map[string]any)
		if first["status"] != "halted" || first["userFraction"] != 0.1 {
			t.Fatalf("halted release %#v", first)
		}
	})
	t.Run("complete without commit does not commit", func(t *testing.T) {
		client, fake := newFakePlay(t)
		fake.Tracks["production"] = track
		report, err := client.ChangeRollout(t.Context(), RolloutOptions{Package: "p", Track: "production", Action: RolloutComplete})
		if err != nil || report.ToStatus != "completed" || report.Committed {
			t.Fatalf("report %#v err %v", report, err)
		}
		if fake.has("POST", ":commit") || !fake.has("DELETE", "/edits/edit1") {
			t.Fatalf("calls %v", fake.summary())
		}
	})
}

func TestChangeRolloutRefusals(t *testing.T) {
	client, fake := newFakePlay(t)
	fake.Tracks["production"] = `{"track":"production","releases":[{"status":"completed","versionCodes":["40"]}]}`
	for _, action := range []string{RolloutSet, RolloutHalt, RolloutComplete} {
		_, err := client.ChangeRollout(t.Context(), RolloutOptions{Package: "p", Track: "production", Action: action, Fraction: 0.5})
		if err == nil || !strings.Contains(err.Error(), "no release in status") {
			t.Errorf("%s on a completed release: %v", action, err)
		}
	}
	for _, bad := range []float64{0, -0.1, 1.5} {
		if _, err := client.ChangeRollout(t.Context(), RolloutOptions{Package: "p", Track: "production", Action: RolloutSet, Fraction: bad}); err == nil {
			t.Errorf("fraction %v must be refused", bad)
		}
	}
	if fake.has("PUT", "/tracks/production") {
		t.Fatal("refused rollouts must not update the track")
	}
}

func TestListTracksExposesUserFraction(t *testing.T) {
	client, fake := newFakePlay(t)
	fake.TrackList = `{"tracks":[{"track":"production","releases":[{"name":"3.1.4","status":"inProgress","userFraction":0.2,"versionCodes":["42"]},{"name":"3.1.3","status":"completed","versionCodes":["40"]}]}]}`
	tracks, err := client.ListTracks("org.example.app")
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 2 || tracks[0].UserFraction == nil || *tracks[0].UserFraction != 0.2 || tracks[1].UserFraction != nil {
		t.Fatalf("tracks %#v", tracks)
	}
}
