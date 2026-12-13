package asc

import (
	"net/http"
	"strings"
	"testing"
)

const validBuild = `{"data":[{"type":"builds","id":"b1","attributes":{"version":"7","processingState":"VALID","usesNonExemptEncryption":null},
 "relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"p1"}}}}],
 "included":[{"type":"preReleaseVersions","id":"p1","attributes":{"version":"2.4.0"}}]}`

func versionsPayload(id, version, state string) string {
	return `{"data":[{"type":"appStoreVersions","id":"` + id + `","attributes":{"platform":"IOS","versionString":"` + version + `","appStoreState":"` + state + `"}}]}`
}

func submitOpts() SubmitOptions {
	return SubmitOptions{AppID: "123", Version: "2.4.0", BuildNumber: "7", WhatsNew: "Fixes", Locales: []string{"en-US"}}
}

func stepActions(plan *SubmitPlan) string {
	var names []string
	for _, s := range plan.Steps {
		names = append(names, s.Action)
	}
	return strings.Join(names, ",")
}

func TestPlanSubmitFreshVersionIsReadOnly(t *testing.T) {
	client, fake := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds":                    reply(200, validBuild),
		"GET /v1/apps/123/appStoreVersions": reply(200, `{"data":[{"type":"appStoreVersions","id":"old","attributes":{"platform":"IOS","versionString":"2.3.0","appStoreState":"READY_FOR_SALE"}}]}`),
		"GET /v1/reviewSubmissions":         reply(200, `{"data":[]}`),
	})
	opts := submitOpts()
	opts.PhasedRelease = true
	opts.ReleaseType = "manual"
	plan, err := client.PlanSubmit(opts)
	if err != nil {
		t.Fatal(err)
	}
	want := "create-version,set-whats-new,attach-build,export-compliance,phased-release,create-review-submission,add-submission-item,submit-for-review"
	if got := stepActions(plan); got != want {
		t.Fatalf("steps\n got %s\nwant %s", got, want)
	}
	if m := fake.mutations(); len(m) != 0 {
		t.Fatalf("planning must be read-only, saw %#v", m)
	}
}

func TestPlanSubmitRefusesNonEditableVersion(t *testing.T) {
	for _, state := range []string{"READY_FOR_SALE", "IN_REVIEW", "WAITING_FOR_REVIEW", "PENDING_DEVELOPER_RELEASE"} {
		client, _ := newFakeClient(t, map[string]func(string) (int, string){
			"GET /v1/builds":                    reply(200, validBuild),
			"GET /v1/apps/123/appStoreVersions": reply(200, versionsPayload("v1", "2.4.0", state)),
		})
		if _, err := client.PlanSubmit(submitOpts()); err == nil || !strings.Contains(err.Error(), state) {
			t.Errorf("state %s: expected refusal naming the state, got %v", state, err)
		}
	}
}

func TestPlanSubmitRefusesUnprocessedBuild(t *testing.T) {
	for _, tc := range []struct{ payload, want string }{
		{strings.Replace(validBuild, `"VALID"`, `"PROCESSING"`, 1), "PROCESSING"},
		{`{"data":[]}`, "not listed"},
		{strings.Replace(validBuild, `"processingState":"VALID"`, `"processingState":"VALID","expired":true`, 1), "expired"},
	} {
		client, _ := newFakeClient(t, map[string]func(string) (int, string){"GET /v1/builds": reply(200, tc.payload)})
		if _, err := client.PlanSubmit(submitOpts()); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("want error containing %q, got %v", tc.want, err)
		}
	}
}

func TestPlanSubmitRefusesWhenSubmissionInFlight(t *testing.T) {
	client, _ := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds":                                           reply(200, validBuild),
		"GET /v1/apps/123/appStoreVersions":                        reply(200, versionsPayload("v1", "2.4.0", "PREPARE_FOR_SUBMISSION")),
		"GET /v1/appStoreVersions/v1":                              reply(200, `{"data":{"type":"appStoreVersions","id":"v1","attributes":{"releaseType":"MANUAL"}}}`),
		"GET /v1/appStoreVersions/v1/appStoreVersionLocalizations": reply(200, `{"data":[]}`),
		"GET /v1/appStoreVersions/v1/build":                        reply(200, `{"data":null}`),
		"GET /v1/reviewSubmissions":                                reply(200, `{"data":[{"type":"reviewSubmissions","id":"r9","attributes":{"state":"IN_REVIEW"}}]}`),
	})
	if _, err := client.PlanSubmit(submitOpts()); err == nil || !strings.Contains(err.Error(), "IN_REVIEW") {
		t.Fatalf("expected in-flight refusal, got %v", err)
	}
}

