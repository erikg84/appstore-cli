package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/spf13/cobra"
	"google.golang.org/api/googleapi"
)

var update = flag.Bool("update", false, "rewrite golden files")

// ── helpers ──────────────────────────────────────────────────────────────

// synthetic returns a root with a "boom" command that runs fn, plus the
// release commands, so envelope behaviour can be tested with chosen errors.
func synthetic(fn func(cmd *cobra.Command, args []string) error) *cobra.Command {
	boom := &cobra.Command{Use: "boom", Args: cobra.NoArgs, RunE: fn}
	return newTestRoot(boom)
}

// normalize replaces the volatile meta fields so output can be compared to a golden file.
func normalize(t *testing.T, raw string) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("not JSON: %v\n%s", err, raw)
	}
	meta, _ := m["meta"].(map[string]any)
	for k, v := range map[string]any{"run_id": "RUN_ID", "started_at": "STARTED_AT", "duration_ms": 0, "host": "HOST", "appctl_version": "VERSION"} {
		if _, ok := meta[k]; ok {
			meta[k] = v
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(m)
	return buf.String()
}

func golden(t *testing.T, name, raw string) {
	t.Helper()
	got := normalize(t, raw)
	path := filepath.Join("testdata", name+".golden.json")
	if *update {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("missing golden %s (run with -update): %v", path, err)
	}
	if string(want) != got {
		t.Fatalf("golden %s differs.\n--- want\n%s\n--- got\n%s", name, want, got)
	}
}

// onlyOneJSONObject asserts stdout holds exactly one JSON object and returns it.
func onlyOneJSONObject(t *testing.T, out string) map[string]any {
	t.Helper()
	dec := json.NewDecoder(strings.NewReader(out))
	var m map[string]any
	if err := dec.Decode(&m); err != nil {
		t.Fatalf("stdout is not a JSON object: %v\n%s", err, out)
	}
	if dec.More() {
		t.Fatalf("stdout holds more than one JSON value:\n%s", out)
	}
	return m
}

func errorOf(t *testing.T, env map[string]any) map[string]any {
	t.Helper()
	e, ok := env["error"].(map[string]any)
	if !ok {
		t.Fatalf("no error object: %v", env)
	}
	return e
}

func readJournal(t *testing.T) []journal.Record {
	t.Helper()
	res, err := journal.Query(journal.Filter{})
	if err != nil {
		t.Fatal(err)
	}
	return res.Records // newest first
}

func freshJournal(t *testing.T) {
	t.Helper()
	t.Setenv("APPCTL_HOME", filepath.Join(t.TempDir(), "state"))
}

// ── envelope shape (golden) ──────────────────────────────────────────────

func TestEnvelopeGoldenUploadDryRun(t *testing.T) {
	freshJournal(t)
	forbidPlay(t)
	aab := writeTestAAB(t, "com.dallaslabs.venus")
	out, _, code, err := runRootFull(t, newTestRoot(newUploadCmd()), "upload", "--app", "venus", "--file", aab, "--track", "production", "--notes", "Fixes", "--dry-run", "-o", "json")
	if err != nil || code != 0 {
		t.Fatalf("%v %d", err, code)
	}
	env := onlyOneJSONObject(t, out)
	if env["schema_version"] != "2" || env["verdict"] != "pass" || env["command"] != "upload" || env["mode"] != "dry-run" {
		t.Fatalf("%v", env)
	}
	golden(t, "upload_dry_run", out)
}

func TestEnvelopeGoldenUnknownApp(t *testing.T) {
	out, _, code, _ := runRootFull(t, newTestRoot(newVersionsCmd()), "versions", "nope", "-o", "json")
	if code != 3 {
		t.Fatalf("exit %d", code)
	}
	golden(t, "error_unknown_app", out)
}

func TestEnvelopeGoldenUsageError(t *testing.T) {
	freshJournal(t)
	out, _, code, _ := runRootFull(t, newTestRoot(newUploadCmd()), "upload", "-o", "json")
	if code != 2 {
		t.Fatalf("exit %d", code)
	}
	golden(t, "error_usage_missing_file", out)
}

func TestEnvelopeGoldenWrongSigningKeyUpstream(t *testing.T) {
	root := synthetic(func(*cobra.Command, []string) error {
		setStore("google")
		setApp("venus")
		return fmt.Errorf("edits.validate: %w", &googleapi.Error{Code: 400, Message: "The Android App Bundle was signed with the wrong key. Found: SHA1: 9F:2A:11:5C:7D:3E:90:B4:61:0A:CC:18:E2:47:5B:D3:8A:F0:2C:6E, expected: SHA1: 4B:E1:70:93:AA:0D:C5:3F:82:19:6C:D7:E8:55:21:B0:9A:3D:F4:0C.",
			Errors: []googleapi.ErrorItem{{Reason: "badRequest"}}})
	})
	out, _, code, _ := runRootFull(t, root, "boom", "-o", "json")
	if code != 5 {
		t.Fatalf("exit %d", code)
	}
	golden(t, "error_play_wrong_signing_key", out)
	e := errorOf(t, onlyOneJSONObject(t, out))
	up := e["upstream"].(map[string]any)
	if up["store"] != "google" || up["http_status"].(float64) != 400 || !strings.Contains(up["detail"].(string), "expected SHA1 4B:E1") {
		t.Fatalf("upstream %v", up)
	}
}

func TestEnvelopeGoldenPartial(t *testing.T) {
	root := synthetic(func(*cobra.Command, []string) error {
		rowOK()
		rowFailed(&asc.APIError{Method: "GET", Path: "/v1/apps/1/appStoreVersions", Status: 401, Codes: []string{"NOT_AUTHORIZED"}, Details: []string{"Authentication credentials are missing or invalid."}}, "apple", "venus")
		return render([]string{"row"}, func() {})
	})
	out, _, code, _ := runRootFull(t, root, "boom", "-o", "json")
	if code != 7 {
		t.Fatalf("exit %d", code)
	}
	env := onlyOneJSONObject(t, out)
	if env["verdict"] != "warn" || env["error"] != nil {
		t.Fatalf("%v", env)
	}
	golden(t, "partial_success", out)
}

func TestEnvelopeGoldenStrictNeedsYes(t *testing.T) {
	root := synthetic(func(*cobra.Command, []string) error {
		markNeedsYes(false, false)
		setMode("dry-run")
		return render(map[string]string{"summary": "would do it"}, func() {})
	})
	out, _, code, _ := runRootFull(t, root, "boom", "--strict", "-o", "json")
	if code != 5 {
		t.Fatalf("exit %d", code)
	}
	env := onlyOneJSONObject(t, out)
	if errorOf(t, env)["code"] != "REFUSED_NEEDS_YES" || env["result"] == nil {
		t.Fatalf("%v", env)
	}
	// Without --strict the same dry run is a success.
	_, _, code, _ = runRootFull(t, synthetic(root.Commands()[0].RunE), "boom", "-o", "json")
	if code != 0 {
		t.Fatalf("non-strict exit %d", code)
	}
}

// ── exit codes ───────────────────────────────────────────────────────────

func TestExitCodeContract(t *testing.T) {
	cases := []struct {
		name string
		fn   func(*cobra.Command, []string) error
		want int
		code string
	}{
		{"ok", func(*cobra.Command, []string) error { return render(1, func() {}) }, 0, ""},
		{"generic", func(*cobra.Command, []string) error { return errors.New("kaboom nobody has seen") }, 1, "UNKNOWN_ERROR"},
		{"usage", func(*cobra.Command, []string) error { return apperr.Usage("--x is required") }, 2, "USAGE_ERROR"},
		{"not found", func(*cobra.Command, []string) error { return errors.New(`unknown app "z"`) }, 3, "UNKNOWN_APP"},
		{"auth", func(*cobra.Command, []string) error {
			return &asc.APIError{Method: "GET", Path: "/v1/apps", Status: 401, Codes: []string{"NOT_AUTHORIZED"}}
		}, 4, "ASC_AUTH_401"},
		{"precondition", func(*cobra.Command, []string) error {
			return errors.New("version 2.4.0 is in state IN_REVIEW; submit only works on PREPARE_FOR_SUBMISSION")
		}, 5, "VERSION_NOT_EDITABLE"},
		{"upstream 5xx", func(*cobra.Command, []string) error {
			return &asc.APIError{Method: "GET", Path: "/v1/apps", Status: 503, Raw: "unavailable"}
		}, 6, "UPSTREAM_UNAVAILABLE"},
		{"rate limit", func(*cobra.Command, []string) error {
			return &asc.APIError{Method: "GET", Path: "/v1/builds", Status: 429, Codes: []string{"RATE_LIMIT_EXCEEDED"}}
		}, 6, "ASC_RATE_LIMIT"},
		{"partial", func(*cobra.Command, []string) error {
			rowOK()
			rowFailed(errors.New("x"), "apple", "a")
			return render(1, func() {})
		}, 7, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			out, _, code, _ := runRootFull(t, synthetic(c.fn), "boom", "-o", "json")
			if code != c.want {
				t.Fatalf("exit %d, want %d\n%s", code, c.want, out)
			}
			env := onlyOneJSONObject(t, out)
			if c.code != "" && errorOf(t, env)["code"] != c.code {
				t.Fatalf("code %v, want %s", errorOf(t, env)["code"], c.code)
			}
			if c.want != 0 && c.want != 7 {
				e := errorOf(t, env)
				if int(e["exit_code"].(float64)) != c.want {
					t.Fatalf("error.exit_code %v", e["exit_code"])
				}
				if c.want == 6 && e["retryable"] != true {
					t.Fatal("transient errors must be retryable")
				}
			}
		})
	}
}

