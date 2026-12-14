package cmd

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	tOwner = "S-1-5-21-1-2-3-1001"
	tOther = "S-1-5-21-1-2-3-1002"
	tUsers = "S-1-5-32-545"
)

func TestJudgeKeyACL(t *testing.T) {
	full := uint32(0x001F01FF) // FILE_ALL_ACCESS
	cases := []struct {
		name    string
		acl     keyACL
		known   bool
		private bool
		readers string
	}{
		{"owner only (blackprime shape)", keyACL{Owner: tOwner, Self: tOwner, Entries: []aclEntry{{SID: tOwner, Mask: full, Flags: 0x10}}}, true, true, ""},
		{"owner+SYSTEM+Administrators", keyACL{Owner: tOwner, Entries: []aclEntry{{SID: tOwner, Mask: full}, {SID: sidLocalSystem, Mask: full}, {SID: sidAdministrators, Mask: full}}}, true, true, ""},
		{"owner is Administrators, self is the user", keyACL{Owner: sidAdministrators, Self: tOwner, Entries: []aclEntry{{SID: tOwner, Mask: full}}}, true, true, ""},
		{"BUILTIN\\Users can read", keyACL{Owner: tOwner, Entries: []aclEntry{{SID: tOwner, Mask: full}, {SID: tUsers, Name: `BUILTIN\Users`, Mask: 0x120089}}}, true, false, `BUILTIN\Users`},
		{"unresolved other SID reported by SID", keyACL{Owner: tOwner, Entries: []aclEntry{{SID: tOther, Mask: maskGenericRead}}}, true, false, tOther},
		{"other with write-only access is fine", keyACL{Owner: tOwner, Entries: []aclEntry{{SID: tOther, Mask: 0x2}}}, true, true, ""},
		{"inherit-only ACE ignored", keyACL{Owner: tOwner, Entries: []aclEntry{{SID: tUsers, Mask: full, Flags: aceInheritOnly}}}, true, true, ""},
		{"deny ACE ignored", keyACL{Owner: tOwner, Entries: []aclEntry{{SID: tUsers, Mask: full, Type: aceDenied}}}, true, true, ""},
		{"null DACL is open", keyACL{Owner: tOwner, NullDACL: true}, true, false, "Everyone"},
		{"empty DACL is private", keyACL{Owner: tOwner}, true, true, ""},
		{"object allow ACE with read is unknown", keyACL{Owner: tOwner, Entries: []aclEntry{{Type: 5, Mask: full}}}, false, false, ""},
	}
	for _, c := range cases {
		p := judgeKeyACL(c.acl)
		if p.Known != c.known || (c.known && p.Private != c.private) || !strings.Contains(strings.Join(p.Readers, ","), c.readers) {
			t.Errorf("%s: got %+v", c.name, p)
		}
	}
}

// fakeWindowsACL takes the Windows branch with a faked ACL reader.
func fakeWindowsACL(t *testing.T, a keyACL, err error) {
	t.Helper()
	oos, ofn := keyFileOS, keyFileACLFn
	t.Cleanup(func() { keyFileOS, keyFileACLFn = oos, ofn })
	keyFileOS = "windows"
	keyFileACLFn = func(string) (keyACL, error) { return a, err }
}

func TestDiagnoseKeyFileWindowsJudgesACLNotMode(t *testing.T) {
	credEnv(t, 0o666) // what Go reports for any writable file on Windows
	ak, pk := os.Getenv("ASC_KEY_FILE"), os.Getenv("PLAY_KEY_FILE")
	d := &diagnoser{}

	fakeWindowsACL(t, keyACL{Owner: tOwner, Self: tOwner, Entries: []aclEntry{{SID: tOwner, Mask: 0x1F01FF}}}, nil)
	for _, c := range []diagnoseCheck{d.keyFile(ak, "ASC_KEY_FILE", false), d.keyFile(pk, "PLAY_KEY_FILE", true)} {
		if c.Verdict != "pass" || c.Evidence["private"] != true || c.Evidence["privacy_method"] != "windows_acl" || c.Evidence["world_readable"] != nil || strings.Contains(c.Summary, "0666") {
			t.Fatalf("owner-only ACL with mode 0666 must pass: %+v", c)
		}
	}

	fakeWindowsACL(t, keyACL{Owner: tOwner, Entries: []aclEntry{{SID: tOwner, Mask: 0x1F01FF}, {SID: tUsers, Name: `BUILTIN\Users`, Mask: 0x120089}}}, nil)
	if c := d.keyFile(ak, "ASC_KEY_FILE", false); c.Verdict != "warn" || !strings.Contains(c.Summary, `BUILTIN\Users`) || !strings.Contains(c.Fix, "icacls") || c.Evidence["private"] != false {
		t.Fatalf("an ACL readable by Users must warn: %+v", c)
	}

	fakeWindowsACL(t, keyACL{}, errors.New("access denied"))
	if c := d.keyFile(pk, "PLAY_KEY_FILE", true); c.Verdict != "pass" || c.Evidence["private"] != "unknown" || !strings.Contains(c.Summary, "privacy not verified") {
		t.Fatalf("an unreadable ACL must be reported as unknown, not as a warn: %+v", c)
	}
}

func TestDiagnoseKeyFilePOSIXUnchanged(t *testing.T) {
	credEnv(t, 0o644)
	oos := keyFileOS
	t.Cleanup(func() { keyFileOS = oos })
	keyFileOS = "linux"
	if c := (&diagnoser{}).keyFile(os.Getenv("PLAY_KEY_FILE"), "PLAY_KEY_FILE", true); c.Verdict != "warn" || !strings.Contains(c.Summary, "world-readable (mode 0644)") {
		t.Fatalf("%+v", c)
	}
}

func TestLocalCredsVarsWindowsACL(t *testing.T) {
	f := filepath.Join(t.TempDir(), "k.json")
	os.WriteFile(f, []byte("{}"), 0o666)
	items := []credItem{{Name: "PLAY_KEY_FILE", Store: "google", File: true, Local: f}}

	fakeWindowsACL(t, keyACL{Owner: tOwner, Entries: []aclEntry{{SID: tOwner, Mask: 0x1F01FF}}}, nil)
	if v := localCredsVars(items)[0]; v.Mode != "restricted" || !v.SafeMode {
		t.Fatalf("owner-only ACL: %+v", v)
	}
	fakeWindowsACL(t, keyACL{Owner: tOwner, NullDACL: true}, nil)
	if v := localCredsVars(items)[0]; v.Mode != "open" || v.SafeMode {
		t.Fatalf("null DACL: %+v", v)
	}
	fakeWindowsACL(t, keyACL{}, errors.New("nope"))
	if v := localCredsVars(items)[0]; v.Mode != "unknown" {
		t.Fatalf("unreadable ACL: %+v", v)
	}
}