func TestExecuteSubmitRenamesEditableVersionAndRunsInOrder(t *testing.T) {
	client, fake := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds":                    reply(200, validBuild),
		"GET /v1/apps/123/appStoreVersions": reply(200, versionsPayload("v1", "2.3.5", "PREPARE_FOR_SUBMISSION")),
		"GET /v1/appStoreVersions/v1":       reply(200, `{"data":{"type":"appStoreVersions","id":"v1","attributes":{"releaseType":"AFTER_APPROVAL"}}}`),
		"GET /v1/appStoreVersions/v1/appStoreVersionLocalizations": reply(200,
			`{"data":[{"type":"appStoreVersionLocalizations","id":"loc1","attributes":{"locale":"en-US","whatsNew":"old"}}]}`),
		"GET /v1/appStoreVersions/v1/build":                        reply(200, `{"data":null}`),
		"GET /v1/appStoreVersions/v1/appStoreVersionPhasedRelease": reply(200, `{"data":null}`),
		"GET /v1/reviewSubmissions":                                reply(200, `{"data":[]}`),
		"PATCH /v1/appStoreVersions/v1":                            reply(200, `{}`),
		"PATCH /v1/appStoreVersionLocalizations/loc1":              reply(200, `{}`),
		"PATCH /v1/appStoreVersions/v1/relationships/build":        reply(204, ``),
		"PATCH /v1/builds/b1":                                      reply(200, `{}`),
		"POST /v1/appStoreVersionPhasedReleases":                   reply(201, `{}`),
		"POST /v1/reviewSubmissions":                               reply(201, `{"data":{"type":"reviewSubmissions","id":"r1"}}`),
		"POST /v1/reviewSubmissionItems":                           reply(201, `{}`),
		"PATCH /v1/reviewSubmissions/r1":                           reply(200, `{}`),
	})
	opts := submitOpts()
	opts.PhasedRelease = true
	opts.ReleaseType = "MANUAL"
	plan, err := client.PlanSubmit(opts)
	if err != nil {
		t.Fatal(err)
	}
	want := "update-version,set-whats-new,attach-build,export-compliance,phased-release,create-review-submission,add-submission-item,submit-for-review"
	if got := stepActions(plan); got != want {
		t.Fatalf("steps\n got %s\nwant %s", got, want)
	}
	if len(fake.mutations()) != 0 {
		t.Fatal("plan must not mutate")
	}
	if err := client.ExecuteSubmit(plan); err != nil {
		t.Fatal(err)
	}
	for _, s := range plan.Steps {
		if !s.Done {
			t.Errorf("step %s not marked done", s.Action)
		}
	}
	mutations := fake.mutations()
	var order []string
	for _, m := range mutations {
		order = append(order, m.Method+" "+m.Path)
	}
	wantOrder := []string{
		"PATCH /v1/appStoreVersions/v1",
		"PATCH /v1/appStoreVersionLocalizations/loc1",
		"PATCH /v1/appStoreVersions/v1/relationships/build",
		"PATCH /v1/builds/b1",
		"POST /v1/appStoreVersionPhasedReleases",
		"POST /v1/reviewSubmissions",
		"POST /v1/reviewSubmissionItems",
		"PATCH /v1/reviewSubmissions/r1",
	}
	if strings.Join(order, "\n") != strings.Join(wantOrder, "\n") {
		t.Fatalf("mutation order\n got %v\nwant %v", order, wantOrder)
	}
	if v := jsonField(t, mutations[0].Body, "data.attributes.versionString"); v != "2.4.0" {
		t.Errorf("rename body versionString=%v", v)
	}
	if v := jsonField(t, mutations[0].Body, "data.attributes.releaseType"); v != "MANUAL" {
		t.Errorf("releaseType=%v", v)
	}
	if v := jsonField(t, mutations[1].Body, "data.attributes.whatsNew"); v != "Fixes" {
		t.Errorf("whatsNew=%v", v)
	}
	if v := jsonField(t, mutations[2].Body, "data.id"); v != "b1" {
		t.Errorf("attached build=%v", v)
	}
	if v := jsonField(t, mutations[3].Body, "data.attributes.usesNonExemptEncryption"); v != false {
		t.Errorf("encryption=%v", v)
	}
	if v := jsonField(t, mutations[4].Body, "data.relationships.appStoreVersion.data.id"); v != "v1" {
		t.Errorf("phased release version=%v", v)
	}
	if v := jsonField(t, mutations[6].Body, "data.relationships.reviewSubmission.data.id"); v != "r1" {
		t.Errorf("item submission=%v", v)
	}
	if v := jsonField(t, mutations[7].Body, "data.attributes.submitted"); v != true {
		t.Errorf("submitted=%v", v)
	}
}

