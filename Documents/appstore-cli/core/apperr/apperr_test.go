package apperr

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"google.golang.org/api/googleapi"
)

// fakeASC mimics asc.APIError.
type fakeASC struct {
	status  int
	codes   []string
	details []string
	method  string
	path    string
}

func (e *fakeASC) Error() string {
	return fmt.Sprintf("app store connect %s %s (%d): %s", e.method, e.path, e.status, strings.Join(e.details, " | "))
}
func (e *fakeASC) UpstreamStore() string   { return "apple" }
func (e *fakeASC) UpstreamStatus() int     { return e.status }
func (e *fakeASC) UpstreamCodes() []string { return e.codes }
func (e *fakeASC) UpstreamDetail() string  { return strings.Join(e.details, " | ") }

func gerr(code int, msg, reason string) error {
	return &googleapi.Error{Code: code, Message: msg, Errors: []googleapi.ErrorItem{{Reason: reason, Message: msg}}}
}

// Realistic upstream bodies, one or more per catalog code.
func classifyCases() map[string][]struct {
	err   error
	store string
} {
	type c = struct {
		err   error
		store string
	}
	return map[string][]c{
		CodeUsageError:                     {{errors.New(`required flag(s) "app" not set`), ""}, {errors.New(`unknown flag: --nope`), ""}, {errors.New("--file is required"), ""}},
		CodeUnknownApp:                     {{errors.New(`unknown app "venuss"`), ""}},
		CodeNoASCID:                        {{errors.New(`app "task-helper" has no App Store Connect ID (Android-only?); this command needs an iOS app`), ""}},
		CodeNoPlayPackage:                  {{errors.New(`app "ios-only-app" has no Google Play package`), ""}},
		CodeMissingCredentials:             {{errors.New("read play service account key: open /x/play.json: no such file or directory"), ""}, {errors.New("ASC key file is not readable (set ASC_KEY_FILE): open /x.p8: no such file or directory"), "apple"}},
		CodeRefusedNeedsYes:                {{errors.New("refused: upload needs --yes to apply (--strict was set)"), ""}},
		CodeServerUnsupported:              {{errors.New("upload does not support --server; run it directly"), ""}},
		CodeServerUnreachable:              {{errors.New("appctl-server unreachable at http://x:1: connection refused"), ""}},
		CodeServerError:                    {{errors.New("appctl-server returned 502 Bad Gateway"), ""}},
		CodeDiagChecksFailed:               {{errors.New("diag: 2 of 7 checks failed"), ""}},
		CodeArtifactInvalid:                {{errors.New("/tmp/app.aab is not a valid .aab (zip): zip: not a valid zip file"), ""}, {errors.New("/tmp/a.ipa has no Payload/<name>.app/Info.plist (not an iOS app archive)"), ""}},
		CodeVersionNotFound:                {{errors.New(`no version "7.0.0" found for venus`), ""}},
		CodeVersionAmbiguous:               {{errors.New(`version "7.0.0" matches 2 platforms; pass --platform (e.g. IOS)`), ""}},
		CodeVersionDeleteState:             {{errors.New("refusing to delete venus IOS 2.4.0: state is READY_FOR_SALE (only PREPARE_FOR_SUBMISSION can be deleted)"), ""}},
		CodeVersionNotEditable:             {{errors.New("version 2.4.0 is in state IN_REVIEW; submit only works on PREPARE_FOR_SUBMISSION"), ""}},
		CodeNotesTooLong:                   {{errors.New("release notes are 612 characters; Google Play allows at most 500"), ""}, {errors.New("What's New is 4100 characters; App Store Connect allows 4000"), ""}},
		CodeSigningCertInUse:               {{errors.New("refused: certificate ABC123 (Apple Distribution: Acme) is still referenced by 2 profile(s): P1, P2; delete those profiles first"), ""}},
		CodeSigningLastDistCert:            {{errors.New("refused: certificate ABC123 is the only active distribution certificate; revoking it would leave the team unable to sign App Store builds"), ""}},
		CodeSigningProfileInUse:            {{errors.New("refused: profile P1 is the only ACTIVE IOS_APP_STORE profile for com.dallaslabs.venus; pass --allow-active to delete it anyway"), ""}},
		CodeSigningProfileMismatch:         {{errors.New("refused: profile P1 has state ACTIVE and type IOS_APP_STORE, not the requested state INVALID"), ""}},
		CodeSigningTargetNotFound:          {{errors.New(`no profile matches "venus appstore old"`), ""}, {errors.New(`no certificate matches "ZZ"`), ""}},
		CodeSigningTargetAmbiguous:         {{errors.New(`"venus appstore" matches 3 profiles (P1, P2, P3); use the id`), ""}},
		CodeASCAgeRatingIncomplete:         {{&fakeASC{409, []string{"STATE_ERROR.ENTITY_STATE_INVALID"}, []string{"This resource cannot be reviewed", "/v1/ageRatingDeclarations/abc: ENTITY_ERROR.ATTRIBUTE.REQUIRED You must provide a value for the attribute 'socialMedia'"}, "POST", "/v1/reviewSubmissionItems"}, "apple"}},
		CodeReviewNotFound:                 {{errors.New(`no review matches id 00000000-0000-0000-0000-000000000000 for venus`), ""}},
		CodeReviewResponseExists:           {{errors.New(`refused: review R1 already has a PUBLISHED response; pass --replace to delete it and post the new text (the API cannot edit a response)`), ""}},
		CodeReviewResponseTooLong:          {{errors.New(`reply text is 412 characters; the google limit is 350`), ""}},
		CodeReviewResponseNotAllowed:       {{errors.New(`review response not allowed: the account may not reply to this review`), ""}},
		CodeASCResolutionCenterUnavailable: {{errors.New(`cannot reply to App Review: Resolution Center messages are not available in the App Store Connect API`), ""}},
		CodeErrorCodeNotFound:              {{errors.New(`unknown error code "FOO_BAR"`), ""}},
		CodePlaybookNotFound:               {{errors.New(`unknown playbook "nope"`), ""}},
		CodeJournalUnavailable:             {{errors.New("journal: open /x/journal.jsonl: permission denied"), ""}},
		CodePlayWrongSigningKey:            {{gerr(400, "The Android App Bundle was signed with the wrong key. Found: SHA1: 9F:2A:11:5C:7D:3E:90:B4:61:0A:CC:18:E2:47:5B:D3:8A:F0:2C:6E, expected: SHA1: 4B:E1:70:93:AA:0D:C5:3F:82:19:6C:D7:E8:55:21:B0:9A:3D:F4:0C.", "badRequest"), "google"}},
		CodePlayPackageNoAccess:            {{gerr(404, "Package not found: com.dallaslabs.venus.", "notFound"), "google"}, {gerr(403, "The caller does not have permission", "forbidden"), "google"}},
		CodePlayVersionCodeUsed:            {{gerr(403, "Version code 17 has already been used.", "forbidden"), "google"}},
		CodePlayRolloutInProgress:          {{errors.New("track production has a inProgress release [314]; complete or halt-and-replace it first (appctl rollout complete)"), "google"}},
		CodePlayNoRolloutToChange:          {{errors.New("track production has no release in status inProgress/halted; cannot complete the rollout"), "google"}},
		CodePlayNothingToPromote:           {{errors.New("track internal has no release to promote"), "google"}},
		CodePlayPackageMismatch:            {{errors.New(`bundle package "org.x" does not match app package "com.y"`), "google"}},
		CodePlayDraftAppStatus:             {{gerr(400, "Only releases with status draft may be created on draft app.", "badRequest"), "google"}},
		CodePlayAuthFailed:                 {{errors.New(`oauth2: cannot fetch token: 400 Bad Request Response: {"error":"invalid_grant","error_description":"Invalid JWT Signature."}`), "google"}},
		CodePlayRateLimit:                  {{gerr(429, "Quota exceeded for quota metric 'Queries'", "rateLimitExceeded"), "google"}},
		CodeASCStateVersionNotDeletable:    {{&fakeASC{409, []string{"STATE_ERROR"}, []string{"The version of the app can't be deleted because it is not the first version."}, "DELETE", "/v1/appStoreVersions/abc"}, "apple"}},
		CodeASCStateError:                  {{&fakeASC{409, []string{"STATE_ERROR.ENTITY_STATE_INVALID"}, []string{"The version is not in an editable state"}, "PATCH", "/v1/appStoreVersions/abc"}, "apple"}},
		CodeASCAgreementRequired:           {{&fakeASC{403, []string{"FORBIDDEN.REQUIRED_AGREEMENTS_MISSING_OR_EXPIRED"}, []string{"A required agreement is missing or has expired."}, "GET", "/v1/apps"}, "apple"}},
		CodeASCAuth401:                     {{&fakeASC{401, []string{"NOT_AUTHORIZED"}, []string{"Authentication credentials are missing or invalid."}, "GET", "/v1/apps"}, "apple"}},
		CodeASCAuth403:                     {{&fakeASC{403, []string{"FORBIDDEN_ERROR"}, []string{"This request is forbidden for security reasons."}, "POST", "/v1/reviewSubmissions"}, "apple"}},
		CodeASCBuildNotValid:               {{errors.New("build 17 for version 2.4.0 is not listed by App Store Connect (run: appctl builds wait)"), "apple"}},
		CodeASCBuildProcessing:             {{errors.New("build 17 for version 2.4.0 is PROCESSING, not VALID (run: appctl builds wait)"), "apple"}},
		CodeASCBuildInvalid:                {{errors.New("build 17 (2.4.0) processing ended in state INVALID"), "apple"}},
		CodeASCBuildNumberNotHigher:        {{errors.New("ERROR: [ContentDelivery.Uploader] Redundant Binary Upload. You've already uploaded a build with build number '17' for version 2.4.0."), "apple"}},
		CodeASCMissingWhatsNew:             {{&fakeASC{409, []string{"ENTITY_ERROR.ATTRIBUTE.REQUIRED"}, []string{"You must provide a value for the attribute 'whatsNew'"}, "PATCH", "/v1/appStoreVersionLocalizations/x"}, "apple"}, {errors.New("pass --whats-new-file or --whats-new (or --skip-whats-new for a first release)"), ""}},
		CodeASCMissingScreenshots:          {{&fakeASC{409, []string{"ENTITY_ERROR.RELATIONSHIP.REQUIRED"}, []string{"You must provide screenshots for the 13-inch iPad display size."}, "PATCH", "/v1/reviewSubmissions/x"}, "apple"}},
		CodeASCMissingMetadata:             {{&fakeASC{409, []string{"ENTITY_ERROR.ATTRIBUTE.REQUIRED"}, []string{"You must provide a value for the attribute 'supportUrl'"}, "POST", "/v1/reviewSubmissionItems"}, "apple"}},
		CodeASCExportCompliance:            {{&fakeASC{409, nil, []string{"Missing Compliance: usesNonExemptEncryption is not set"}, "PATCH", "/v1/reviewSubmissions/x"}, "apple"}},
		CodeASCReviewInProgress:            {{errors.New("review submission 8f3c is already IN_REVIEW for this app; wait for it or cancel it first"), "apple"}},
		CodeASCCertLimit:                   {{&fakeASC{409, nil, []string{"You already have a current iOS Distribution certificate or a pending certificate request."}, "POST", "/v1/certificates"}, "apple"}},
		CodeASCTimeout:                     {{errors.New("timed out waiting for build 17 (2.4.0); last state PROCESSING"), "apple"}, {errors.New(`Get "https://api.appstoreconnect.apple.com/v1/builds": context deadline exceeded (Client.Timeout exceeded while awaiting headers)`), "apple"}},
		CodeASCRateLimit:                   {{&fakeASC{429, []string{"RATE_LIMIT_EXCEEDED"}, []string{"Rate limit exceeded"}, "GET", "/v1/builds"}, "apple"}},
		CodeASCNotFound:                    {{&fakeASC{404, []string{"NOT_FOUND"}, []string{"The specified resource does not exist"}, "GET", "/v1/apps/9"}, "apple"}},
		CodeAltoolAuthFailed:               {{errors.New("altool upload reported errors:\nERROR: [altool.1] Unable to authenticate. (Failed to authenticate with the provided API key.)"), "apple"}},
		CodeAltoolNotFound:                 {{errors.New(`xcrun altool is unavailable (install Xcode command line tools): exec: "xcrun": executable file not found in $PATH`), "apple"}},
		CodeAppleNeedsMacOS:                {{errors.New("Apple uploads need macOS with Xcode (xcrun altool)"), "apple"}},
		CodeIOSKeychainLocked:              {{errors.New("/usr/bin/codesign --force --sign ABC: errSecInternalComponent\nCommand CodeSign failed with a nonzero exit code"), ""}},
		CodeIOSNoDistIdentity:              {{errors.New(`error: No signing certificate "iOS Distribution" found: No "iOS Distribution" signing certificate matching team ID "ABCDE12345" with a private key was found.`), ""}},
		CodeIOSProfileMismatch:             {{errors.New("error: No iOS App Store profiles for team matching ABCDE12345 are installed."), ""}},
		CodeIOSSPMNoProfiles:               {{errors.New("error: PackageProduct 'Foo' does not support provisioning profiles, but provisioning profile 'X' has been manually specified."), ""}},
		CodeFirebaseAuth:                   {{errors.New("firebase auth error: FIREBASE_PROJECT_ID is not set"), ""}},
		CodeFirebaseAPI:                    {{errors.New("firebase api error: GA4 property not linked"), ""}},
		CodeCrashlytics:                    {{errors.New("crashlytics error: BigQuery export not found"), ""}},
		CodeTimeout:                        {{fmt.Errorf("upload: %w", context.DeadlineExceeded), "google"}},
		CodeNetworkError:                   {{errors.New(`Get "https://x/y": dial tcp: lookup x: no such host`), ""}},
		CodeUpstreamUnavailable:            {{gerr(503, "The service is currently unavailable.", "backendError"), "google"}},
		CodeUpstreamRejected:               {{&fakeASC{422, []string{"X"}, []string{"brand new validation message"}, "POST", "/v1/x"}, "apple"}},
		CodePartialFailure:                 {{errors.New("2 of 6 rows failed"), ""}},
		CodeHumanActionRequired:            {{errors.New(`human action required: unlock the login keychain on mac-studio, then run appctl sign ios --resume`), ""}},
		CodeProjectProfileMissing:          {{errors.New(`no project profile for app "venus" on host macbook-pro`), ""}},
		CodeProjectCheckFailed:             {{errors.New(`project check failed for cabinet-doors: 2 failing checks (android.keystore, ios.signing_host)`), ""}},
		CodeVersionCollision:               {{errors.New(`version collision: versionCode 3 is already used on Play (track production)`), ""}},
		CodeVersionSourceBad:               {{errors.New(`cannot read version source androidApp/build.gradle.kts: versionCode not found`), ""}},
		CodeKeystoreNotFound:               {{errors.New(`no keystore found for weekend-playbook (expected upload key SHA1 7E:C2:CC:A6)`), ""}},
		CodeKeystoreWrongKey:               {{errors.New(`keystore weekendplayboo-key-store.jks does not contain the expected upload key 7E:C2:CC:A6 (found 11:22:33:44)`), ""}},
		CodeKeystorePasswordNone:           {{errors.New(`no password source opened the keystore cabinetdoors-upload-key.jks (tried 4 candidates)`), ""}},
		CodeBuildFailed:                    {{errors.New(`build failed: gradle :androidApp:bundleRelease exited with status 1 (log /tmp/x/gradle.log)`), ""}},
		CodeBuildArtifactMismatch:          {{errors.New(`built artifact does not match: versionCode expected 4, found 3`), ""}},
		CodeGitDirtyTree:                   {{errors.New(`working tree is dirty: 2 modified, 1 untracked files in /repo`), ""}},
		CodeGitPushRefused:                 {{errors.New(`refusing to push: origin git@github.com:OpenTradeOSS/OpenTrade.git is not an owner repo`), ""}},
		CodeSignHostUnreachable:            {{errors.New(`signing host mac-studio unreachable: ssh: connect to host mac-studio port 22: Operation timed out`), ""}},
		CodeSignPreconditionFailed:         {{errors.New(`signing precondition failed: 3 active Distribution certificates (cap 3) and none on the signing host`), ""}},
		CodeSignExportFailed:               {{errors.New(`exportArchive failed on mac-studio: error: exportArchive: No signing certificate "iOS Distribution" found`), ""}},
		CodeReleaseRunNotFound:             {{errors.New(`no release run "rel-20261213-abc" (see appctl release runs)`), ""}},
		CodeReleaseVerifyMismatch:          {{errors.New(`release verify: live version does not match: google-play shows 1.0.9 (expected 1.1.0)`), ""}},
		CodePlayReviews7Day:                {{errors.New(`play reviews api returns only reviews from the last 7 days`), ""}},
		CodeFirebaseProjectUnmapped:        {{errors.New(`firebase project is not mapped for app "polity-now" (set it with: appctl project set polity-now --firebase-project <id> --yes)`), ""}},
		CodeVitalsUnavailable:              {{errors.New(`vitals unavailable for org.dallaslabs.venus (android crash): the app has no vitals data in this window`), ""}},
		CodeCredsPushFailed:                {{errors.New(`creds push failed on dell-xps: sha256 of the copied key differs`), ""}},
		CodeSelfInstallFailed:              {{errors.New(`self install failed on dell-xps: installed version dev-abc123 != built dev-def456`), ""}},
		CodeHostUnreachable:                {{errors.New(`host dualrig unreachable: ssh: Could not resolve hostname dualrig`), ""}},
		CodeUnknownError:                   {{errors.New("something nobody has seen before"), ""}},
	}
}