func TestUsageErrorsFromCobraAreExitTwoInBothModes(t *testing.T) {
	fresh := func() *cobra.Command { return newTestRoot(newUploadCmd(), newVersionsCmd()) }
	for _, args := range [][]string{{"nope"}, {"upload", "--bogus"}, {"versions"}, {"versions", "a", "b"}, {"upload", "-o", "xml"}} {
		_, stderr, code, _ := runRootFull(t, fresh(), args...)
		if code != 2 || !strings.Contains(stderr, "USAGE_ERROR") {
			t.Errorf("%v: exit %d stderr %q", args, code, stderr)
		}
		if strings.Contains(strings.Join(args, " "), "-o xml") {
			continue
		}
		out, _, code, _ := runRootFull(t, fresh(), append(append([]string{}, args...), "-o", "json")...)
		if code != 2 || errorOf(t, onlyOneJSONObject(t, out))["code"] != "USAGE_ERROR" {
			t.Errorf("%v json: exit %d out %s", args, code, out)
		}
	}
}

// ── human mode ───────────────────────────────────────────────────────────

func TestHumanErrorPrintedOnceOnStderr(t *testing.T) {
	root := synthetic(func(*cobra.Command, []string) error {
		return fmt.Errorf("upload: %w", &googleapi.Error{Code: 403, Message: "Version code 17 has already been used."})
	})
	out, stderr, code, _ := runRootFull(t, root, "boom")
	if code != 5+0 && code != 5 {
		// PLAY_VERSIONCODE_ALREADY_USED is a conflict => exit 5
		t.Fatalf("exit %d", code)
	}
	if strings.TrimSpace(out) != "" {
		t.Fatalf("stdout must stay empty on failure: %q", out)
	}
	if strings.Count(stderr, "Error [") != 1 || strings.Count(stderr, "PLAY_VERSIONCODE_ALREADY_USED") != 1 {
		t.Fatalf("error not printed exactly once:\n%s", stderr)
	}
	for _, want := range []string{"hint:", "next: appctl tracks", "exit code 5"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
}

func TestJSONModeKeepsStderrQuietAndStdoutPure(t *testing.T) {
	root := synthetic(func(*cobra.Command, []string) error { return errors.New("boom boom") })
	out, stderr, _, _ := runRootFull(t, root, "boom", "-o", "json")
	if stderr != "" {
		t.Fatalf("stderr must be empty in json mode: %q", stderr)
	}
	onlyOneJSONObject(t, out)
}

// ── errors command ───────────────────────────────────────────────────────

func TestErrorsCommand(t *testing.T) {
	root := func() *cobra.Command { return newTestRoot(newErrorsCmd()) }
	out, _, code, _ := runRootFull(t, root(), "errors", "-o", "json")
	env := onlyOneJSONObject(t, out)
	list := env["result"].(map[string]any)
	if code != 0 || int(list["count"].(float64)) != len(apperr.Catalog()) {
		t.Fatalf("list: %d %v", code, list["count"])
	}
	out, _, code, _ = runRootFull(t, root(), "errors", "plan_wrong_signing_key", "-o", "json")
	if code != 3 || errorOf(t, onlyOneJSONObject(t, out))["code"] != "ERROR_CODE_NOT_FOUND" {
		t.Fatalf("unknown code: %d %s", code, out)
	}
	out, _, code, _ = runRootFull(t, root(), "errors", "play_wrong_signing_key", "-o", "json")
	entry := onlyOneJSONObject(t, out)["result"].(map[string]any)
	if code != 0 || entry["code"] != "PLAY_WRONG_SIGNING_KEY" || len(entry["fix_steps"].([]any)) == 0 || entry["example_upstream_text"] == "" {
		t.Fatalf("entry: %v", entry)
	}
	text := "googleapi: Error 400: The Android App Bundle was signed with the wrong key. Found: SHA1: 9F:2A:11:5C:7D:3E:90:B4:61:0A:CC:18:E2:47:5B:D3:8A:F0:2C:6E, expected: SHA1: 4B:E1:70:93:AA:0D:C5:3F:82:19:6C:D7:E8:55:21:B0:9A:3D:F4:0C."
	out, _, code, _ = runRootFull(t, root(), "errors", "--match", text, "-o", "json")
	res := onlyOneJSONObject(t, out)["result"].(map[string]any)
	fields := res["fields"].(map[string]any)
	if code != 0 || res["best"].(map[string]any)["code"] != "PLAY_WRONG_SIGNING_KEY" || fields["expected_sha1"] != "4B:E1:70:93:AA:0D:C5:3F:82:19:6C:D7:E8:55:21:B0:9A:3D:F4:0C" {
		t.Fatalf("match: %v", res)
	}
	out, _, code, _ = runRootFull(t, root(), "errors", "--match", "completely novel failure text", "-o", "json")
	env = onlyOneJSONObject(t, out)
	if code != 0 || env["result"].(map[string]any)["best"] != nil || env["verdict"] != "warn" {
		t.Fatalf("no match: %v", env)
	}
	// human table mode prints the long form
	tbl, _, _, _ := runRootFull(t, root(), "errors", "ASC_AGREEMENT_REQUIRED")
	if !strings.Contains(tbl, "How to confirm") || !strings.Contains(tbl, "Account Holder") {
		t.Fatalf("table: %s", tbl)
	}
}

// ── capabilities ─────────────────────────────────────────────────────────

func TestCapabilitiesCoverEveryCommand(t *testing.T) {
	root := newRootCmd()
	res := buildCapabilities(root)
	have := map[string]capCommand{}
	for _, c := range res.Commands {
		have[c.Path] = c
	}
	for _, c := range treeCommands(root) {
		path := pathOf(root, c)
		cc, ok := have[path]
		if !ok {
			t.Errorf("command %q missing from capabilities", path)
			continue
		}
		if c.Runnable() {
			spec, ok := capSpecs[path]
			if !ok {
				t.Errorf("command %q has no capSpec (add it to capabilities_meta.go)", path)
				continue
			}
			if spec.Result != nil && cc.ResultSchema == nil {
				t.Errorf("%q: result schema not generated", path)
			}
			if len(cc.Modes) == 0 {
				t.Errorf("%q: no modes declared", path)
			}
			for _, code := range spec.Errors {
				if apperr.Lookup(code) == nil {
					t.Errorf("%q: related error %s not in catalog", path, code)
				}
			}
			if spec.Mutating && !spec.NeedsYes {
				t.Errorf("%q: mutating commands must need --yes", path)
			}
			if spec.Mutating && !spec.Journal {
				t.Errorf("%q: mutating commands must be journaled", path)
			}
			if spec.Mutating && c.Flags().Lookup("yes") == nil {
				t.Errorf("%q: mutating command without a --yes flag", path)
			}
		}
	}
	for path := range capSpecs {
		if _, ok := have[path]; !ok {
			t.Errorf("capSpec %q refers to a command that does not exist", path)
		}
	}
	if len(res.ExitCodes) != 8 || len(res.ErrorCodes) != len(apperr.Catalog()) {
		t.Errorf("exit codes %d error codes %d", len(res.ExitCodes), len(res.ErrorCodes))
	}
	need := []string{"release-android", "release-ios", "check-live", "troubleshoot-upload", "rejected-app", "wrong-signing-key", "locked-keychain", "rollback-halt-rollout"}
	got := map[string]bool{}
	for _, p := range res.Playbooks {
		got[p.ID] = true
	}
	for _, id := range need {
		if !got[id] {
			t.Errorf("playbook %s missing", id)
		}
	}
}

func TestCapabilitiesDescribeUploadAccurately(t *testing.T) {
	out, _, code, _ := runRootFull(t, newTestRoot(newCapabilitiesCmd(), newUploadCmd()), "capabilities", "--command", "upload", "-o", "json")
	if code != 0 {
		t.Fatal(out)
	}
	cmds := onlyOneJSONObject(t, out)["result"].(map[string]any)["commands"].([]any)
	up := cmds[0].(map[string]any)
	if up["mutating"] != true || up["needs_yes"] != true || up["journaled"] != true || up["read_only"] != false {
		t.Fatalf("%v", up)
	}
	flagsByName := map[string]map[string]any{}
	for _, f := range up["flags"].([]any) {
		fm := f.(map[string]any)
		flagsByName[fm["name"].(string)] = fm
	}
	if flagsByName["track"]["default"] != "internal" || flagsByName["yes"]["type"] != "bool" || flagsByName["timeout"]["type"] != "duration" {
		t.Fatalf("flags %v", flagsByName)
	}
	schema := up["result_schema"].(map[string]any)["properties"].(map[string]any)
	for _, f := range []string{"action", "store", "mode", "summary", "details"} {
		if _, ok := schema[f]; !ok {
			t.Errorf("result schema lacks %s", f)
		}
	}
	// alias
	out, _, code, _ = runRootFull(t, newTestRoot(newCapabilitiesCmd()), "agent-guide", "--playbook", "locked-keychain", "-o", "json")
	pb := onlyOneJSONObject(t, out)["result"].(map[string]any)["playbooks"].([]any)
	if code != 0 || len(pb) != 1 {
		t.Fatalf("alias/playbook filter: %d %s", code, out)
	}
	_, _, code, _ = runRootFull(t, newTestRoot(newCapabilitiesCmd()), "capabilities", "--playbook", "nope", "-o", "json")
	if code != 3 {
		t.Fatalf("unknown playbook exit %d", code)
	}
}

// Playbook commands and catalog next_actions must name real commands and flags.
// assertRealCommand fails unless an "appctl ..." command resolves to a real
// subcommand and uses only flags that exist on it.
func assertRealCommand(t *testing.T, root *cobra.Command, command string) {
	t.Helper()
	fields := strings.Fields(command)
	if len(fields) < 2 || fields[0] != "appctl" {
		return // external tool (keytool, security...) or prose
	}
	var args []string
	for _, f := range fields[1:] {
		args = append(args, strings.Trim(f, `"`))
	}
	sub, rest, err := root.Find(args)
	if err != nil || sub == root {
		t.Errorf("%q does not resolve to a command", command)
		return
	}
	for _, a := range rest {
		if strings.HasPrefix(a, "--") {
			name := strings.SplitN(strings.TrimPrefix(a, "--"), "=", 2)[0]
			if sub.Flags().Lookup(name) == nil && root.PersistentFlags().Lookup(name) == nil {
				t.Errorf("%q uses unknown flag --%s", command, name)
			}
		}
	}
}

func TestPlaybookAndNextActionCommandsAreReal(t *testing.T) {
	root := newRootCmd()
	check := func(where, command string) {
		t.Helper()
		before := t.Failed()
		assertRealCommand(t, root, command)
		if !before && t.Failed() {
			t.Logf("(from %s)", where)
		}
	}
	for _, p := range playbooks {
		for _, s := range p.Steps {
			check("playbook "+p.ID, s.Command)
		}
	}
	for _, e := range apperr.Catalog() {
		for _, a := range e.NextActions {
			check("catalog "+e.Code, a.Command)
		}
	}
}

// ── journal ──────────────────────────────────────────────────────────────

func TestJournalRecordsApplyDryRunAndFailure(t *testing.T) {
	freshJournal(t)
	aab := writeTestAAB(t, "com.dallaslabs.venus")
	usePlay(t, `{}`, "")
	root := func() *cobra.Command { return newTestRoot(newUploadCmd(), newPromoteCmd(), newRolloutCmd()) }

	if _, _, code, _ := runRootFull(t, root(), "upload", "--app", "venus", "--file", aab, "--track", "internal", "--yes", "-o", "json"); code != 0 {
		t.Fatalf("applied upload exit %d", code)
	}
	if _, _, code, _ := runRootFull(t, root(), "upload", "--app", "venus", "--file", aab, "--dry-run", "-o", "json"); code != 0 {
		t.Fatal("dry-run")
	}
	if _, _, code, _ := runRootFull(t, root(), "upload", "--app", "ghost", "--file", aab, "-o", "json"); code != 3 {
		t.Fatalf("unknown app exit %d", code)
	}
	recs := readJournal(t)
	if len(recs) != 3 {
		t.Fatalf("want 3 records, got %d: %+v", len(recs), recs)
	}
	refused, dry, applied := recs[0], recs[1], recs[2]
	if applied.Command != "upload" || applied.Mode != "applied" || applied.Outcome != "ok" || applied.Store != "google" || applied.App != "venus" {
		t.Fatalf("applied %+v", applied)
	}
	if applied.Artifact == nil || applied.Artifact.Name != filepath.Base(aab) || len(applied.Artifact.SHA256) != 64 || applied.Artifact.VersionCode != 314 || applied.Artifact.VersionName != "3.1.4" || applied.Artifact.Package != "com.dallaslabs.venus" || applied.Artifact.Size == 0 {
		t.Fatalf("artifact %+v", applied.Artifact)
	}
	if applied.Upstream == nil || applied.Upstream.PlayEditID != "edit1" || applied.Upstream.Track != "internal" || len(applied.Upstream.VersionCodes) != 1 || applied.Upstream.VersionCodes[0] != 314 {
		t.Fatalf("upstream %+v", applied.Upstream)
	}
	if applied.RunID == "" || applied.Host == "" || applied.OSUser == "" || applied.AppctlVersion == "" || applied.DurationMS < 0 {
		t.Fatalf("meta %+v", applied)
	}
	if dry.Mode != "dry-run" || dry.Outcome != "ok" || dry.StoreCalls != 0 {
		t.Fatalf("dry %+v", dry)
	}
	if refused.Outcome != "refused" || refused.ErrorCode != "UNKNOWN_APP" || refused.Mode == "" {
		t.Fatalf("refused %+v", refused)
	}
	for _, a := range applied.Args {
		if strings.Contains(a, string(filepath.Separator)) {
			t.Errorf("arg %q still carries a path", a)
		}
	}

	// A failing Play call is outcome=failed with the classified code.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(404)
		fmt.Fprint(w, `{"error":{"code":404,"message":"Package not found: com.dallaslabs.venus.","errors":[{"reason":"notFound","message":"Package not found: com.dallaslabs.venus."}]}}`)
	}))
	defer srv.Close()
	useFailingPlay(t, srv)
	_, _, code, _ := runRootFull(t, root(), "rollout", "halt", "--app", "venus", "--yes", "-o", "json")
	if code != 3 {
		t.Fatalf("exit %d", code)
	}
	last := readJournal(t)[0]
	if last.Command != "rollout halt" || last.Outcome != "failed" || last.ErrorCode != "PLAY_PACKAGE_NOT_FOUND_OR_NO_ACCESS" || last.Mode != "applied" {
		t.Fatalf("%+v", last)
	}
}

