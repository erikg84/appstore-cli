package cmd

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/dallaslabs/appctl/core/testfixture"
)

var fixedNow = time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)

func fixNow(t *testing.T) {
	old := nowFn
	nowFn = func() time.Time { return fixedNow }
	t.Cleanup(func() { nowFn = old })
}

// credEnv sets structurally valid fake credential files and ids.
func credEnv(t *testing.T, mode os.FileMode) {
	t.Helper()
	dir := t.TempDir()
	pk := filepath.Join(dir, "play.json")
	os.WriteFile(pk, []byte(`{"type":"service_account","private_key":"x"}`), mode)
	ak := writeTestKey(t)
	os.Chmod(ak, mode)
	t.Setenv("ASC_KEY_FILE", ak)
	t.Setenv("ASC_KEY_ID", "KID")
	t.Setenv("ASC_ISSUER_ID", "ISS")
	t.Setenv("PLAY_KEY_FILE", pk)
}

func diagSeams(t *testing.T, ascErr, playErr error) {
	oa, op := diagASCPing, diagPlayPing
	t.Cleanup(func() { diagASCPing, diagPlayPing = oa, op })
	diagASCPing = func() (int, error) { return 1, ascErr }
	diagPlayPing = func(ctx context.Context, pkg string) error { return playErr }
}

func journalSeed(t *testing.T, recs ...journal.Record) {
	t.Helper()
	freshJournal(t)
	for _, r := range recs {
		r.SchemaVersion = 1
		if err := journal.Append(r); err != nil {
			t.Fatal(err)
		}
	}
}

