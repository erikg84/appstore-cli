package altool

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/dallaslabs/appctl/core/testfixture"
)

func TestReadIPADetail(t *testing.T) {
	cert := testfixture.NewCert("Apple Distribution: Test (TEAM123456)", time.Now().Add(100*24*time.Hour))
	dir := t.TempDir()
	good := filepath.Join(dir, "good.ipa")
	if err := testfixture.WriteIPA(good, testfixture.IPAOptions{BundleID: "com.x.app", Version: "1.2", Build: "9", ProfileName: "x AppStore", ProfileExpires: time.Now().Add(40 * 24 * time.Hour), Certs: []testfixture.Cert{cert}}); err != nil {
		t.Fatal(err)
	}
	d, err := ReadIPADetail(good, time.Now())
	if err != nil || d.Profile == nil {
		t.Fatalf("%v %+v", err, d)
	}
	p := d.Profile
	if d.BundleID != "com.x.app" || d.Build != "9" || p.Type != "app-store" || p.Expired || p.DaysLeft < 38 || p.TeamID != "TEAM123456" || p.AppID != "TEAM123456.com.x.app" ||
		len(p.Certificates) != 1 || p.Certificates[0].SHA1 != cert.SHA1 || p.Certificates[0].Subject != "Apple Distribution: Test (TEAM123456)" {
		t.Fatalf("%+v", p)
	}
	exp := filepath.Join(dir, "exp.ipa")
	testfixture.WriteIPA(exp, testfixture.IPAOptions{BundleID: "com.x.app", Version: "1", Build: "1", ProfileName: "old", ProfileType: "ad-hoc", ProfileExpires: time.Now().Add(-48 * time.Hour)})
	d, _ = ReadIPADetail(exp, time.Now())
	if d.Profile == nil || !d.Profile.Expired || d.Profile.Type != "ad-hoc" || d.Profile.DaysLeft > -1 {
		t.Fatalf("%+v", d.Profile)
	}
	none := filepath.Join(dir, "none.ipa")
	testfixture.WriteIPA(none, testfixture.IPAOptions{BundleID: "com.x.app", Version: "1", Build: "1"})
	d, err = ReadIPADetail(none, time.Now())
	if err != nil || d.Profile != nil || d.ProfileErr == "" {
		t.Fatalf("%v %+v", err, d)
	}
}