func TestJournalNeverStoresSecrets(t *testing.T) {
	freshJournal(t)
	forbidPlay(t)
	aab := writeTestAAB(t, "com.dallaslabs.venus")
	secrets := []string{"SUPERSECRETVALUE12345", "hunter2hunter2", "abc123secretTOKEN", "eyJhbGciOiJFUzI1NiJ9.eyJpc3MiOiJ4eHh4eHh4eHgifQ.c2lnbmF0dXJlLXNpZw", "sk_" + "live_51HxxxxxxxxxxxxxxxxxxxxxxxxxxxxXXXX"}
	root := func() *cobra.Command { return newTestRoot(newUploadCmd(), newSubmitCmd()) }
	runs := [][]string{
		{"upload", "--app", "venus", "--file", aab, "--notes", "release token=" + secrets[0] + " password: " + secrets[1], "--dry-run"},
		{"upload", "--app", "password=" + secrets[1], "--file", aab, "--dry-run"},
		{"upload", "--app", "venus", "--file", aab, "--api-token", secrets[2], "--dry-run"},
		{"upload", "--app", "venus", "--file", aab, "--track", "Bearer " + secrets[3], "--dry-run"},
		{"upload", "--app", "venus", "--file", aab, "--bogus-flag=" + secrets[4]},
		{"submit", "venus", "--version", "1", "--build", "1", "--whats-new", "my key " + secrets[4] + " " + secrets[0]},
	}
	for _, args := range runs {
		runRootFull(t, root(), append(args, "-o", "json")...)
	}
	raw, err := os.ReadFile(journal.Path())
	if err != nil {
		t.Fatal(err)
	}
	if n := strings.Count(string(raw), "\n"); n != len(runs) {
		t.Fatalf("expected %d records, got %d\n%s", len(runs), n, raw)
	}
	for _, s := range secrets {
		if strings.Contains(string(raw), s) {
			t.Errorf("secret %q landed in the journal:\n%s", s, raw)
		}
	}
	if strings.Contains(string(raw), filepath.Dir(aab)) {
		t.Errorf("a full path landed in the journal:\n%s", raw)
	}
	st, _ := os.Stat(journal.Path())
	if st.Mode().Perm() != 0o600 {
		t.Errorf("journal mode %v", st.Mode().Perm())
	}
}

