package project

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestEditGradleVersionsRoundTrip(t *testing.T) {
	src := "defaultConfig {\n    applicationId = \"com.x.y\"\n    versionCode = 5\n    versionName = \"1.0.0\"\n}\n"
	code, name, err := ReadGradleVersions(src)
	if err != nil || code != 5 || name != "1.0.0" {
		t.Fatalf("%d %s %v", code, name, err)
	}
	out, err := EditGradleVersions(src, 6, "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if c, n, _ := ReadGradleVersions(out); c != 6 || n != "1.1.0" || !strings.Contains(out, "applicationId") {
		t.Fatalf("edit: %s", out)
	}
	if _, err := EditGradleVersions("no versions here", 1, "1"); err == nil {
		t.Fatal("unparseable source must fail loudly")
	}
	if id := GradleAppID(src); id != "com.x.y" {
		t.Fatalf("app id %q", id)
	}
}

func TestXcconfigAndPbxproj(t *testing.T) {
	xc := "MARKETING_VERSION = 1.0.0\nCURRENT_PROJECT_VERSION = 7\nPRODUCT_BUNDLE_IDENTIFIER = com.x.y\n"
	v, b, id := ReadXcconfig(xc)
	if v != "1.0.0" || b != "7" || id != "com.x.y" {
		t.Fatalf("%s %s %s", v, b, id)
	}
	out, err := EditXcconfig(xc, "1.1.0", "8")
	if err != nil || !strings.Contains(out, "MARKETING_VERSION = 1.1.0") || !strings.Contains(out, "CURRENT_PROJECT_VERSION = 8") {
		t.Fatalf("%v %s", err, out)
	}
	pb := "\t\t\t\tMARKETING_VERSION = 1.0.0;\n\t\t\t\tCURRENT_PROJECT_VERSION = 7;\n"
	if v, b := ReadPbxproj(pb); v != "1.0.0" || b != "7" {
		t.Fatalf("%s %s", v, b)
	}
	if out, ok := EditPbxproj(pb, "2.0.0", "9"); !ok || !strings.Contains(out, "2.0.0;") || !strings.Contains(out, "= 9;") {
		t.Fatalf("%v %s", ok, out)
	}
}

func TestScanFindsProjectFacts(t *testing.T) {
	dir := t.TempDir()
	_ = os.MkdirAll(filepath.Join(dir, "androidApp"), 0o755)
	_ = os.WriteFile(filepath.Join(dir, "androidApp", "build.gradle.kts"), []byte("applicationId = \"com.x.y\"\nversionCode = 3\nversionName = \"1.0\"\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(dir, "iosApp", "App.xcodeproj"), 0o755)
	p := Scan(dir)
	if p.Android == nil || p.Android.GradleFile == "" {
		t.Fatalf("scan: %+v", p.Android)
	}
	merged := Merge(p, p)
	if merged.Android == nil {
		t.Fatal("merge dropped android")
	}
	if !IsOwnerRemote("git@github.com:erikg84/Thing.git") || IsOwnerRemote("https://github.com/OpenTradeOSS/OpenTrade.git") {
		t.Fatal("owner remote detection")
	}
}