func TestEveryCatalogCodeIsClassifiedFromRealisticUpstreamText(t *testing.T) {
	cases := classifyCases()
	for _, e := range Catalog() {
		list, ok := cases[e.Code]
		if !ok {
			t.Errorf("no classifier case for catalog code %s", e.Code)
			continue
		}
		for i, c := range list {
			got := Classify(c.err, c.store, nil)
			if got.Code != e.Code {
				t.Errorf("%s case %d: classified as %s (%q)", e.Code, i, got.Code, c.err)
			}
			if got.ExitCode != e.Category.ExitCode() || got.Category != e.Category {
				t.Errorf("%s: category/exit mismatch %v %d", e.Code, got.Category, got.ExitCode)
			}
			if got.Hint == "" || len(got.NextActions) == 0 {
				t.Errorf("%s: classified error lacks hint/next actions", e.Code)
			}
		}
	}
	for code := range cases {
		if Lookup(code) == nil {
			t.Errorf("case for unknown code %s", code)
		}
	}
}

func TestCatalogIntegrity(t *testing.T) {
	seen := map[string]bool{}
	for _, e := range Catalog() {
		if seen[e.Code] {
			t.Fatalf("duplicate %s", e.Code)
		}
		seen[e.Code] = true
		if e.Code != strings.ToUpper(e.Code) || strings.ContainsAny(e.Code, " -") {
			t.Errorf("bad code name %q", e.Code)
		}
		if e.Summary == "" || e.Cause == "" || len(e.Fix) == 0 || len(e.Confirm) == 0 || len(e.NextActions) == 0 || e.Example == "" || e.Hint == "" {
			t.Errorf("%s: incomplete entry", e.Code)
		}
		for _, a := range e.NextActions {
			if a.Command == "" || a.Why == "" {
				t.Errorf("%s: empty next action", e.Code)
			}
		}
		if e.Category.ExitCode() == ExitOK {
			t.Errorf("%s: category maps to exit 0", e.Code)
		}
		// The documented example must resolve back to its own entry first.
		if e.Code != CodeUnknownError {
			m := Match(e.Example)
			if len(m) == 0 || m[0].Entry.Code != e.Code {
				first := "none"
				if len(m) > 0 {
					first = m[0].Entry.Code
				}
				t.Errorf("%s: example text matches %s first", e.Code, first)
			}
		}
	}
	// Every Code* constant referenced anywhere must exist.
	for _, c := range []string{CodeUsageError, CodePlayWrongSigningKey, CodeIOSSPMNoProfiles, CodeUnknownError} {
		if Lookup(c) == nil {
			t.Errorf("missing %s", c)
		}
	}
}