func TestJournalWriteFailureOnlyWarns(t *testing.T) {
	blocker := filepath.Join(t.TempDir(), "file")
	os.WriteFile(blocker, []byte("x"), 0o600)
	t.Setenv("APPCTL_HOME", filepath.Join(blocker, "state")) // a directory under a regular file: cannot be created
	forbidPlay(t)
	aab := writeTestAAB(t, "com.dallaslabs.venus")
	out, stderr, code, err := runRootFull(t, newTestRoot(newUploadCmd()), "upload", "--app", "venus", "--file", aab, "--dry-run", "-o", "json")
	if code != 0 || err != nil {
		t.Fatalf("a journal failure must not fail the command: %d %v", code, err)
	}
	env := onlyOneJSONObject(t, out)
	ws := env["warnings"].([]any)
	if len(ws) != 1 || ws[0].(map[string]any)["code"] != "JOURNAL_UNAVAILABLE" || env["verdict"] != "warn" {
		t.Fatalf("%v", env)
	}
	_, stderr, code, _ = runRootFull(t, newTestRoot(newUploadCmd()), "upload", "--app", "venus", "--file", aab, "--dry-run")
	if code != 0 || !strings.Contains(stderr, "warning: could not write the publish journal") {
		t.Fatalf("table mode: %d %q", code, stderr)
	}
}

