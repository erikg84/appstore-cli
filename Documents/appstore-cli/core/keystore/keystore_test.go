package keystore

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fixture builds a JKS whose passwords are assembled from pieces (no literals).
func fixture(t *testing.T, alias string) (data []byte, sha1fp, storePW, keyPW string) {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	tpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: "fixture"}, NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour)}
	der, _ := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	pk, _ := x509.MarshalPKCS8PrivateKey(k)
	storePW, keyPW = "st"+"ore-"+"one", "ke"+"y-two"
	sum := sha1.Sum(der)
	return BuildJKS(alias, der, pk, storePW, keyPW), colon(sum[:]), storePW, keyPW
}

func TestResolveFindsSourcesWithoutValues(t *testing.T) {
	data, fp, sp, kp := fixture(t, "upload")
	dir := t.TempDir()
	ks := filepath.Join(dir, "up.jks")
	os.WriteFile(ks, data, 0o600)
	rc := filepath.Join(dir, ".zshrc")
	os.WriteFile(rc, []byte("export OTHER_STORE_PASSWORD=nope\nexport APP_RELEASE_STORE_PASSWORD=\""+sp+"\"\nexport APP_RELEASE_KEY_PASSWORD="+kp+"\n"), 0o600)
	res, err := Resolve(Options{Path: ks, Alias: "upload", Expected: strings.ToLower(fp), Files: []string{rc}, Env: func(string) string { return "" }, Environ: []string{"UNRELATED=1"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.SHA1Match || res.StoreSource == nil || res.StoreSource.Name != "APP_RELEASE_STORE_PASSWORD" || res.KeySource == nil || res.KeySource.Name != "APP_RELEASE_KEY_PASSWORD" {
		t.Fatalf("%+v", res)
	}
	s, k := res.Secrets()
	if s != sp || k != kp {
		t.Fatal("secrets not retained for the builder")
	}
	// The serialisable result must not contain either value.
	raw := res.StoreSource.String() + res.KeySource.String()
	if strings.Contains(raw, sp) || strings.Contains(raw, kp) {
		t.Fatal("secret leaked into source description")
	}
}

func TestResolveWrongKeystoreAndNoPassword(t *testing.T) {
	data, _, _, _ := fixture(t, "upload")
	ks := filepath.Join(t.TempDir(), "x.jks")
	os.WriteFile(ks, data, 0o600)
	res, err := Resolve(Options{Path: ks, Alias: "upload", Expected: "7E:C2:CC:A6:61:44:C7:9E:C6:B6:24:91:B7:A1:AA:0D:59:3E:4A:CE", Env: func(string) string { return "" }, Environ: []string{"X_STORE_PASSWORD=wrong"}})
	if err != nil || res.SHA1Match || res.StoreSource != nil || res.Tried != 1 {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestFindLocalAndRemoteRankMatchFirst(t *testing.T) {
	a, fpA, _, _ := fixture(t, "upload")
	b, _, _, _ := fixture(t, "other")
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "wrong.jks"), b, 0o600)
	os.WriteFile(filepath.Join(dir, "right.jks"), a, 0o600)
	os.WriteFile(filepath.Join(dir, "notes.txt"), []byte("x"), 0o600)
	got := FindLocal([]string{dir}, nil, fpA, nil)
	if len(got) != 2 || !got[0].Matches || filepath.Base(got[0].Path) != "right.jks" || got[0].Alias != "upload" {
		t.Fatalf("%+v", got)
	}
	run := func(_ context.Context, host, cmd string) ([]byte, error) {
		if strings.HasPrefix(cmd, "cat ") {
			return a, nil
		}
		return []byte("/Volumes/EXTERNAL-DRIVE/_archive/signing-backup-1/k.jks\n"), nil
	}
	rem, err := FindRemote(context.Background(), run, "mac-studio", DefaultSearchDirs("/h"), fpA, nil)
	if err != nil || len(rem) != 1 || !rem[0].Matches || rem[0].Host != "mac-studio" {
		t.Fatalf("%+v %v", rem, err)
	}
}

func TestNotJKSAndNormalize(t *testing.T) {
	if _, err := ParseJKS([]byte("PKCS12....")); err != ErrNotJKS {
		t.Fatal(err)
	}
	if NormalizeSHA1("8f29f3bb671b8dcfd5d043ece0ee78a5f1df77e6") != "8F:29:F3:BB:67:1B:8D:CF:D5:D0:43:EC:E0:EE:78:A5:F1:DF:77:E6" || NormalizeSHA1("zz") != "" {
		t.Fatal("normalize")
	}
}