func TestWrongSigningKeyExtractsBothFingerprints(t *testing.T) {
	e := Classify(gerr(400, "The Android App Bundle was signed with the wrong key. Found: SHA1: 9F:2A:11:5C:7D:3E:90:B4:61:0A:CC:18:E2:47:5B:D3:8A:F0:2C:6E, expected: SHA1: 4B:E1:70:93:AA:0D:C5:3F:82:19:6C:D7:E8:55:21:B0:9A:3D:F4:0C.", "badRequest"), "google", nil)
	if e.Code != CodePlayWrongSigningKey || e.Upstream == nil {
		t.Fatalf("%+v", e)
	}
	f := e.Upstream.Fields
	if f["found_sha1"] != "9F:2A:11:5C:7D:3E:90:B4:61:0A:CC:18:E2:47:5B:D3:8A:F0:2C:6E" || f["expected_sha1"] != "4B:E1:70:93:AA:0D:C5:3F:82:19:6C:D7:E8:55:21:B0:9A:3D:F4:0C" {
		t.Fatalf("fields %v", f)
	}
	if !strings.Contains(e.Upstream.Detail, "expected SHA1 4B:E1") || e.Upstream.HTTPStatus != 400 || e.Upstream.Store != "google" {
		t.Fatalf("upstream %+v", e.Upstream)
	}
	if !strings.Contains(e.Hint, "4B:E1:70") || !strings.Contains(e.NextActions[0].Why, "4B:E1:70") {
		t.Fatalf("hint not specialised: %q %q", e.Hint, e.NextActions[0].Why)
	}
	if e.Retryable {
		t.Fatal("wrong key is not retryable")
	}
}