func TestJournalCommandQueriesAndExports(t *testing.T) {
	freshJournal(t)
	forbidPlay(t)
	aab := writeTestAAB(t, "com.dallaslabs.venus")
	for i := 0; i < 3; i++ {
		runRootFull(t, newTestRoot(newUploadCmd()), "upload", "--app", "venus", "--file", aab, "--dry-run", "-o", "json")
	}
	runRootFull(t, newTestRoot(newUploadCmd()), "upload", "--app", "ghost", "--file", aab, "-o", "json")
	jr := func(args ...string) map[string]any {
		out, _, code, _ := runRootFull(t, newTestRoot(newJournalCmd()), append(args, "-o", "json")...)
		if code != 0 {
			t.Fatalf("%v: exit %d %s", args, code, out)
		}
		return onlyOneJSONObject(t, out)["result"].(map[string]any)
	}
	if got := jr("journal"); int(got["total_matching"].(float64)) != 4 {
		t.Fatalf("all: %v", got["total_matching"])
	}
	if got := jr("journal", "--outcome", "refused"); int(got["total_matching"].(float64)) != 1 {
		t.Fatalf("refused: %v", got["total_matching"])
	}
	if got := jr("journal", "--app", "venus", "--store", "android", "--command", "upload", "--limit", "2"); int(got["total_matching"].(float64)) != 3 || len(got["records"].([]any)) != 2 {
		t.Fatalf("filtered: %v", got)
	}
	if got := jr("journal", "--since", "1h"); int(got["total_matching"].(float64)) != 4 {
		t.Fatalf("since: %v", got["total_matching"])
	}
	_, _, code, _ := runRootFull(t, newTestRoot(newJournalCmd()), "journal", "--since", "garbage", "-o", "json")
	if code != 2 {
		t.Fatalf("bad --since exit %d", code)
	}
	// export: raw JSON lines, oldest first, in table mode
	raw, _, code, _ := runRootFull(t, newTestRoot(newJournalCmd()), "journal", "export")
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if code != 0 || len(lines) != 4 {
		t.Fatalf("export: %d %q", code, raw)
	}
	var first, last journal.Record
	json.Unmarshal([]byte(lines[0]), &first)
	json.Unmarshal([]byte(lines[3]), &last)
	if first.TS > last.TS {
		t.Fatal("export must be oldest first")
	}
	// journal commands themselves are not journaled
	if got := jr("journal"); int(got["total_matching"].(float64)) != 4 {
		t.Fatal("reading the journal must not write to it")
	}
}