func TestExecuteSubmitCreatesVersionAndLocalization(t *testing.T) {
	client, fake := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds":                                             reply(200, strings.Replace(validBuild, `"usesNonExemptEncryption":null`, `"usesNonExemptEncryption":false`, 1)),
		"GET /v1/apps/123/appStoreVersions":                          reply(200, `{"data":[]}`),
		"GET /v1/reviewSubmissions":                                  reply(200, `{"data":[]}`),
		"POST /v1/appStoreVersions":                                  reply(201, `{"data":{"type":"appStoreVersions","id":"vNew"}}`),
		"GET /v1/appStoreVersions/vNew/appStoreVersionLocalizations": reply(200, `{"data":[]}`),
		"POST /v1/appStoreVersionLocalizations":                      reply(201, `{}`),
		"PATCH /v1/appStoreVersions/vNew/relationships/build":        reply(204, ``),
		"POST /v1/reviewSubmissions":                                 reply(201, `{"data":{"type":"reviewSubmissions","id":"r1"}}`),
		"POST /v1/reviewSubmissionItems":                             reply(201, `{}`),
		"PATCH /v1/reviewSubmissions/r1":                             reply(200, `{}`),
	})
	plan, err := client.PlanSubmit(submitOpts())
	if err != nil {
		t.Fatal(err)
	}
	if got := stepActions(plan); strings.Contains(got, "export-compliance") {
		t.Fatalf("encryption already declared, must not be patched: %s", got)
	}
	if err := client.ExecuteSubmit(plan); err != nil {
		t.Fatal(err)
	}
	m := fake.mutations()
	if v := jsonField(t, m[0].Body, "data.relationships.app.data.id"); v != "123" {
		t.Errorf("app relation=%v", v)
	}
	if v := jsonField(t, m[1].Body, "data.relationships.appStoreVersion.data.id"); v != "vNew" {
		t.Errorf("localization attached to %v", v)
	}
	if plan.VersionID != "vNew" {
		t.Errorf("plan.VersionID=%q", plan.VersionID)
	}
}

func TestPlanSubmitReusesReadySubmissionAndSkipsDoneWork(t *testing.T) {
	client, fake := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds":                    reply(200, strings.Replace(validBuild, `"usesNonExemptEncryption":null`, `"usesNonExemptEncryption":false`, 1)),
		"GET /v1/apps/123/appStoreVersions": reply(200, versionsPayload("v1", "2.4.0", "PREPARE_FOR_SUBMISSION")),
		"GET /v1/appStoreVersions/v1/appStoreVersionLocalizations": reply(200,
			`{"data":[{"type":"appStoreVersionLocalizations","id":"loc1","attributes":{"locale":"en-US","whatsNew":"Fixes"}}]}`),
		"GET /v1/appStoreVersions/v1/build":  reply(200, `{"data":{"type":"builds","id":"b1","attributes":{"version":"7"}}}`),
		"GET /v1/reviewSubmissions":          reply(200, `{"data":[{"type":"reviewSubmissions","id":"r5","attributes":{"state":"READY_FOR_REVIEW"}}]}`),
		"GET /v1/reviewSubmissions/r5/items": reply(200, `{"data":[{"type":"reviewSubmissionItems","id":"i1","relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"v1"}}}}]}`),
		"PATCH /v1/reviewSubmissions/r5":     reply(200, `{}`),
	})
	plan, err := client.PlanSubmit(submitOpts())
	if err != nil {
		t.Fatal(err)
	}
	if got := stepActions(plan); got != "submit-for-review" {
		t.Fatalf("expected only the final submit, got %s", got)
	}
	if err := client.ExecuteSubmit(plan); err != nil {
		t.Fatal(err)
	}
	m := fake.mutations()
	if len(m) != 1 || m[0].Method != http.MethodPatch || m[0].Path != "/v1/reviewSubmissions/r5" {
		t.Fatalf("unexpected mutations %#v", m)
	}
}

