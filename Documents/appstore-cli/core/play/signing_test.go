package play

import (
	"archive/zip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dallaslabs/appctl/core/testfixture"
)

func TestReadBundleSigners(t *testing.T) {
	c := testfixture.NewCert("Upload Key", time.Now().Add(24*time.Hour))
	der, want := testfixture.PKCS7(c), c.SHA1
	path := filepath.Join(t.TempDir(), "x.aab")
	f, _ := os.Create(path)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("META-INF/UPLOAD.RSA")
	w.Write(der)
	w2, _ := zw.Create("base/manifest/AndroidManifest.xml")
	w2.Write([]byte("x"))
	zw.Close()
	f.Close()
	got, err := ReadBundleSigners(path)
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %v", got, err)
	}
	if got[0].SHA1 != want || got[0].Subject != "CN=Upload Key" || got[0].Expired || got[0].File != "UPLOAD.RSA" {
		t.Fatalf("%+v want %s", got[0], want)
	}
	// unsigned bundle: no signers, no error
	path2 := filepath.Join(t.TempDir(), "y.aab")
	f2, _ := os.Create(path2)
	zw2 := zip.NewWriter(f2)
	zw2.Create("base/x")
	zw2.Close()
	f2.Close()
	if s, err := ReadBundleSigners(path2); err != nil || len(s) != 0 {
		t.Fatalf("%v %v", s, err)
	}
	if _, err := ReadBundleSigners(filepath.Join(t.TempDir(), "missing.aab")); err == nil {
		t.Fatal("expected error")
	}
}

func TestNormalizeFingerprint(t *testing.T) {
	if got := NormalizeFingerprint("4be1 70-93"); got != "4B:E1:70:93" {
		t.Fatal(got)
	}
	if NormalizeFingerprint("zz") != "" || NormalizeFingerprint("abc") != "" {
		t.Fatal("invalid input must normalise to empty")
	}
}