// ── diag ─────────────────────────────────────────────────────────────────

func TestDiagReportsRealCheckFailures(t *testing.T) {
	freshJournal(t)
	key := writeTestKey(t)
	t.Setenv("ASC_KEY_FILE", key)
	t.Setenv("PLAY_KEY_FILE", key)
	t.Setenv("ASC_ANALYTICS_KEY_FILE", key)
	t.Setenv("FIREBASE_PROJECT_ID", "proj")
	oldA, oldP := diagASCPing, diagPlayPing
	t.Cleanup(func() { diagASCPing, diagPlayPing = oldA, oldP })

	// all good
	diagASCPing = func() (int, error) { return 1, nil }
	diagPlayPing = func(ctx context.Context, pkg string) error { return nil }
	out, _, code, _ := runRootFull(t, newTestRoot(newDiagCmd()), "diag", "-o", "json")
	res := onlyOneJSONObject(t, out)["result"].(map[string]any)
	checks := map[string]map[string]any{}
	for _, c := range res["checks"].([]any) {
		cm := c.(map[string]any)
		checks[cm["name"].(string)] = cm
	}
	for _, name := range []string{"asc_key", "play_key", "firebase_project", "server", "asc_analytics_key", "asc_api", "play_auth", "play_api", "journal"} {
		if checks[name] == nil {
			t.Errorf("check %s missing", name)
		}
	}
	if code != 0 || checks["asc_api"]["verdict"] != "pass" || checks["asc_api"]["network_call"] != true || checks["server"]["verdict"] != "warn" {
		t.Fatalf("exit %d checks %v", code, checks)
	}

	// ASC rejects the token, Play ok: auth failure => exit 4, check carries the code and the fix
	diagASCPing = func() (int, error) {
		return 0, &asc.APIError{Method: "GET", Path: "/v1/apps", Status: 401, Codes: []string{"NOT_AUTHORIZED"}, Details: []string{"Authentication credentials are missing or invalid."}}
	}
	out, _, code, _ = runRootFull(t, newTestRoot(newDiagCmd()), "diag", "-o", "json")
	env := onlyOneJSONObject(t, out)
	if code != 4 || env["verdict"] != "fail" || errorOf(t, env)["code"] != "DIAG_CHECKS_FAILED" {
		t.Fatalf("exit %d %v", code, env)
	}
	for _, c := range env["result"].(map[string]any)["checks"].([]any) {
		cm := c.(map[string]any)
		if cm["name"] == "asc_api" && (cm["verdict"] != "fail" || cm["error_code"] != "ASC_AUTH_401" || cm["fix"] == "") {
			t.Fatalf("asc_api check %v", cm)
		}
	}

	// Play cannot reach the package: not an auth class => exit 5
	diagASCPing = func() (int, error) { return 1, nil }
	diagPlayPing = func(ctx context.Context, pkg string) error {
		if pkg == "" {
			return nil
		}
		return &googleapi.Error{Code: 404, Message: "Package not found: " + pkg + "."}
	}
	_, _, code, _ = runRootFull(t, newTestRoot(newDiagCmd()), "diag", "--app", "venus", "-o", "json")
	if code != 5 {
		t.Fatalf("exit %d", code)
	}

	// --offline makes no calls
	diagASCPing = func() (int, error) { t.Error("offline must not call ASC"); return 0, nil }
	diagPlayPing = func(ctx context.Context, pkg string) error { t.Error("offline must not call Play"); return nil }
	_, _, code, _ = runRootFull(t, newTestRoot(newDiagCmd()), "diag", "--offline", "-o", "json")
	if code != 0 {
		t.Fatalf("offline exit %d", code)
	}
}

