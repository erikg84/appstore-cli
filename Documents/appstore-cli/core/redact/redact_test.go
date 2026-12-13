package redact

import (
	"strings"
	"testing"
)

func TestTextRemovesSecrets(t *testing.T) {
	secrets := []string{
		"hunter2hunter2",
		"eyJhbGciOiJFUzI1NiIsImtpZCI6IlgifQ.eyJpc3MiOiJhYmMifQ.c2lnbmF0dXJlYnl0ZXM",
		"MIGTAgEAMBMGByqGSM49AgEGCCqGSM49AwEHBHkwdwIBAQQg1234567890abcdef",
		"AIzaSyA-1234567890abcdefghijklmnop",
	}
	in := "password=hunter2hunter2 token: " + secrets[1] + "\n-----BEGIN PRIVATE KEY-----\n" + secrets[2] + "\n-----END PRIVATE KEY-----\nkey " + secrets[3] +
		` {"private_key":"` + secrets[2] + `"} Authorization: Bearer abcdef1234567890xyz`
	out := Text(in)
	for _, s := range secrets {
		if strings.Contains(out, s) {
			t.Errorf("secret %q survived: %s", s, out)
		}
	}
	if strings.Contains(out, "abcdef1234567890xyz") {
		t.Errorf("bearer survived: %s", out)
	}
}

func TestTextKeepsUsefulContent(t *testing.T) {
	in := "Found: SHA1: 9F:2A:11:5C:7D:3E:90:B4:61:0A:CC:18:E2:47:5B:D3:8A:F0:2C:6E build 17 of org.dallaslabs.venus (409) app 6754580293"
	if Text(in) != in {
		t.Fatalf("over-redacted: %s", Text(in))
	}
}

func TestFlagRules(t *testing.T) {
	cases := []struct{ name, value, want string }{
		{"notes", "line one with password=abc", "<text 26 chars>"},
		{"file", "/Users/me/secret-dir/app.aab", "app.aab"},
		{"key-file", "/Users/me/AuthKey_ABC.p8", "AuthKey_ABC.p8"},
		{"api-token", "xyz", Mask},
		{"password", "pw", Mask},
		{"app", "venus", "venus"},
		{"track", "internal", "internal"},
		{"whats-new", "x", "<text 1 chars>"},
	}
	for _, c := range cases {
		if got := Flag(c.name, c.value); got != c.want {
			t.Errorf("Flag(%s) = %q, want %q", c.name, got, c.want)
		}
	}
	if Arg("/a/b/c.ipa") != "c.ipa" || Arg("venus") != "venus" {
		t.Fatal("Arg")
	}
}