func TestExecuteSubmitStopsAtFirstFailureWithAppleReason(t *testing.T) {
	client, fake := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds":                    reply(200, validBuild),
		"GET /v1/apps/123/appStoreVersions": reply(200, `{"data":[]}`),
		"GET /v1/reviewSubmissions":         reply(200, `{"data":[]}`),
		"POST /v1/appStoreVersions":         reply(409, `{"errors":[{"title":"STATE_ERROR","detail":"cannot create version while another is pending"}]}`),
	})
	plan, err := client.PlanSubmit(submitOpts())
	if err != nil {
		t.Fatal(err)
	}
	err = client.ExecuteSubmit(plan)
	if err == nil || !strings.Contains(err.Error(), "cannot create version while another is pending") || !strings.Contains(err.Error(), "create-version") {
		t.Fatalf("unexpected error %v", err)
	}
	if len(fake.mutations()) != 1 {
		t.Fatalf("must stop after the failing step, saw %d mutations", len(fake.mutations()))
	}
}

func TestPlanSubmitRejectsBadReleaseType(t *testing.T) {
	client, _ := newFakeClient(t, nil)
	opts := submitOpts()
	opts.ReleaseType = "SCHEDULED"
	if _, err := client.PlanSubmit(opts); err == nil || !strings.Contains(err.Error(), "release type") {
		t.Fatalf("expected release type error, got %v", err)
	}
}

// Apple copies the previous version's localizations onto a new version, so a
// plain POST of en-US 409s with "already exists"; the copy must be PATCHed.
func TestExecuteSubmitUpdatesCopiedLocalizationOnNewVersion(t *testing.T) {
	client, fake := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds":                                             reply(200, strings.Replace(validBuild, `"usesNonExemptEncryption":null`, `"usesNonExemptEncryption":false`, 1)),
		"GET /v1/apps/123/appStoreVersions":                          reply(200, `{"data":[]}`),
		"GET /v1/reviewSubmissions":                                  reply(200, `{"data":[]}`),
		"POST /v1/appStoreVersions":                                  reply(201, `{"data":{"type":"appStoreVersions","id":"vNew"}}`),
		"GET /v1/appStoreVersions/vNew/appStoreVersionLocalizations": reply(200, `{"data":[{"type":"appStoreVersionLocalizations","id":"loc9","attributes":{"locale":"en-US","whatsNew":"old text"}}]}`),
		"PATCH /v1/appStoreVersionLocalizations/loc9":                reply(200, `{}`),
		"PATCH /v1/appStoreVersions/vNew/relationships/build":        reply(204, ``),
		"POST /v1/reviewSubmissions":                                 reply(201, `{"data":{"type":"reviewSubmissions","id":"r1"}}`),
		"POST /v1/reviewSubmissionItems":                             reply(201, `{}`),
		"PATCH /v1/reviewSubmissions/r1":                             reply(200, `{}`),
	})
	plan, err := client.PlanSubmit(submitOpts())
	if err != nil {
		t.Fatal(err)
	}
	if err := client.ExecuteSubmit(plan); err != nil {
		t.Fatal(err)
	}
	var patched bool
	for _, call := range fake.mutations() {
		if call.Method == "POST" && call.Path == "/v1/appStoreVersionLocalizations" {
			t.Fatalf("must not POST a duplicate localization: %+v", call)
		}
		if call.Method == "PATCH" && call.Path == "/v1/appStoreVersionLocalizations/loc9" {
			patched = true
			if v := jsonField(t, call.Body, "data.attributes.whatsNew"); v != "Fixes" {
				t.Errorf("whatsNew=%v", v)
			}
		}
	}
	if !patched {
		t.Fatal("copied localization was not updated")
	}
}