// ── server mode ──────────────────────────────────────────────────────────

func TestServerModeErrorsAreClassified(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		fmt.Fprint(w, `{"error":"upstream exploded"}`)
	}))
	out, _, code, _ := runRootFull(t, newTestRoot(newAppsCmd()), "apps", "--server", srv.URL, "-o", "json")
	e := errorOf(t, onlyOneJSONObject(t, out))
	if code != 6 || e["code"] != "SERVER_ERROR" || e["upstream"].(map[string]any)["http_status"].(float64) != 502 {
		t.Fatalf("%d %v", code, e)
	}
	srv.Close()
	out, _, code, _ = runRootFull(t, newTestRoot(newAppsCmd()), "apps", "--server", srv.URL, "-o", "json")
	e = errorOf(t, onlyOneJSONObject(t, out))
	if code != 6 || e["code"] != "SERVER_UNREACHABLE" || e["retryable"] != true {
		t.Fatalf("%d %v", code, e)
	}
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, `[{"alias":"x","name":"X"}]`) }))
	defer good.Close()
	out, _, code, _ = runRootFull(t, newTestRoot(newAppsCmd()), "apps", "--server", good.URL, "-o", "json")
	if code != 0 || onlyOneJSONObject(t, out)["verdict"] != "pass" {
		t.Fatalf("%d %s", code, out)
	}
	_, _, code, _ = runRootFull(t, newTestRoot(newUploadCmd()), "upload", "--server", good.URL, "--file", "x.aab", "--app", "venus", "-o", "json")
	if code != 2 {
		t.Fatalf("upload with --server exit %d", code)
	}
}

