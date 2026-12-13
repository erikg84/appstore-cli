package asc

import (
	"context"
	"strings"
	"testing"
	"time"
)

const buildListFmt = `{"data":[{"type":"builds","id":"b1","attributes":{"version":"7","processingState":"%s","expired":false,"usesNonExemptEncryption":null},
 "relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"p1"}}}},
 {"type":"builds","id":"b0","attributes":{"version":"7","processingState":"VALID"},"relationships":{"preReleaseVersion":{"data":{"type":"preReleaseVersions","id":"p0"}}}}],
 "included":[{"type":"preReleaseVersions","id":"p1","attributes":{"version":"2.4.0"}},{"type":"preReleaseVersions","id":"p0","attributes":{"version":"1.0.0"}}]}`

func buildPayload(state string) string { return strings.Replace(buildListFmt, "%s", state, 1) }

func TestFindBuildMatchesVersionAndNumber(t *testing.T) {
	client, fake := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds": reply(200, buildPayload("PROCESSING")),
	})
	ref, err := client.FindBuild("123", "2.4.0", "7")
	if err != nil {
		t.Fatal(err)
	}
	if ref == nil || ref.ID != "b1" || ref.ProcessingState != "PROCESSING" || ref.Version != "2.4.0" {
		t.Fatalf("unexpected build %#v", ref)
	}
	if ref.UsesNonExemptEncryption != nil {
		t.Fatalf("null encryption must stay nil, got %v", *ref.UsesNonExemptEncryption)
	}
	q := fake.Calls[0].Query
	for _, want := range []string{"filter%5Bapp%5D=123", "filter%5Bversion%5D=7", "filter%5BpreReleaseVersion.version%5D=2.4.0"} {
		if !strings.Contains(q, want) {
			t.Errorf("query %q missing %q", q, want)
		}
	}
	if missing, err := client.FindBuild("123", "9.9.9", "7"); err != nil || missing != nil {
		t.Fatalf("expected no build for other version, got %v %v", missing, err)
	}
}

func TestWaitForBuildPollsUntilValid(t *testing.T) {
	states := []string{"PROCESSING", "PROCESSING", "VALID"}
	calls := 0
	client, _ := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds": func(string) (int, string) {
			s := states[calls]
			calls++
			return 200, buildPayload(s)
		},
	})
	sleeps := 0
	old := pollSleep
	pollSleep = func(ctx context.Context, d time.Duration) error { sleeps++; return nil }
	defer func() { pollSleep = old }()
	var seen []string
	ref, err := client.WaitForBuild(context.Background(), "123", "2.4.0", "7", time.Second, func(s string) { seen = append(seen, s) })
	if err != nil || ref.ProcessingState != "VALID" {
		t.Fatalf("ref=%v err=%v", ref, err)
	}
	if calls != 3 || sleeps != 2 || strings.Join(seen, ",") != "PROCESSING,PROCESSING,VALID" {
		t.Fatalf("calls=%d sleeps=%d seen=%v", calls, sleeps, seen)
	}
}

func TestWaitForBuildFailsFastOnInvalid(t *testing.T) {
	client, _ := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds": reply(200, buildPayload("INVALID")),
	})
	_, err := client.WaitForBuild(context.Background(), "123", "2.4.0", "7", time.Second, nil)
	if err == nil || !strings.Contains(err.Error(), "INVALID") {
		t.Fatalf("expected INVALID error, got %v", err)
	}
}

func TestWaitForBuildTimesOutWhenNeverListed(t *testing.T) {
	client, _ := newFakeClient(t, map[string]func(string) (int, string){
		"GET /v1/builds": reply(200, `{"data":[]}`),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := client.WaitForBuild(ctx, "123", "2.4.0", "7", 10*time.Millisecond, nil)
	if err == nil || !strings.Contains(err.Error(), "timed out") || !strings.Contains(err.Error(), "NOT_LISTED_YET") {
		t.Fatalf("expected timeout error, got %v", err)
	}
}
