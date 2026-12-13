package asc

import (
	"strings"
	"testing"
)

func TestHistoryAndSigningReaders(t *testing.T) {
	ok := func(body string) func(string) (int, string) { return func(string) (int, string) { return 200, body } }
	c, fake := newFakeClient(t, map[string]func(body string) (int, string){
		"GET /v1/apps/1/appStoreVersions":                          ok(`{"data":[{"id":"v1","attributes":{"platform":"IOS","versionString":"1.0","appStoreState":"READY_FOR_SALE","releaseType":"MANUAL","createdDate":"2026-01-01T00:00:00Z"}},{"id":"v2","attributes":{"platform":"IOS","versionString":"1.1","appStoreState":"REJECTED","createdDate":"2026-02-01T00:00:00Z"}}]}`),
		"GET /v1/builds":                                           ok(`{"data":[{"id":"b1","attributes":{"version":"7","processingState":"VALID","uploadedDate":"2026-02-02T00:00:00Z","expired":false},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"p1"}}}}],"included":[{"type":"preReleaseVersions","id":"p1","attributes":{"version":"1.1"}}]}`),
		"GET /v1/apps/1/reviewSubmissions":                         ok(`{"data":[{"id":"r1","attributes":{"state":"UNRESOLVED_ISSUES","platform":"IOS","submittedDate":"2026-02-03T00:00:00Z"},"relationships":{"items":{"data":[{"type":"reviewSubmissionItems","id":"i1"}]}}}],"included":[{"type":"reviewSubmissionItems","id":"i1","attributes":{"state":"REJECTED"},"relationships":{"appStoreVersion":{"data":{"type":"appStoreVersions","id":"v2"}}}}]}`),
		"GET /v1/appStoreVersions/v2/appStoreVersionPhasedRelease": ok(`{"data":{"id":"ph","attributes":{"phasedReleaseState":"ACTIVE","currentDayNumber":3}}}`),
		"GET /v1/apps/1":                                           ok(`{"data":{"id":"1","attributes":{"name":"N","bundleId":"com.x","sku":"S"}}}`),
		"GET /v1/certificates":                                     ok(`{"data":[{"id":"c1","attributes":{"certificateType":"IOS_DISTRIBUTION","displayName":"Team","expirationDate":"2027-01-01T00:00:00Z"}}]}`),
		"GET /v1/profiles":                                         ok(`{"data":[{"id":"p1","attributes":{"name":"P","profileState":"ACTIVE","profileType":"IOS_APP_STORE"},"relationships":{"bundleId":{"data":{"type":"bundleIds","id":"bi"}},"certificates":{"data":[{"type":"certificates","id":"c1"}]}}}],"included":[{"type":"bundleIds","id":"bi","attributes":{"identifier":"com.x"}}]}`),
		"DELETE /v1/profiles/p1":                                   func(string) (int, string) { return 204, "" },
	})
	vs, err := c.ListVersionDetails("1")
	if err != nil || len(vs) != 2 || vs[0].ID != "v2" || vs[1].ReleaseType != "MANUAL" {
		t.Fatalf("%+v %v", vs, err)
	}
	bs, err := c.ListBuildDetails("1", 10)
	if err != nil || len(bs) != 1 || bs[0].Version != "1.1" || bs[0].Number != "7" {
		t.Fatalf("%+v %v", bs, err)
	}
	subs, err := c.ListReviewSubmissions("1")
	if err != nil || len(subs) != 1 || subs[0].State != "UNRESOLVED_ISSUES" || len(subs[0].Items) != 1 || subs[0].Items[0].VersionID != "v2" || subs[0].Items[0].State != "REJECTED" {
		t.Fatalf("%+v %v", subs, err)
	}
	ph, err := c.PhasedRelease("v2")
	if err != nil || ph == nil || ph.State != "ACTIVE" || ph.CurrentDay != 3 {
		t.Fatalf("%+v %v", ph, err)
	}
	app, err := c.GetApp("1")
	if err != nil || app.BundleID != "com.x" {
		t.Fatalf("%+v %v", app, err)
	}
	certs, _ := c.ListCertificates()
	profs, err := c.ListProfiles()
	if len(certs) != 1 || certs[0].Type != "IOS_DISTRIBUTION" || err != nil || len(profs) != 1 || profs[0].BundleID != "com.x" || len(profs[0].CertificateIDs) != 1 || profs[0].CertificateIDs[0] != "c1" {
		t.Fatalf("%+v %+v %v", certs, profs, err)
	}
	if err := c.DeleteProfile("p1"); err != nil {
		t.Fatal(err)
	}
	if len(fake.Calls) == 0 || fake.Calls[len(fake.Calls)-1].Method != "DELETE" {
		t.Fatalf("%+v", fake.Calls)
	}
}

func TestAssociatedErrorsAreLiftedIntoFields(t *testing.T) {
	body := `{"errors":[{"code":"STATE_ERROR.ENTITY_STATE_INVALID","title":"x","detail":"This resource cannot be reviewed","meta":{"associatedErrors":{"/v1/ageRatingDeclarations/abc":[{"code":"ENTITY_ERROR.ATTRIBUTE.REQUIRED","detail":"You must provide a value for the attribute 'socialMedia'"}]}}}]}`
	e := newAPIError("POST", "/v1/reviewSubmissionItems", 409, []byte(body))
	f := e.UpstreamFields()
	if len(e.Associated) != 1 || f["missing_attribute"] != "socialMedia" || f["associated_1_path"] != "/v1/ageRatingDeclarations/abc" || f["associated_1_code"] != "ENTITY_ERROR.ATTRIBUTE.REQUIRED" {
		t.Fatalf("%+v %v", e.Associated, f)
	}
	if !strings.Contains(e.Error(), "socialMedia") {
		t.Fatal(e.Error())
	}
}