// ── every JSON command answers with one object ───────────────────────────

func TestEveryOfflineCommandEmitsOneEnvelope(t *testing.T) {
	freshJournal(t)
	for _, args := range [][]string{
		{"apps"}, {"cheatsheet"}, {"errors"}, {"errors", "UNKNOWN_APP"}, {"capabilities"}, {"journal"}, {"journal", "export"},
		{"versions", "ghost"}, {"builds", "ghost"}, {"tracks", "ghost"}, {"published", "ghost"}, {"release", "status", "ghost"},
		{"rollout", "set", "--app", "venus"}, {"promote"}, {"submit", "ghost"}, {"builds", "wait", "ghost"}, {"versions", "delete", "ghost", "1"},
		{"reviews", "ghost"}, {"installs", "ghost"}, {"iap", "list", "ghost"}, {"subscriptions", "list", "ghost"}, {"testflight", "groups", "ghost"},
		{"firebase", "metrics", "--app", "ghost"},
	} {
		out, stderr, code, _ := runRootFull(t, newRootCmd(), append(args, "-o", "json")...)
		env := onlyOneJSONObject(t, out)
		if env["schema_version"] != "2" || env["command"] == nil || env["meta"] == nil || env["warnings"] == nil || env["mode"] == nil {
			t.Errorf("%v: incomplete envelope %v", args, env)
		}
		if (code == 0) != (env["verdict"] != "fail") || (env["verdict"] == "fail") != (env["error"] != nil) {
			t.Errorf("%v: exit %d verdict %v error %v", args, code, env["verdict"], env["error"])
		}
		if stderr != "" {
			t.Errorf("%v: stderr must be empty in json mode: %q", args, stderr)
		}
	}
}

// ── misc ─────────────────────────────────────────────────────────────────

func TestRedactArgs(t *testing.T) {
	got := redactArgs([]string{"upload", "--file", "/home/me/x/app.aab", "--notes", "pw=abc", "--api-token", "zzz", "--app=venus", "--key-file=/k/AuthKey_1.p8", "/abs/path/venus"})
	want := []string{"upload", "--file", "app.aab", "--notes", "<text 6 chars>", "--api-token", "<redacted>", "--app=venus", "--key-file=AuthKey_1.p8", "venus"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %q\nwant %q", got, want)
	}
}

func TestVersionsDeleteHasAResult(t *testing.T) {
	freshJournal(t)
	useASC(t, map[string]string{"GET /v1/apps/6754580293/appStoreVersions": `{"data":[{"type":"appStoreVersions","id":"v9","attributes":{"platform":"IOS","versionString":"9.0.0","appStoreState":"PREPARE_FOR_SUBMISSION"}},{"type":"appStoreVersions","id":"v1","attributes":{"platform":"IOS","versionString":"1.0.0","appStoreState":"READY_FOR_SALE"}}]}`})
	root := func() *cobra.Command { return newTestRoot(newVersionsCmd()) }
	out, _, code, _ := runRootFull(t, root(), "versions", "delete", "venus", "9.0.0", "-o", "json")
	env := onlyOneJSONObject(t, out)
	if code != 0 || env["mode"] != "dry-run" || env["result"].(map[string]any)["deleted"] != false {
		t.Fatalf("%d %v", code, env)
	}
	out, _, code, _ = runRootFull(t, root(), "versions", "delete", "venus", "1.0.0", "-o", "json")
	if code != 5 || errorOf(t, onlyOneJSONObject(t, out))["code"] != "VERSION_DELETE_REFUSED_STATE" {
		t.Fatalf("%d %s", code, out)
	}
	if _, _, code, _ = runRootFull(t, root(), "versions", "delete", "venus", "9.0.0", "--strict", "-o", "json"); code != 5 {
		t.Fatalf("strict dry run exit %d", code)
	}
	recs := readJournal(t)
	if len(recs) != 3 || recs[2].Command != "versions delete" || recs[2].Upstream == nil || recs[2].Upstream.ASCVersionID != "v9" {
		t.Fatalf("%+v", recs)
	}
	if bytes.Contains([]byte(recs[1].ErrorMessage), []byte("\n")) {
		t.Fatal("journal error message must be one line")
	}
}

func TestMetaCountsStoreCalls(t *testing.T) {
	freshJournal(t)
	useASC(t, map[string]string{"GET /v1/apps/6754580293/appStoreVersions": `{"data":[]}`})
	out, _, code, _ := runRootFull(t, newTestRoot(newVersionsCmd()), "versions", "venus", "-o", "json")
	meta := onlyOneJSONObject(t, out)["meta"].(map[string]any)
	if code != 0 || meta["store_calls"].(float64) != 1 || meta["run_id"] == "" || meta["started_at"] == "" {
		t.Fatalf("%d %v\n%s", code, meta, out)
	}
}