type envOut struct {
	Verdict string          `json:"verdict"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Code        string `json:"code"`
		Hint        string `json:"hint"`
		NextActions []struct {
			Command string `json:"command"`
		} `json:"next_actions"`
		Upstream struct {
			Fields map[string]string `json:"fields"`
		} `json:"upstream"`
	} `json:"error"`
	Warnings []struct {
		Code string `json:"code"`
	} `json:"warnings"`
}

func run2(t *testing.T, args ...string) (envOut, int, string) {
	t.Helper()
	root := newTestRoot(newHistoryCmd(), newDiagnoseCmd(), newSigningCmd(), newAgeRatingCmd(), newJournalCmd())
	out, _, code, _ := runRootFull(t, root, args...)
	var e envOut
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatalf("not an envelope: %v\n%s", err, out)
	}
	return e, code, out
}

func checkOf(t *testing.T, res diagnoseResult, name string) diagnoseCheck {
	t.Helper()
	for _, c := range res.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("check %s missing in %v", name, func() (n []string) {
		for _, c := range res.Checks {
			n = append(n, c.Name+"="+c.Verdict)
		}
		return
	}())
	return diagnoseCheck{}
}

const appleVersionsJSON = `{"data":[
 {"id":"v2","attributes":{"platform":"IOS","versionString":"2.0.0","appStoreState":"REJECTED","createdDate":"2026-12-01T00:00:00Z"}},
 {"id":"v1","attributes":{"platform":"IOS","versionString":"1.0.0","appStoreState":"READY_FOR_SALE","createdDate":"2026-10-01T00:00:00Z"}}]}`

func appleHistoryRoutes() map[string]string {
	return map[string]string{
		"GET /v1/apps/6754580293/appStoreVersions":                 appleVersionsJSON,
		"GET /v1/appStoreVersions/v1/build":                        `{"data":{"id":"b1","attributes":{"version":"9","processingState":"VALID"}}}`,
		"GET /v1/appStoreVersions/v1/appStoreVersionPhasedRelease": `{"data":null}`,
		"GET /v1/appStoreVersions/v2/build":                        `{"data":{"id":"b2","attributes":{"version":"17","processingState":"VALID"}}}`,
		"GET /v1/appStoreVersions/v2/appStoreVersionPhasedRelease": `{"data":null}`,
		"GET /v1/appStoreVersions/v2/appStoreVersionLocalizations": `{"data":[]}`,
		"GET /v1/appStoreVersions/v1/appStoreVersionLocalizations": `{"data":[]}`,
		"GET /v1/builds": `{"data":[{"id":"b2","attributes":{"version":"17","processingState":"VALID","uploadedDate":"2026-12-02T00:00:00Z","expired":false},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"p1"}}}}],"included":[{"type":"preReleaseVersions","id":"p1","attributes":{"version":"2.0.0"}}]}`,
		"GET /v1/apps/6754580293/reviewSubmissions": `{"data":[{"id":"r1","attributes":{"state":"UNRESOLVED_ISSUES","platform":"IOS","submittedDate":"2026-12-03T00:00:00Z"},"relationships":{"items":{"data":[{"type":"reviewSubmissionItems","id":"i1"}]}}}],"included":[{"type":"reviewSubmissionItems","id":"i1","attributes":{"state":"REJECTED"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"v2"}}}}]}`,
	}
}

func TestHistoryMergesSourcesNewestFirst(t *testing.T) {
	fixNow(t)
	oa, op := historyAppleDate, historyPlayDate
	t.Cleanup(func() { historyAppleDate, historyPlayDate = oa, op })
	historyAppleDate = func(string, string) (string, string, error) { return "1.0.0", "2026-10-02T00:00:00Z", nil }
	historyPlayDate = func(string) (string, error) { return "2026-11-20", nil }
	useASC(t, appleHistoryRoutes())
	usePlay(t, `{"tracks":[{"track":"internal","releases":[{"name":"2.1.0","status":"completed","versionCodes":["21"]}]}]}`, "")
	testPlayBundles = `{"bundles":[{"versionCode":21,"sha256":"abc"}]}`
	t.Cleanup(func() { testPlayBundles = `{}` })
	journalSeed(t, journal.Record{TS: "2026-12-05T10:00:00Z", Command: "upload", App: "venus", Store: "google", Mode: "applied", Outcome: journal.OutcomeFailed, ErrorCode: apperr.CodePlayWrongSigningKey, ErrorMessage: "wrong key"})
	e, code, _ := run2(t, "history", "venus", "-o", "json")
	if code != 0 {
		t.Fatalf("exit %d %+v", code, e.Error)
	}
	var res historyResult
	if err := json.Unmarshal(e.Result, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Sources) != 3 || res.Total < 5 {
		t.Fatalf("%+v", res.Sources)
	}
	prev := ""
	srcs := map[string]bool{}
	kinds := map[string]bool{}
	for _, ev := range res.Timeline {
		srcs[ev.Source], kinds[ev.Kind] = true, true
		if ev.TS != "" && prev != "" && ev.TS > prev {
			t.Fatalf("not newest-first: %s after %s", ev.TS, prev)
		}
		if ev.TS != "" {
			prev = ev.TS
		}
	}
	for _, s := range []string{"apple", "google", "journal"} {
		if !srcs[s] {
			t.Errorf("no %s events", s)
		}
	}
	for _, k := range []string{"version_created", "build_uploaded", "rejected", "error"} {
		if !kinds[k] {
			t.Errorf("missing kind %s in %v", k, kinds)
		}
	}
	if res.Summary.LastFailure == nil || res.Summary.LastFailure.ErrorCode != apperr.CodePlayWrongSigningKey || len(res.Summary.LastFailure.NextActions) == 0 {
		t.Fatalf("%+v", res.Summary.LastFailure)
	}
}

func TestHistoryDegradesToPartialExitSeven(t *testing.T) {
	fixNow(t)
	oa, op := historyAppleDate, historyPlayDate
	t.Cleanup(func() { historyAppleDate, historyPlayDate = oa, op })
	historyAppleDate = func(string, string) (string, string, error) { return "", "", nil }
	historyPlayDate = func(string) (string, error) { return "", nil }
	useASC(t, appleHistoryRoutes())
	oldP := newPlayClient
	newPlayClient = func() (*play.Client, error) {
		return nil, apperr.Newf(apperr.CodePlayAuthFailed, "play: cannot authenticate")
	}
	t.Cleanup(func() { newPlayClient = oldP })
	journalSeed(t)
	e, code, _ := run2(t, "history", "venus", "-o", "json")
	if code != 7 || e.Verdict != "warn" {
		t.Fatalf("exit %d verdict %s err %+v", code, e.Verdict, e.Error)
	}
	var res historyResult
	json.Unmarshal(e.Result, &res)
	st := map[string]string{}
	for _, s := range res.Sources {
		st[s.Name] = s.Status
	}
	if st["apple"] != "ok" || st["google"] != "failed" {
		t.Fatalf("%v", st)
	}
	if len(res.Timeline) == 0 {
		t.Fatal("apple events must still be returned")
	}
}

func TestHistoryLocalOnlyNeedsNoNetwork(t *testing.T) {
	fixNow(t)
	forbidPlay(t)
	journalSeed(t, journal.Record{TS: "2026-12-05T10:00:00Z", Command: "upload", App: "venus", Store: "google", Mode: "applied", Outcome: journal.OutcomeOK})
	e, code, _ := run2(t, "history", "venus", "--include", "local", "-o", "json")
	if code != 0 {
		t.Fatalf("exit %d %+v", code, e.Error)
	}
	var res historyResult
	json.Unmarshal(e.Result, &res)
	if len(res.Timeline) != 1 || res.Timeline[0].Source != "journal" {
		t.Fatalf("%+v", res.Timeline)
	}
}

func fullCreds(t *testing.T) {
	credEnv(t, 0o600)
	diagSeams(t, nil, nil)
	fixNow(t)
}

func TestDiagnoseWrongSigningKeyFromFixtureAAB(t *testing.T) {
	fullCreds(t)
	useASC(t, map[string]string{})
	usePlay(t, `{"tracks":[]}`, "")
	cert := testfixture.NewCert("Other Key", fixedNow.AddDate(5, 0, 0))
	aab := writeAAB(t, "com.dallaslabs.venus", "400", map[string][]byte{"META-INF/UPLOAD.RSA": testfixture.PKCS7(cert)})
	journalSeed(t, journal.Record{TS: "2026-12-05T10:00:00Z", Command: "upload", App: "venus", Store: "google", Mode: "applied", Outcome: journal.OutcomeFailed,
		ErrorCode: apperr.CodePlayWrongSigningKey, Fields: map[string]string{"expected_sha1": "AA:BB:CC:DD:EE:FF:00:11:22:33:44:55:66:77:88:99:AA:BB:CC:DD"}})
	e, code, _ := run2(t, "diagnose", "venus", "--store", "google", "--aab", aab, "-o", "json")
	if code != 5 || e.Error == nil || e.Error.Code != apperr.CodeDiagChecksFailed {
		t.Fatalf("exit %d %+v", code, e.Error)
	}
	var res diagnoseResult
	json.Unmarshal(e.Result, &res)
	c := checkOf(t, res, "aab.signing")
	if c.Verdict != "fail" || c.ErrorCode != apperr.CodePlayWrongSigningKey {
		t.Fatalf("%+v", c)
	}
	if len(res.LikelyCauses) == 0 || res.LikelyCauses[0].ErrorCode != apperr.CodePlayWrongSigningKey {
		t.Fatalf("%+v", res.LikelyCauses)
	}
	if strings.Contains(string(e.Result), `"private_key"`) {
		t.Fatal("secret leaked")
	}
	// A matching key passes.
	t.Setenv("APPCTL_UPLOAD_KEY_SHA1_VENUS", cert.SHA1)
	journalSeed(t)
	e, code, _ = run2(t, "diagnose", "venus", "--store", "google", "--aab", aab, "-o", "json")
	json.Unmarshal(e.Result, &res)
	if c := checkOf(t, res, "aab.signing"); c.Verdict != "pass" {
		t.Fatalf("%+v (exit %d)", c, code)
	}
}

func TestDiagnoseExpiredProfileIPAAndBuildNumber(t *testing.T) {
	fullCreds(t)
	routes := appleHistoryRoutes()
	routes["GET /v1/apps/6754580293"] = `{"data":{"id":"6754580293","attributes":{"name":"Venus","bundleId":"com.dallaslabs.venus"}}}`
	routes["GET /v1/apps/6754580293/appInfos"] = `{"data":[]}`
	routes["GET /v1/apps/6754580293/customerReviews"] = reviewsJSON
	routes["GET /v1/certificates"] = `{"data":[]}`
	routes["GET /v1/profiles"] = `{"data":[]}`
	useASC(t, routes)
	ipa := filepath.Join(t.TempDir(), "A.ipa")
	if err := testfixture.WriteIPA(ipa, testfixture.IPAOptions{BundleID: "com.dallaslabs.venus", Version: "2.0.0", Build: "17", ProfileName: "venus appstore", ProfileExpires: fixedNow.AddDate(0, 0, -3), TeamID: "TEAM123456"}); err != nil {
		t.Fatal(err)
	}
	journalSeed(t)
	e, code, _ := run2(t, "diagnose", "venus", "--store", "apple", "--ipa", ipa, "-o", "json")
	if code != 5 {
		t.Fatalf("exit %d %+v", code, e.Error)
	}
	var res diagnoseResult
	json.Unmarshal(e.Result, &res)
	if c := checkOf(t, res, "ipa.profile"); c.Verdict != "fail" || !strings.Contains(c.Summary, "expired") {
		t.Fatalf("%+v", c)
	}
	if c := checkOf(t, res, "ipa.build_number"); c.Verdict != "fail" || c.ErrorCode != apperr.CodeASCBuildNumberNotHigher {
		t.Fatalf("%+v", c)
	}
	if c := checkOf(t, res, "apple.versions"); c.Verdict != "fail" {
		t.Fatalf("rejected version must fail: %+v", c)
	}
}

func TestDiagnoseRolloutInProgressAndAccess(t *testing.T) {
	fullCreds(t)
	useASC(t, map[string]string{})
	usePlay(t, `{"tracks":[{"track":"production","releases":[{"name":"2.0","status":"inProgress","userFraction":0.2,"versionCodes":["20"]}]}]}`, "")
	journalSeed(t)
	e, _, _ := run2(t, "diagnose", "venus", "--store", "google", "-o", "json")
	var res diagnoseResult
	json.Unmarshal(e.Result, &res)
	c := checkOf(t, res, "play.rollouts")
	if c.Verdict != "warn" || c.ErrorCode != apperr.CodePlayRolloutInProgress {
		t.Fatalf("%+v", c)
	}
	// 404 on the per-app access check: dependents skip, cause names the status.
	oa, op := diagASCPing, diagPlayPing
	t.Cleanup(func() { diagASCPing, diagPlayPing = oa, op })
	diagPlayPing = func(ctx context.Context, pkg string) error {
		if pkg == "" {
			return nil
		}
		return apperr.Newf(apperr.CodePlayPackageNoAccess, "play: googleapi: Error 404: Package not found")
	}
	e, code, _ := run2(t, "diagnose", "venus", "--store", "google", "-o", "json")
	json.Unmarshal(e.Result, &res)
	if checkOf(t, res, "play.access").Verdict != "fail" || checkOf(t, res, "play.tracks").Verdict != "skip" || code == 0 {
		t.Fatalf("exit %d %+v", code, res.Checks)
	}
}

func TestDiagnoseKeyFileWorldReadableAndDarwinLocal(t *testing.T) {
	credEnv(t, 0o644)
	diagSeams(t, nil, nil)
	fixNow(t)
	useASC(t, map[string]string{"GET /v1/certificates": `{"data":[]}`, "GET /v1/profiles": `{"data":[]}`})
	journalSeed(t)
	oh, orl := hostOS, runLocal
	t.Cleanup(func() { hostOS, runLocal = oh, orl })
	hostOS = "darwin"
	runLocal = func(ctx context.Context, name string, args ...string) (string, error) {
		switch name {
		case "xcrun":
			return "/Applications/Xcode.app/altool", nil
		case "security":
			if args[0] == "find-identity" {
				return "  1) 0123456789ABCDEF0123456789ABCDEF01234567 \"Apple Development: x (ABC)\"\n     1 valid identities found\n", nil
			}
			return "\"/Users/x/Library/Keychains/login.keychain-db\"", nil
		}
		return "", nil
	}
	e, _, _ := run2(t, "diagnose", "--store", "apple", "-o", "json")
	var res diagnoseResult
	json.Unmarshal(e.Result, &res)
	if c := checkOf(t, res, "credentials.asc_key_file"); c.Verdict != "warn" || !strings.Contains(c.Summary, "readable") {
		t.Fatalf("%+v", c)
	}
	if c := checkOf(t, res, "local.identities"); c.Verdict != "warn" || c.ErrorCode != apperr.CodeIOSNoDistIdentity {
		t.Fatalf("no distribution identity must warn: %+v", c)
	}
	if strings.Contains(string(e.Result), "0123456789ABCDEF0123456789ABCDEF01234567") {
		t.Fatal("identity hashes must not be printed")
	}
}

func TestDiagnoseFromErrorAndDoctorAlias(t *testing.T) {
	fullCreds(t)
	useASC(t, map[string]string{})
	usePlay(t, `{"tracks":[]}`, "")
	journalSeed(t)
	e, _, _ := run2(t, "doctor", "venus", "--store", "google", "--from-error", "Failed: Found: SHA1 AA:AA expected: SHA1 BB:BB. The Android App Bundle was signed with the wrong key", "-o", "json")
	var res diagnoseResult
	json.Unmarshal(e.Result, &res)
	if res.MatchedError == nil || res.MatchedError.Code != apperr.CodePlayWrongSigningKey {
		t.Fatalf("%+v", res.MatchedError)
	}
}

func TestDiagnoseNextActionsResolveToRealCommands(t *testing.T) {
	fullCreds(t)
	useASC(t, map[string]string{})
	usePlay(t, `{"tracks":[{"track":"production","releases":[{"name":"2.0","status":"inProgress","userFraction":0.2,"versionCodes":["20"]}]}]}`, "")
	journalSeed(t)
	e, _, out := run2(t, "diagnose", "venus", "--store", "google", "-o", "json")
	var res diagnoseResult
	json.Unmarshal(e.Result, &res)
	root := newRootCmd()
	n := 0
	for _, c := range res.Checks {
		for _, a := range c.NextActions {
			n++
			assertRealCommand(t, root, a.Command)
		}
	}
	if n == 0 {
		t.Fatalf("no next_actions to check\n%s", out)
	}
}

// ── signing ──────────────────────────────────────────────────────────────

const certsJSON = `{"data":[
 {"id":"c1","attributes":{"certificateType":"IOS_DISTRIBUTION","displayName":"Team Dist","expirationDate":"2027-06-01T00:00:00Z"}},
 {"id":"c2","attributes":{"certificateType":"IOS_DISTRIBUTION","displayName":"Old Dist","expirationDate":"2026-12-20T00:00:00Z"}}]}`

func signingRoutes(extra map[string]string) map[string]string {
	r := map[string]string{
		"GET /v1/certificates": certsJSON,
		"GET /v1/profiles": `{"data":[
 {"id":"p1","attributes":{"name":"venus appstore","profileState":"ACTIVE","profileType":"IOS_APP_STORE","expirationDate":"2027-06-01T00:00:00Z"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"bi"}},"certificates":{"data":[{"type":"certificates","id":"c1"}]}}},
 {"id":"p2","attributes":{"name":"venus appstore (1)","profileState":"INVALID","profileType":"IOS_APP_STORE","expirationDate":"2026-11-01T00:00:00Z"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"bi"}},"certificates":{"data":[{"type":"certificates","id":"c2"}]}}}],
 "included":[{"type":"bundleIds","id":"bi","attributes":{"identifier":"com.dallaslabs.venus"}}]}`,
		"GET /v1/apps": `{"data":[{"id":"6754580293","attributes":{"name":"Venus","bundleId":"com.dallaslabs.venus"}}]}`,
	}
	for k, v := range extra {
		r[k] = v
	}
	return r
}

func TestSigningListsShowLinksAndClutter(t *testing.T) {
	fixNow(t)
	useASC(t, signingRoutes(nil))
	journalSeed(t)
	e, code, _ := run2(t, "signing", "certs", "list", "-o", "json")
	if code != 0 {
		t.Fatalf("%d %+v", code, e.Error)
	}
	var cr signingCertsResult
	json.Unmarshal(e.Result, &cr)
	if cr.Summary.DistributionTotal != 2 || cr.Summary.DistributionLimit != 3 || len(cr.Certificates[0].Profiles) != 1 || cr.Certificates[0].DaysLeft == nil {
		t.Fatalf("%+v", cr)
	}
	if len(cr.Summary.ExpiringWithin60Days) != 1 {
		t.Fatalf("c2 expires in 10 days: %+v", cr.Summary)
	}
	e, _, _ = run2(t, "signing", "profiles", "list", "-o", "json")
	var pr signingProfilesResult
	json.Unmarshal(e.Result, &pr)
	byID := map[string]signingProfile{}
	for _, p := range pr.Profiles {
		byID[p.ID] = p
	}
	if byID["p2"].Clutter.Clutter != true || byID["p1"].Clutter.Clutter || byID["p1"].BundleID != "com.dallaslabs.venus" || byID["p1"].App != "venus" {
		t.Fatalf("%+v", pr)
	}
}

func TestSigningProfileDeleteGuardsAndApply(t *testing.T) {
	fixNow(t)
	rec := useASC(t, signingRoutes(map[string]string{
		"GET /v1/profiles/p1":    `{"data":{"id":"p1","attributes":{"name":"venus appstore","profileState":"ACTIVE","profileType":"IOS_APP_STORE"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"bi"}},"certificates":{"data":[{"type":"certificates","id":"c1"}]}}},"included":[{"type":"bundleIds","id":"bi","attributes":{"identifier":"com.dallaslabs.venus"}}]}`,
		"GET /v1/profiles/p2":    `{"data":{"id":"p2","attributes":{"name":"venus appstore (1)","profileState":"INVALID","profileType":"IOS_APP_STORE"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"bi"}},"certificates":{"data":[{"type":"certificates","id":"c2"}]}}},"included":[{"type":"bundleIds","id":"bi","attributes":{"identifier":"com.dallaslabs.venus"}}]}`,
		"DELETE /v1/profiles/p2": "",
	}))
	journalSeed(t)
	// Last active profile is refused.
	e, code, _ := run2(t, "signing", "profiles", "delete", "p1", "--yes", "-o", "json")
	if code != 5 || e.Error == nil || e.Error.Code != apperr.CodeSigningProfileInUse {
		t.Fatalf("%d %+v", code, e.Error)
	}
	// State mismatch is refused.
	e, code, _ = run2(t, "signing", "profiles", "delete", "p1", "--state", "INVALID", "--yes", "-o", "json")
	if e.Error == nil || e.Error.Code != apperr.CodeSigningProfileMismatch {
		t.Fatalf("%d %+v", code, e.Error)
	}
	if len(rec.mutations()) != 0 {
		t.Fatalf("refusals must not mutate: %v", rec.mutations())
	}
	// Dry run does not delete.
	e, code, _ = run2(t, "signing", "profiles", "delete", "p2", "--state", "INVALID", "-o", "json")
	var res signingActionResult
	json.Unmarshal(e.Result, &res)
	if code != 0 || res.Mode != "dry-run" || res.Applied || len(rec.mutations()) != 0 || res.Target["app"] != "venus" {
		t.Fatalf("%d %+v %v", code, res, rec.mutations())
	}
	// --yes deletes and is journaled.
	_, code, _ = run2(t, "signing", "profiles", "delete", "p2", "--state", "INVALID", "--yes", "-o", "json")
	if code != 0 || len(rec.mutations()) != 1 {
		t.Fatalf("%d %v", code, rec.mutations())
	}
	found := false
	for _, r := range readJournal(t) {
		if r.Command == "signing profiles delete" && r.Mode == "applied" {
			found = true
		}
	}
	if !found {
		t.Fatalf("journal: %+v", readJournal(t))
	}
	// Unknown / ambiguous targets.
	e, _, _ = run2(t, "signing", "profiles", "delete", "nope", "-o", "json")
	if e.Error == nil || e.Error.Code != apperr.CodeSigningTargetNotFound {
		t.Fatalf("%+v", e.Error)
	}
}

func TestSigningCertRevokeRefusals(t *testing.T) {
	fixNow(t)
	rec := useASC(t, signingRoutes(map[string]string{"DELETE /v1/certificates/c2": ""}))
	journalSeed(t)
	// c1 is used by profile p1.
	e, code, _ := run2(t, "signing", "certs", "revoke", "c1", "--yes", "-o", "json")
	if code != 5 || e.Error == nil || e.Error.Code != apperr.CodeSigningCertInUse || !strings.Contains(string(e.Result), "p1") {
		t.Fatalf("%d %+v %s", code, e.Error, e.Result)
	}
	// c2 is referenced by p2 as well.
	e, _, _ = run2(t, "signing", "certs", "revoke", "c2", "-o", "json")
	if e.Error == nil || e.Error.Code != apperr.CodeSigningCertInUse {
		t.Fatalf("%+v", e.Error)
	}
	if len(rec.mutations()) != 0 {
		t.Fatalf("%v", rec.mutations())
	}
}

func TestSigningCertRevokeLastActiveDistribution(t *testing.T) {
	fixNow(t)
	useASC(t, map[string]string{
		"GET /v1/certificates": `{"data":[{"id":"c9","attributes":{"certificateType":"IOS_DISTRIBUTION","displayName":"Only","expirationDate":"2027-06-01T00:00:00Z"}}]}`,
		"GET /v1/profiles":     `{"data":[]}`,
	})
	journalSeed(t)
	e, code, _ := run2(t, "signing", "certs", "revoke", "c9", "--yes", "-o", "json")
	if code != 5 || e.Error == nil || e.Error.Code != apperr.CodeSigningLastDistCert {
		t.Fatalf("%d %+v", code, e.Error)
	}
}

func TestSigningCertRevokeAppliesOnlyWithYes(t *testing.T) {
	fixNow(t)
	rec := useASC(t, map[string]string{
		"GET /v1/certificates":       `{"data":[{"id":"c1","attributes":{"certificateType":"IOS_DISTRIBUTION","displayName":"A","expirationDate":"2027-06-01T00:00:00Z"}},{"id":"c2","attributes":{"certificateType":"IOS_DISTRIBUTION","displayName":"B","expirationDate":"2027-07-01T00:00:00Z"}}]}`,
		"GET /v1/profiles":           `{"data":[]}`,
		"DELETE /v1/certificates/c1": "",
	})
	journalSeed(t)
	_, code, _ := run2(t, "signing", "certs", "revoke", "c1", "-o", "json")
	if code != 0 || len(rec.mutations()) != 0 {
		t.Fatalf("dry run: %d %v", code, rec.mutations())
	}
	_, code, _ = run2(t, "signing", "certs", "revoke", "c1", "--yes", "-o", "json")
	if code != 0 || len(rec.mutations()) != 1 {
		t.Fatalf("yes: %d %v", code, rec.mutations())
	}
}

// ── age rating ───────────────────────────────────────────────────────────

func ageRoutes() map[string]string {
	return map[string]string{
		"GET /v1/apps/6754580293/appInfos":             `{"data":[{"id":"ai-live","attributes":{"appStoreState":"READY_FOR_SALE"}},{"id":"ai-new","attributes":{"appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`,
		"GET /v1/appInfos/ai-new/ageRatingDeclaration": `{"data":{"id":"ard1","attributes":{"gambling":false,"socialMedia":null,"violenceCartoonOrFantasy":"NONE"}}}`,
		"PATCH /v1/ageRatingDeclarations/ard1":         `{"data":{"id":"ard1","attributes":{}}}`,
	}
}

func TestAgeRatingGetSetGuards(t *testing.T) {
	rec := useASC(t, ageRoutes())
	journalSeed(t)
	e, code, _ := run2(t, "age-rating", "get", "venus", "-o", "json")
	var res ageRatingResult
	json.Unmarshal(e.Result, &res)
	if code != 0 || res.AppInfoID != "ai-new" || len(res.Unset) != 1 || res.Unset[0] != "socialMedia" {
		t.Fatalf("%d %+v", code, res)
	}
	// Dry run.
	_, code, _ = run2(t, "age-rating", "set", "venus", "--field", "socialMedia", "--value", "false", "-o", "json")
	if code != 0 || len(rec.mutations()) != 0 {
		t.Fatalf("%d %v", code, rec.mutations())
	}
	// Already-set value refused without --force.
	e, code, _ = run2(t, "age-rating", "set", "venus", "--field", "gambling", "--value", "true", "--yes", "-o", "json")
	if code == 0 || len(rec.mutations()) != 0 {
		t.Fatalf("%d %v", code, rec.mutations())
	}
	// Unknown field is a usage error.
	_, code, _ = run2(t, "age-rating", "set", "venus", "--field", "nope", "--value", "x", "--yes", "-o", "json")
	if code != 2 {
		t.Fatalf("exit %d", code)
	}
	// Apply.
	_, code, _ = run2(t, "age-rating", "set", "venus", "--field", "socialMedia", "--value", "false", "--yes", "-o", "json")
	if code != 0 || len(rec.mutations()) != 1 || !strings.Contains(rec.mutations()[0], "/v1/ageRatingDeclarations/ard1") {
		t.Fatalf("%d %v", code, rec.mutations())
	}
	for _, c := range rec.calls {
		if strings.Contains(c, "ai-live") {
			t.Fatalf("the live appInfo must never be touched: %s", c)
		}
	}
}

func TestAgeRatingNoEditableAppInfo(t *testing.T) {
	useASC(t, map[string]string{"GET /v1/apps/6754580293/appInfos": `{"data":[{"id":"ai-live","attributes":{"appStoreState":"READY_FOR_SALE"}}]}`})
	journalSeed(t)
	e, code, _ := run2(t, "age-rating", "set", "venus", "--field", "socialMedia", "--value", "false", "--yes", "-o", "json")
	if code != 5 || e.Error == nil || e.Error.Code != apperr.CodeVersionNotEditable {
		t.Fatalf("%d %+v", code, e.Error)
	}
}

func TestDiagnoseAgeRatingUnsetFails(t *testing.T) {
	fullCreds(t)
	routes := ageRoutes()
	routes["GET /v1/apps/6754580293/customerReviews"] = `{"data":[]}`
	routes["GET /v1/apps/6754580293"] = `{"data":{"id":"6754580293","attributes":{"name":"Venus","bundleId":"com.dallaslabs.venus"}}}`
	routes["GET /v1/apps/6754580293/appStoreVersions"] = `{"data":[]}`
	routes["GET /v1/builds"] = `{"data":[]}`
	routes["GET /v1/apps/6754580293/reviewSubmissions"] = `{"data":[]}`
	routes["GET /v1/certificates"] = `{"data":[]}`
	routes["GET /v1/profiles"] = `{"data":[]}`
	useASC(t, routes)
	journalSeed(t)
	e, _, _ := run2(t, "diagnose", "venus", "--store", "apple", "-o", "json")
	var res diagnoseResult
	json.Unmarshal(e.Result, &res)
	if c := checkOf(t, res, "apple.age_rating"); c.Verdict != "warn" || c.ErrorCode != apperr.CodeASCAgeRatingIncomplete {
		t.Fatalf("unconfirmed unset field must warn: %+v", c)
	}
	// A past ASC_AGE_RATING_INCOMPLETE failure proves Apple blocks on it: fail.
	journalSeed(t, journal.Record{TS: "2026-12-09T10:00:00Z", Command: "submit", App: "venus", Store: "apple", Mode: "applied", Outcome: journal.OutcomeFailed, ErrorCode: apperr.CodeASCAgeRatingIncomplete})
	e, _, _ = run2(t, "diagnose", "venus", "--store", "apple", "-o", "json")
	json.Unmarshal(e.Result, &res)
	if c := checkOf(t, res, "apple.age_rating"); c.Verdict != "fail" {
		t.Fatalf("confirmed: %+v", c)
	}
}

func TestSubmitErrorExposesAssociatedErrors(t *testing.T) {
	raw := &asc.APIError{Method: "POST", Path: "/v1/reviewSubmissionItems", Status: 409, Codes: []string{"STATE_ERROR.ENTITY_STATE_INVALID"},
		Details:    []string{"This resource cannot be reviewed", "/v1/ageRatingDeclarations/abc: ENTITY_ERROR.ATTRIBUTE.REQUIRED You must provide a value for the attribute 'socialMedia'"},
		Associated: []asc.AssociatedError{{Path: "/v1/ageRatingDeclarations/abc", Code: "ENTITY_ERROR.ATTRIBUTE.REQUIRED", Detail: "You must provide a value for the attribute 'socialMedia'"}}}
	err := apperr.Classify(raw, "apple", nil)
	if err.Code != apperr.CodeASCAgeRatingIncomplete || err.Upstream == nil || err.Upstream.Fields["missing_attribute"] != "socialMedia" || err.Upstream.Fields["associated_1_path"] != "/v1/ageRatingDeclarations/abc" {
		t.Fatalf("%+v %+v", err, err.Upstream)
	}
	if len(err.NextActions) == 0 || !strings.Contains(err.NextActions[0].Command, "age-rating") {
		t.Fatalf("%+v", err.NextActions)
	}
}

// ── goldens ──────────────────────────────────────────────────────────────

func goldenRun(t *testing.T, name string, args ...string) {
	t.Helper()
	_, _, out := run2(t, args...)
	golden(t, name, out)
}

func TestGoldenSigningCertsList(t *testing.T) {
	fixNow(t)
	useASC(t, signingRoutes(nil))
	journalSeed(t)
	goldenRun(t, "signing_certs_list", "signing", "certs", "list", "-o", "json")
}

func TestGoldenSigningCertRevokeRefused(t *testing.T) {
	fixNow(t)
	useASC(t, signingRoutes(nil))
	journalSeed(t)
	goldenRun(t, "signing_certs_revoke_refused", "signing", "certs", "revoke", "c1", "--yes", "-o", "json")
}

func TestGoldenAgeRatingGet(t *testing.T) {
	useASC(t, ageRoutes())
	journalSeed(t)
	goldenRun(t, "age_rating_get", "age-rating", "get", "venus", "-o", "json")
}

func TestGoldenHistoryLocal(t *testing.T) {
	fixNow(t)
	journalSeed(t, journal.Record{RunID: "r1", TS: "2026-12-05T10:00:00Z", Command: "upload", App: "venus", Store: "google", Mode: "applied", Outcome: journal.OutcomeFailed, ErrorCode: apperr.CodePlayWrongSigningKey, ErrorMessage: "wrong key"})
	goldenRun(t, "history_local", "history", "venus", "--include", "local", "-o", "json")
}

func TestGoldenDiagnoseFromError(t *testing.T) {
	fullCreds(t)
	useASC(t, map[string]string{})
	usePlay(t, `{"tracks":[]}`, "")
	journalSeed(t)
	_, _, out := run2(t, "diagnose", "venus", "--store", "google", "--from-error", "Failed: Found: SHA1 AA:AA expected: SHA1 BB:BB. The Android App Bundle was signed with the wrong key", "-o", "json")
	var m map[string]any
	json.Unmarshal([]byte(out), &m)
	// Paths and timings are volatile: keep only the stable verdict shape.
	res, _ := m["result"].(map[string]any)
	stable := map[string]any{"verdict": res["verdict"], "matched_error": res["matched_error"], "stores": res["stores"]}
	b, _ := json.Marshal(map[string]any{"meta": map[string]any{}, "result": stable})
	golden(t, "diagnose_from_error", string(b))
}

// assocErr mimics asc.APIError carrying Apple's nested errors.
type assocErr struct{}

func (assocErr) Error() string {
	return "app store connect POST /v1/reviewSubmissionItems (409): This resource cannot be reviewed | /v1/ageRatingDeclarations/abc: ENTITY_ERROR.ATTRIBUTE.REQUIRED You must provide a value for the attribute 'socialMedia'"
}
func (assocErr) UpstreamFields() map[string]string {
	return map[string]string{"missing_attribute": "socialMedia", "associated_1_path": "/v1/ageRatingDeclarations/abc"}
}

// ── reviews ──────────────────────────────────────────────────────────────

const reviewsJSON = `{"data":[
 {"id":"rv1","attributes":{"rating":1,"title":"Broken","body":"Crashes","reviewerNickname":"ann","createdDate":"2026-12-08T10:00:00Z","territory":"USA"},"relationships":{"response":{"data":null}}},
 {"id":"rv2","attributes":{"rating":5,"title":"Great","body":"Love it","reviewerNickname":"bob","createdDate":"2026-12-07T10:00:00Z","territory":"GBR"},"relationships":{"response":{"data":{"type":"customerReviewResponses","id":"rs2"}}}},
 {"id":"rv3","attributes":{"rating":2,"title":"Meh","body":"Slow","reviewerNickname":"cy","createdDate":"2026-10-01T10:00:00Z","territory":"USA"},"relationships":{"response":{"data":null}}}],
 "included":[{"type":"customerReviewResponses","id":"rs2","attributes":{"responseBody":"Thanks!","state":"PUBLISHED"}}]}`

func run3(t *testing.T, args ...string) (envOut, int, string) {
	t.Helper()
	root := newTestRoot(newReviewsCmd())
	out, _, code, _ := runRootFull(t, root, args...)
	var e envOut
	if err := json.Unmarshal([]byte(out), &e); err != nil {
		t.Fatalf("not an envelope: %v\n%s", err, out)
	}
	return e, code, out
}

func TestReviewsListFilters(t *testing.T) {
	fixNow(t)
	useASC(t, map[string]string{"GET /v1/apps/6754580293/customerReviews": reviewsJSON})
	journalSeed(t)
	count := func(args ...string) int {
		e, code, _ := run3(t, append([]string{"reviews", "list", "venus", "--store", "ios", "-o", "json"}, args...)...)
		if code != 0 {
			t.Fatalf("exit %d %+v", code, e.Error)
		}
		var rs []map[string]any
		json.Unmarshal(e.Result, &rs)
		return len(rs)
	}
	if n := count(); n != 3 {
		t.Fatalf("all: %d", n)
	}
	if n := count("--unanswered"); n != 2 {
		t.Fatalf("unanswered: %d", n)
	}
	if n := count("--unanswered", "--rating", "1"); n != 1 {
		t.Fatalf("rating: %d", n)
	}
	if n := count("--since", "30d"); n != 2 {
		t.Fatalf("since: %d", n)
	}
	if n := count("--territory", "GBR"); n != 1 {
		t.Fatalf("territory: %d", n)
	}
	// legacy form still works
	if _, code, _ := run3(t, "reviews", "venus", "--store", "ios", "-o", "json"); code != 0 {
		t.Fatalf("legacy exit %d", code)
	}
}

func replyRoutes(existing bool) map[string]string {
	r := map[string]string{
		"GET /v1/customerReviews/rv1":            `{"data":{"id":"rv1","attributes":{"rating":1}}}`,
		"POST /v1/customerReviewResponses":       `{"data":{"id":"rs9","attributes":{"responseBody":"ok","state":"PENDING_PUBLISH"}}}`,
		"DELETE /v1/customerReviewResponses/rs1": "",
	}
	if existing {
		r["GET /v1/customerReviews/rv1/response"] = `{"data":{"id":"rs1","attributes":{"responseBody":"old","state":"PUBLISHED"}}}`
	} else {
		r["GET /v1/customerReviews/rv1/response"] = `{"data":null}`
	}
	return r
}

func TestReviewsReplyDryRunThenYes(t *testing.T) {
	rec := useASC(t, replyRoutes(false))
	journalSeed(t)
	e, code, _ := run3(t, "reviews", "reply", "venus", "--review", "rv1", "--text", "Thanks, fixed in 2.1", "-o", "json")
	var res reviewReplyResult
	json.Unmarshal(e.Result, &res)
	if code != 0 || res.Mode != "dry-run" || res.Action != "create" || res.Limit != appleReplyLimit || res.Limits["google"] != 350 || len(rec.mutations()) != 0 {
		t.Fatalf("%d %+v %v", code, res, rec.mutations())
	}
	e, code, _ = run3(t, "reviews", "reply", "venus", "--review", "rv1", "--text", "Thanks, fixed in 2.1", "--yes", "-o", "json")
	json.Unmarshal(e.Result, &res)
	if code != 0 || !res.Applied || len(rec.mutations()) != 1 || !strings.HasPrefix(rec.mutations()[0], "POST") {
		t.Fatalf("%d %+v %v", code, res, rec.mutations())
	}
	found := false
	for _, r := range readJournal(t) {
		if r.Command == "reviews reply" && r.Mode == "applied" {
			found = true
		}
	}
	if !found {
		t.Fatal("not journaled")
	}
}

func TestReviewsReplyExistingNeedsReplace(t *testing.T) {
	rec := useASC(t, replyRoutes(true))
	journalSeed(t)
	e, code, _ := run3(t, "reviews", "reply", "venus", "--review", "rv1", "--text", "New text", "--yes", "-o", "json")
	if code != 5 || e.Error == nil || e.Error.Code != apperr.CodeReviewResponseExists || len(rec.mutations()) != 0 {
		t.Fatalf("%d %+v %v", code, e.Error, rec.mutations())
	}
	_, code, _ = run3(t, "reviews", "reply", "venus", "--review", "rv1", "--text", "New text", "--replace", "--yes", "-o", "json")
	m := rec.mutations()
	if code != 0 || len(m) != 2 || !strings.HasPrefix(m[0], "DELETE") || !strings.HasPrefix(m[1], "POST") {
		t.Fatalf("%d %v", code, m)
	}
}

func TestReviewsReplyTooLongAndNotFound(t *testing.T) {
	rec := useASC(t, map[string]string{})
	journalSeed(t)
	e, code, _ := run3(t, "reviews", "reply", "venus", "--review", "rv1", "--text", strings.Repeat("x", 351), "--store", "google", "-o", "json")
	if code != 2 && (e.Error == nil || e.Error.Code != apperr.CodeReviewResponseTooLong) {
		t.Fatalf("%d %+v", code, e.Error)
	}
	if e.Error.Code != apperr.CodeReviewResponseTooLong || len(rec.calls) != 0 {
		t.Fatalf("%+v calls=%v", e.Error, rec.calls)
	}
	rec2 := useASC(t, map[string]string{"GET /v1/customerReviews/nope": "404"})
	e, code, _ = run3(t, "reviews", "reply", "venus", "--review", "nope", "--text", "hi", "--yes", "-o", "json")
	if code != 3 || e.Error == nil || e.Error.Code != apperr.CodeReviewNotFound || len(rec2.mutations()) != 0 {
		t.Fatalf("%d %+v", code, e.Error)
	}
}

func TestReviewsReplyStatusAndPlay(t *testing.T) {
	useASC(t, map[string]string{
		"GET /v1/customerReviews/rv2":          `{"data":{"id":"rv2","attributes":{"rating":5}}}`,
		"GET /v1/customerReviews/rv2/response": `{"data":{"id":"rs2","attributes":{"responseBody":"Thanks!","state":"PENDING_PUBLISH"}}}`,
	})
	journalSeed(t)
	e, code, _ := run3(t, "reviews", "reply-status", "venus", "--review", "rv2", "-o", "json")
	var st reviewStatusResult
	json.Unmarshal(e.Result, &st)
	if code != 0 || st.State != "PENDING_PUBLISH" || !st.HasResponse {
		t.Fatalf("%d %+v", code, st)
	}
	rec := usePlay(t, `{"tracks":[]}`, "")
	e, code, _ = run3(t, "reviews", "reply", "venus", "--store", "google", "--review", "gp1", "--text", "Fixed in 2.1", "--yes", "-o", "json")
	if code != 0 || !rec.has("POST") {
		t.Fatalf("%d %+v %v", code, e.Error, rec.calls)
	}
}

func TestResolutionCenterIsDocumentedAsUnavailable(t *testing.T) {
	root := newRootCmd()
	out, _, _, _ := runRootFull(t, root, "capabilities", "-o", "json")
	if !strings.Contains(out, "Resolution Center") || !strings.Contains(out, `"limitations"`) {
		t.Fatal("capabilities must state the Resolution Center limit")
	}
	out, _, _, _ = runRootFull(t, newRootCmd(), "errors", "--match", "cannot reply to App Review: Resolution Center messages are not available in the App Store Connect API", "-o", "json")
	if !strings.Contains(out, apperr.CodeASCResolutionCenterUnavailable) {
		t.Fatal(out)
	}
}

func TestDiagnoseFlagsUnansweredLowRatedReviews(t *testing.T) {
	fullCreds(t)
	routes := appleHistoryRoutes()
	routes["GET /v1/apps/6754580293"] = `{"data":{"id":"6754580293","attributes":{"name":"Venus","bundleId":"com.dallaslabs.venus"}}}`
	routes["GET /v1/apps/6754580293/customerReviews"] = reviewsJSON
	routes["GET /v1/apps/6754580293/appInfos"] = `{"data":[]}`
	routes["GET /v1/certificates"] = `{"data":[]}`
	routes["GET /v1/profiles"] = `{"data":[]}`
	useASC(t, routes)
	journalSeed(t)
	e, _, _ := run2(t, "diagnose", "venus", "--store", "apple", "-o", "json")
	var res diagnoseResult
	json.Unmarshal(e.Result, &res)
	if c := checkOf(t, res, "apple.reviews_unanswered"); c.Verdict != "warn" {
		t.Fatalf("%+v", c)
	}
}
