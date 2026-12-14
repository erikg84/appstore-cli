package cmd

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/dallaslabs/appctl/core/altool"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/spf13/cobra"
	"google.golang.org/api/androidpublisher/v3"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/encoding/protowire"
)

// TestMain keeps the publish journal of every test run out of the real home.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "appctl-test-home")
	if err != nil {
		panic(err)
	}
	os.Setenv("APPCTL_HOME", dir)
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// newTestRoot builds a command tree with the real global flags and error plumbing.
func newTestRoot(cmds ...*cobra.Command) *cobra.Command {
	root := &cobra.Command{Use: "appctl"}
	configureRoot(root)
	root.AddCommand(cmds...)
	return root
}

// runRoot executes a fresh command tree and returns what it printed on stdout
// and the error the command returned (nil on success).
func runRoot(t *testing.T, args ...string) (string, error) {
	t.Helper()
	out, _, _, err := runRootFull(t, newTestRoot(newUploadCmd(), newPromoteCmd(), newRolloutCmd(), newSubmitCmd(), newReleaseCmd(), newBuildsCmd()), args...)
	return out, err
}

// runRootFull runs root and returns stdout, stderr, the exit code and the raw error.
func runRootFull(t *testing.T, root *cobra.Command, args ...string) (string, string, int, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	old := os.Stdout
	r, w, _ := os.Pipe()
	os.Stdout = w
	var table bytes.Buffer
	done := make(chan struct{})
	go func() { io.Copy(&table, r); close(done) }()
	code, err := executeErr(root, args, &stdout, &stderr)
	w.Close()
	os.Stdout = old
	<-done
	// Table output (printed straight to os.Stdout) precedes nothing else in JSON mode.
	return table.String() + stdout.String(), stderr.String(), code, err
}

type recorder struct {
	mu    sync.Mutex
	calls []string
}

func (r *recorder) add(req *http.Request) {
	r.mu.Lock()
	r.calls = append(r.calls, req.Method+" "+req.URL.Path)
	r.mu.Unlock()
}

func (r *recorder) mutations() []string {
	var out []string
	for _, c := range r.calls {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}

func (r *recorder) has(prefix string) bool {
	for _, c := range r.calls {
		if strings.HasPrefix(c, prefix) || strings.HasSuffix(c, prefix) {
			return true
		}
	}
	return false
}

func writeTestKey(t *testing.T) string {
	t.Helper()
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	der, _ := x509.MarshalPKCS8PrivateKey(key)
	path := filepath.Join(t.TempDir(), "AuthKey_TEST.p8")
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// useASC points newASCClient at an httptest server answering routes by "METHOD path".
func useASC(t *testing.T, routes map[string]string) *recorder {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		body, ok := routes[r.Method+" "+r.URL.Path]
		if !ok {
			t.Errorf("unexpected ASC request %s %s", r.Method, r.URL.Path)
			http.Error(w, `{"errors":[{"detail":"unexpected"}]}`, 404)
			return
		}
		if body == "404" {
			w.WriteHeader(404)
			io.WriteString(w, `{"errors":[{"status":"404","code":"NOT_FOUND","detail":"The specified resource does not exist"}]}`)
			return
		}
		if body == "" {
			w.WriteHeader(204)
			return
		}
		w.WriteHeader(200)
		io.WriteString(w, body)
	}))
	t.Cleanup(srv.Close)
	key := writeTestKey(t)
	old := newASCClient
	newASCClient = func() *asc.Client { return asc.NewClientWithBaseURL("KID", "ISS", key, srv.URL) }
	t.Cleanup(func() { newASCClient = old })
	return rec
}

// testPlayBundles is what the fake Play answers to bundles.list.
var testPlayBundles = `{}`