func TestMatchReturnsBestFirstAndAlternatives(t *testing.T) {
	m := Match("googleapi: Error 403: Version code 5 has already been used., forbidden")
	if len(m) == 0 || m[0].Entry.Code != CodePlayVersionCodeUsed || m[0].Fields["version_code"] != "5" {
		t.Fatalf("%+v", m)
	}
	if len(Match("zzz nothing here")) != 0 {
		t.Fatal("expected no match")
	}
}

func TestTypedErrorsPassThroughClassify(t *testing.T) {
	typed := Newf(CodeUnknownApp, "unknown app %q", "x")
	wrapped := fmt.Errorf("outer: %w", typed)
	got := Classify(wrapped, "", map[string]string{"app": "x"})
	if got.Code != CodeUnknownApp || got.ExitCode != ExitNotFound {
		t.Fatalf("%+v", got)
	}
	if CodeOf(wrapped) != CodeUnknownApp {
		t.Fatal("CodeOf")
	}
}

func TestExitCodeMapping(t *testing.T) {
	want := map[Category]int{CatUsage: 2, CatNotFound: 3, CatAuth: 4, CatPermission: 4, CatPrecondition: 5, CatConflict: 5, CatValidation: 5, CatEnvironment: 5,
		CatRateLimit: 6, CatTimeout: 6, CatNetwork: 6, CatUpstream: 6, CatPartial: 7, CatInternal: 1}
	for c, n := range want {
		if c.ExitCode() != n {
			t.Errorf("%s -> %d, want %d", c, c.ExitCode(), n)
		}
	}
	if len(ExitCodes()) != 8 {
		t.Fatal("exit code table")
	}
}

func TestRetryableMatchesTransientCategories(t *testing.T) {
	for _, e := range Catalog() {
		transient := e.Category == CatRateLimit || e.Category == CatTimeout || e.Category == CatNetwork || e.Category == CatUpstream
		if transient && e.Code != CodeServerError && e.Code != CodeUpstreamRejected && !e.Retryable {
			t.Errorf("%s is transient but not retryable", e.Code)
		}
	}
}

func TestMessageIsRedacted(t *testing.T) {
	e := Classify(errors.New("upstream said token=abc123supersecretvalue and Bearer eyJhbGciOiJFUzI1NiJ9.eyJpc3MiOiJ4In0.c2lnbmF0dXJl"), "", nil)
	if strings.Contains(e.Message, "abc123supersecretvalue") || strings.Contains(e.Message, "eyJhbGci") {
		t.Fatalf("secret leaked: %s", e.Message)
	}
}