// usePlay points newPlayClient at an httptest androidpublisher.
func usePlay(t *testing.T, tracks, trackGet string) *recorder {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case r.Method == "POST" && strings.HasSuffix(p, "/edits"):
			io.WriteString(w, `{"id":"edit1"}`)
		case r.Method == "POST" && strings.HasSuffix(p, "/bundles"):
			io.WriteString(w, `{"versionCode":314}`)
		case strings.HasSuffix(p, ":reply") && r.Method == "POST":
			io.WriteString(w, `{"result":{"replyText":"Fixed in 2.1"}}`)
		case r.Method == "GET" && strings.HasSuffix(p, "/reviews"):
			io.WriteString(w, `{"reviews":[{"reviewId":"gp1","authorName":"z","comments":[{"userComment":{"starRating":1,"text":"bad"}}]}]}`)
		case r.Method == "GET" && strings.Contains(p, "/reviews/"):
			io.WriteString(w, `{"reviewId":"gp1","authorName":"z","comments":[{"userComment":{"starRating":1,"text":"bad"}}]}`)
		case r.Method == "GET" && strings.HasSuffix(p, "/bundles"):
			io.WriteString(w, testPlayBundles)
		case r.Method == "GET" && strings.HasSuffix(p, "/edits/edit1/tracks"):
			io.WriteString(w, tracks)
		case r.Method == "GET" && strings.Contains(p, "/tracks/"):
			if trackGet == "" {
				w.WriteHeader(404)
				io.WriteString(w, `{"error":{"code":404,"message":"none"}}`)
				return
			}
			io.WriteString(w, trackGet)
		case r.Method == "PUT":
			io.WriteString(w, `{}`)
		case strings.HasSuffix(p, ":validate"), strings.HasSuffix(p, ":commit"):
			io.WriteString(w, `{"id":"edit1"}`)
		case r.Method == "DELETE":
			w.WriteHeader(204)
		default:
			t.Errorf("unexpected Play request %s %s", r.Method, p)
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	svc, err := androidpublisher.NewService(context.Background(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	old := newPlayClient
	newPlayClient = func() (*play.Client, error) { return play.NewClientForService(svc), nil }
	t.Cleanup(func() { newPlayClient = old })
	return rec
}

func forbidPlay(t *testing.T) {
	old := newPlayClient
	newPlayClient = func() (*play.Client, error) {
		t.Error("no Play client may be created in this mode")
		return nil, errors.New("forbidden")
	}
	t.Cleanup(func() { newPlayClient = old })
}

func writeTestAAB(t *testing.T, pkg string) string {
	t.Helper()
	return writeAAB(t, pkg, "314", nil)
}

// writeAAB writes a bundle with the given manifest values plus extra zip entries.
func writeAAB(t *testing.T, pkg, versionCode string, extra map[string][]byte) string {
	t.Helper()
	attr := func(ns, name, value string) []byte {
		var a []byte
		if ns != "" {
			a = protowire.AppendTag(a, 1, protowire.BytesType)
			a = protowire.AppendString(a, ns)
		}
		a = protowire.AppendTag(a, 2, protowire.BytesType)
		a = protowire.AppendString(a, name)
		a = protowire.AppendTag(a, 3, protowire.BytesType)
		return protowire.AppendString(a, value)
	}
	var el []byte
	el = protowire.AppendTag(el, 3, protowire.BytesType)
	el = protowire.AppendString(el, "manifest")
	for _, a := range [][]byte{attr("", "package", pkg), attr("ns", "versionCode", versionCode), attr("ns", "versionName", "3.1.4")} {
		el = protowire.AppendTag(el, 4, protowire.BytesType)
		el = protowire.AppendBytes(el, a)
	}
	node := protowire.AppendTag(nil, 1, protowire.BytesType)
	node = protowire.AppendBytes(node, el)
	path := filepath.Join(t.TempDir(), "app.aab")
	f, _ := os.Create(path)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("base/manifest/AndroidManifest.xml")
	w.Write(node)
	for name, data := range extra {
		ew, _ := zw.Create(name)
		ew.Write(data)
	}
	zw.Close()
	f.Close()
	return path
}

func writeTestIPA(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "App.ipa")
	f, _ := os.Create(path)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("Payload/App.app/Info.plist")
	w.Write([]byte("plist"))
	zw.Close()
	f.Close()
	return path
}

func decodeOutput(t *testing.T, out string) releaseOutput {
	t.Helper()
	var env struct {
		Verdict string        `json:"verdict"`
		Result  releaseOutput `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("not json: %v\n%s", err, out)
	}
	return env.Result
}

func TestUploadGoogleDryRunTouchesNoNetwork(t *testing.T) {
	forbidPlay(t)
	aab := writeTestAAB(t, "com.dallaslabs.venus")
	out, err := runRoot(t, "upload", "--app", "venus", "--file", aab, "--track", "production", "--notes", "Fixes", "--dry-run", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	res := decodeOutput(t, out)
	if res.Mode != "dry-run" || res.Store != "google" || !strings.Contains(res.Summary, "versionCode 314") || !strings.Contains(res.Summary, "draft") {
		t.Fatalf("unexpected result %#v", res)
	}
}

func TestUploadGoogleRejectsWrongPackageAndMissingApp(t *testing.T) {
	forbidPlay(t)
	aab := writeTestAAB(t, "org.someone.else")
	if _, err := runRoot(t, "upload", "--app", "venus", "--file", aab, "--dry-run"); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("package mismatch: %v", err)
	}
	if _, err := runRoot(t, "upload", "--file", aab, "--dry-run"); err == nil || !strings.Contains(err.Error(), "--app is required") {
		t.Fatalf("missing app: %v", err)
	}
	if _, err := runRoot(t, "upload", "--app", "venus", "--file", aab, "--notes", "a", "--notes-file", "b", "--dry-run"); err == nil || !strings.Contains(err.Error(), "not both") {
		t.Fatalf("notes conflict: %v", err)
	}
}

func TestUploadGoogleCommitsOnlyWithYes(t *testing.T) {
	aab := writeTestAAB(t, "com.dallaslabs.venus")
	rec := usePlay(t, `{}`, "")
	out, err := runRoot(t, "upload", "--app", "venus", "--file", aab, "--track", "internal", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "not-committed" {
		t.Fatalf("mode %q", res.Mode)
	}
	if rec.has(":commit") || !rec.has("DELETE ") {
		t.Fatalf("without --yes nothing may be committed and the edit must be deleted: %v", rec.calls)
	}

	rec = usePlay(t, `{}`, "")
	out, err = runRoot(t, "upload", "--app", "venus", "--file", aab, "--track", "internal", "--yes", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "committed" {
		t.Fatalf("mode %q", res.Mode)
	}
	if !rec.has(":commit") {
		t.Fatalf("--yes must commit: %v", rec.calls)
	}
}

func appleEnv(t *testing.T) *[][]string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Log("altool GOOS is forced to darwin by the test hook")
	}
	t.Setenv("ASC_KEY_ID", "KID123")
	t.Setenv("ASC_ISSUER_ID", "issuer-uuid")
	t.Setenv("ASC_KEY_FILE", writeTestKey(t))
	var calls [][]string
	old := tuneAltool
	tuneAltool = func(o *altool.Options) {
		o.GOOS = "darwin"
		o.Runner = func(ctx context.Context, name string, args ...string) (string, string, error) {
			calls = append(calls, append([]string{name}, args...))
			if len(args) > 1 && args[1] == "--help" {
				return "--api-key <string>\n--api-issuer <id>\n--p8-file-path <filepath>", "", nil
			}
			return "No errors uploading.", "", nil
		}
	}
	t.Cleanup(func() { tuneAltool = old })
	return &calls
}

func uploads(calls [][]string) int {
	n := 0
	for _, c := range calls {
		if strings.Contains(strings.Join(c, " "), "--upload-app") {
			n++
		}
	}
	return n
}

func TestUploadAppleOnlyDeliversWithYes(t *testing.T) {
	calls := appleEnv(t)
	ipa := writeTestIPA(t)
	out, err := runRoot(t, "upload", "--store", "apple", "--file", ipa, "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	res := decodeOutput(t, out)
	if res.Mode != "dry-run" || strings.Contains(out, "KID123") || strings.Contains(out, "issuer-uuid") {
		t.Fatalf("plan must be a redacted dry run: %s", out)
	}
	if uploads(*calls) != 0 {
		t.Fatalf("no upload without --yes: %v", *calls)
	}
	out, err = runRoot(t, "upload", "--file", ipa, "--yes", "-o", "json") // store inferred from .ipa
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "uploaded" {
		t.Fatalf("mode %q", res.Mode)
	}
	if uploads(*calls) != 1 {
		t.Fatalf("exactly one upload expected: %v", *calls)
	}
}

func TestUploadAppleValidateOnlyRunsWithoutYes(t *testing.T) {
	calls := appleEnv(t)
	out, err := runRoot(t, "upload", "--store", "apple", "--file", writeTestIPA(t), "--validate-only", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "validated" {
		t.Fatalf("mode %q", res.Mode)
	}
	last := strings.Join((*calls)[len(*calls)-1], " ")
	if !strings.Contains(last, "--validate-app") || uploads(*calls) != 0 {
		t.Fatalf("expected validate only: %v", *calls)
	}
}

func TestPromoteAndRolloutRefuseAppleAndBadFlags(t *testing.T) {
	forbidPlay(t)
	if _, err := runRoot(t, "promote", "--app", "venus", "--from", "internal", "--to", "alpha", "--store", "apple"); err == nil || !strings.Contains(err.Error(), "Google Play") {
		t.Errorf("promote apple: %v", err)
	}
	if _, err := runRoot(t, "rollout", "set", "--app", "venus", "--store", "apple", "--percentage", "10"); err == nil || !strings.Contains(err.Error(), "Google Play") {
		t.Errorf("rollout apple: %v", err)
	}
	if _, err := runRoot(t, "rollout", "set", "--app", "venus"); err == nil || !strings.Contains(err.Error(), "--percentage is required") {
		t.Errorf("percentage required: %v", err)
	}
	if _, err := runRoot(t, "rollout", "set", "--app", "venus", "--percentage", "150"); err == nil || !strings.Contains(err.Error(), "out of range") {
		t.Errorf("percentage range: %v", err)
	}
	if _, err := runRoot(t, "promote", "--app", "venus", "--from", "internal"); err == nil {
		t.Error("promote needs --to")
	}
}

func TestRolloutAndPromoteCommitOnlyWithYes(t *testing.T) {
	track := `{"track":"production","releases":[{"name":"3.1.4","status":"inProgress","userFraction":0.1,"versionCodes":["42"]}]}`
	rec := usePlay(t, "", track)
	out, err := runRoot(t, "rollout", "set", "--app", "venus", "--percentage", "25", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "not-committed" || !strings.Contains(res.Summary, "25.0%") {
		t.Fatalf("result %#v", res)
	}
	if rec.has(":commit") || !rec.has("DELETE ") {
		t.Fatalf("no commit without --yes: %v", rec.calls)
	}
	rec = usePlay(t, "", track)
	out, err = runRoot(t, "rollout", "halt", "--app", "venus", "--yes", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "committed" || !strings.Contains(res.Summary, "halted") || !rec.has(":commit") {
		t.Fatalf("result %#v calls %v", res, rec.calls)
	}
	rec = usePlay(t, "", track)
	out, err = runRoot(t, "rollout", "complete", "--app", "venus", "--dry-run", "--yes", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "dry-run" || rec.has(":commit") {
		t.Fatalf("--dry-run must win over --yes: %#v %v", res, rec.calls)
	}
	rec = usePlay(t, "", `{"track":"internal","releases":[{"name":"3.1.4","status":"completed","versionCodes":["42"]}]}`)
	out, err = runRoot(t, "promote", "--app", "venus", "--from", "internal", "--to", "beta", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "not-committed" || rec.has(":commit") {
		t.Fatalf("promote result %#v %v", res, rec.calls)
	}
}

func TestSubmitDryRunIsReadOnlyAndYesExecutes(t *testing.T) {
	notes := filepath.Join(t.TempDir(), "notes.txt")
	os.WriteFile(notes, []byte("Bug fixes\n"), 0o600)
	routes := map[string]string{
		"GET /v1/builds": `{"data":[{"type":"builds","id":"b1","attributes":{"version":"17","processingState":"VALID","usesNonExemptEncryption":false},
		  "relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"p1"}}}}],"included":[{"type":"preReleaseVersions","id":"p1","attributes":{"version":"2.4.0"}}]}`,
		"GET /v1/apps/6754580293/appStoreVersions":                 `{"data":[{"type":"appStoreVersions","id":"v1","attributes":{"platform":"IOS","versionString":"2.4.0","appStoreState":"PREPARE_FOR_SUBMISSION"}}]}`,
		"GET /v1/appStoreVersions/v1/appStoreVersionLocalizations": `{"data":[]}`,
		"GET /v1/appStoreVersions/v1/build":                        `{"data":null}`,
		"GET /v1/reviewSubmissions":                                `{"data":[]}`,
		"POST /v1/appStoreVersionLocalizations":                    `{}`,
		"PATCH /v1/appStoreVersions/v1/relationships/build":        "",
		"POST /v1/reviewSubmissions":                               `{"data":{"type":"reviewSubmissions","id":"r1"}}`,
		"POST /v1/reviewSubmissionItems":                           `{}`,
		"PATCH /v1/reviewSubmissions/r1":                           `{}`,
		"GET /v1/reviewSubmissions/r1":                             `{"data":{"type":"reviewSubmissions","id":"r1","attributes":{"state":"WAITING_FOR_REVIEW"}}}`,
	}
	rec := useASC(t, routes)
	out, err := runRoot(t, "submit", "venus", "--version", "2.4.0", "--build", "17", "--whats-new-file", notes, "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "dry-run" {
		t.Fatalf("mode %q", res.Mode)
	}
	if m := rec.mutations(); len(m) != 0 {
		t.Fatalf("dry run mutated: %v", m)
	}
	rec = useASC(t, routes)
	out, err = runRoot(t, "submit", "venus", "--version", "2.4.0", "--build", "17", "--whats-new-file", notes, "--yes", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if res := decodeOutput(t, out); res.Mode != "submitted" {
		t.Fatalf("mode %q", res.Mode)
	}
	want := []string{"POST /v1/appStoreVersionLocalizations", "PATCH /v1/appStoreVersions/v1/relationships/build", "POST /v1/reviewSubmissions", "POST /v1/reviewSubmissionItems", "PATCH /v1/reviewSubmissions/r1"}
	if got := rec.mutations(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("mutations\n got %v\nwant %v", got, want)
	}
}

func TestSubmitInputValidation(t *testing.T) {
	useASC(t, map[string]string{})
	if _, err := runRoot(t, "submit", "venus", "--build", "17", "--whats-new", "x"); err == nil || !strings.Contains(err.Error(), "--version") {
		t.Errorf("version required: %v", err)
	}
	if _, err := runRoot(t, "submit", "venus", "--version", "2.4.0", "--build", "17"); err == nil || !strings.Contains(err.Error(), "--whats-new") {
		t.Errorf("whats-new required: %v", err)
	}
	if _, err := runRoot(t, "submit", "task-helper", "--version", "2.4.0", "--build", "17", "--whats-new", "x"); err == nil || !strings.Contains(err.Error(), "App Store Connect ID") {
		t.Errorf("android-only app: %v", err)
	}
	if _, err := runRoot(t, "submit", "venus", "--version", "2.4.0", "--build", "17", "--whats-new", strings.Repeat("x", 4001)); err == nil || !strings.Contains(err.Error(), "4000") {
		t.Errorf("long whats-new: %v", err)
	}
}

func TestBuildsWaitReturnsWhenValid(t *testing.T) {
	useASC(t, map[string]string{"GET /v1/builds": `{"data":[{"type":"builds","id":"b1","attributes":{"version":"17","processingState":"VALID"},
	  "relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"p1"}}}}],"included":[{"type":"preReleaseVersions","id":"p1","attributes":{"version":"2.4.0"}}]}`})
	out, err := runRoot(t, "builds", "wait", "venus", "--version", "2.4.0", "--build", "17", "--timeout", "5s", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, `"processingState": "VALID"`) {
		t.Fatalf("output %s", out)
	}
	if _, err := runRoot(t, "builds", "wait", "venus", "--version", "2.4.0"); err == nil || !strings.Contains(err.Error(), "--build") {
		t.Errorf("build required: %v", err)
	}
}

func TestReleaseStatusShowsLivePendingAndRollout(t *testing.T) {
	useASC(t, map[string]string{
		"GET /v1/apps/6754580293/appStoreVersions": `{"data":[
		  {"type":"appStoreVersions","id":"v2","attributes":{"platform":"IOS","versionString":"2.0.0","appStoreState":"WAITING_FOR_REVIEW"}},
		  {"type":"appStoreVersions","id":"v1","attributes":{"platform":"IOS","versionString":"1.0.0","appStoreState":"READY_FOR_SALE"}},
		  {"type":"appStoreVersions","id":"v0","attributes":{"platform":"IOS","versionString":"0.9.0","appStoreState":"REPLACED_WITH_NEW_VERSION"}}]}`,
		"GET /v1/appStoreVersions/v2/build": `{"data":{"type":"builds","id":"b2","attributes":{"version":"17","processingState":"VALID"}}}`,
	})
	usePlay(t, `{"tracks":[{"track":"production","releases":[{"name":"2.0.0","status":"inProgress","userFraction":0.2,"versionCodes":["20"]}]},
	  {"track":"internal","releases":[{"name":"2.1.0","status":"completed","versionCodes":["21"]}]}]}`, "")
	out, err := runRoot(t, "release", "status", "venus", "-o", "json")
	if err != nil {
		t.Fatal(err)
	}
	var env struct {
		Result []ReleaseRow `json:"result"`
	}
	if err := json.Unmarshal([]byte(out), &env); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	find := func(store, kind string) *ReleaseRow {
		for i, r := range env.Result {
			if r.Store == store && r.Kind == kind {
				return &env.Result[i]
			}
		}
		return nil
	}
	if r := find("app-store", "live"); r == nil || r.Version != "1.0.0" {
		t.Errorf("apple live: %#v", env.Result)
	}
	if r := find("app-store", "pending"); r == nil || r.Version != "2.0.0" || r.Build != "17" || r.State != "WAITING_FOR_REVIEW" {
		t.Errorf("apple pending: %#v", env.Result)
	}
	if r := find("google-play", "live"); r == nil || r.Track != "production" || r.State != "inProgress" || r.Rollout != "20.0%" {
		t.Errorf("play live: %#v", env.Result)
	}
	if r := find("google-play", "track"); r == nil || r.Track != "internal" {
		t.Errorf("play internal: %#v", env.Result)
	}
	for _, r := range env.Result {
		if r.Version == "0.9.0" {
			t.Errorf("retired version must be hidden: %#v", r)
		}
	}
}

// useFailingPlay points newPlayClient at a server that answers every call with its fixed error.
func useFailingPlay(t *testing.T, srv *httptest.Server) {
	t.Helper()
	svc, err := androidpublisher.NewService(context.Background(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	old := newPlayClient
	newPlayClient = func() (*play.Client, error) { return play.NewClientForService(svc), nil }
	t.Cleanup(func() { newPlayClient = old })
}
