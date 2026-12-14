package cmd

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	androidpublisher "google.golang.org/api/androidpublisher/v3"
	"google.golang.org/api/option"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/play"
)

// usePlayReviewErrors fakes Play's reviews.get with the answers Google gives (MO-17):
// a malformed id is 400 "Review id X has wrong format.", a well-formed unknown id is 404.
func usePlayReviewErrors(t *testing.T) *recorder {
	t.Helper()
	rec := &recorder{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rec.add(r)
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "GET" || !strings.Contains(r.URL.Path, "/reviews/") {
			t.Errorf("unexpected Play request %s %s", r.Method, r.URL.Path)
			w.WriteHeader(500)
			return
		}
		id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		switch id {
		case "badfmt":
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"code":400,"message":"Review id badfmt has wrong format.","errors":[{"message":"Review id badfmt has wrong format.","domain":"global","reason":"badRequest"}],"status":"INVALID_ARGUMENT"}}`)
		case "gp:unknown":
			w.WriteHeader(404)
			io.WriteString(w, `{"error":{"code":404,"message":"Review not found for package name 'p' and review ID 'gp:unknown'.","errors":[{"reason":"notFound"}],"status":"NOT_FOUND"}}`)
		case "other400":
			w.WriteHeader(400)
			io.WriteString(w, `{"error":{"code":400,"message":"Invalid request.","errors":[{"reason":"badRequest"}],"status":"INVALID_ARGUMENT"}}`)
		default:
			io.WriteString(w, `{"reviewId":"gp1","authorName":"z","comments":[{"userComment":{"starRating":1,"text":"bad"}}]}`)
		}
	}))
	svc, err := androidpublisher.NewService(context.Background(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	old := newPlayClient
	newPlayClient = func() (*play.Client, error) { return play.NewClientForService(svc), nil }
	t.Cleanup(func() { newPlayClient = old; srv.Close() })
	return rec
}

func TestReviewsReplyStatusPlayInvalidIDIsNotFound(t *testing.T) {
	useASC(t, map[string]string{})
	journalSeed(t)
	rec := usePlayReviewErrors(t)
	paths := map[string][]string{
		"alias":   {"reviews", "reply-status", "venus", "--store", "google"},
		"package": {"reviews", "reply-status", "--package", "com.legacy.notregistered"},
	}
	for name, base := range paths {
		for _, id := range []string{"badfmt", "gp:unknown"} {
			e, code, _ := run3(t, append(append([]string{}, base...), "--review", id, "-o", "json")...)
			if code != apperr.ExitNotFound || e.Error == nil || e.Error.Code != apperr.CodeReviewNotFound {
				t.Fatalf("%s %s: exit %d %+v", name, id, code, e.Error)
			}
		}
		// An unrelated 400 is not a missing review: it stays an upstream rejection.
		e, code, _ := run3(t, append(append([]string{}, base...), "--review", "other400", "-o", "json")...)
		if code == apperr.ExitNotFound || e.Error == nil || e.Error.Code == apperr.CodeReviewNotFound {
			t.Fatalf("%s other400: exit %d %+v", name, code, e.Error)
		}
	}
	if len(rec.mutations()) != 0 {
		t.Fatalf("reply-status must only read: %v", rec.mutations())
	}
}

func TestReviewsReplyPlayInvalidIDIsNotFoundBeforeAnyWrite(t *testing.T) {
	useASC(t, map[string]string{})
	journalSeed(t)
	rec := usePlayReviewErrors(t)
	e, code, _ := run3(t, "reviews", "reply", "venus", "--store", "google", "--review", "badfmt", "--text", "hi", "--yes", "-o", "json")
	if code != apperr.ExitNotFound || e.Error == nil || e.Error.Code != apperr.CodeReviewNotFound || len(rec.mutations()) != 0 {
		t.Fatalf("exit %d %+v %v", code, e.Error, rec.mutations())
	}
}

func TestReviewsReplyStatusAppleUnknownIDIsNotFound(t *testing.T) {
	rec := useASC(t, map[string]string{"GET /v1/customerReviews/nope": "404"})
	journalSeed(t)
	for _, args := range [][]string{
		{"reviews", "reply-status", "venus", "--review", "nope", "-o", "json"},
		{"reviews", "reply-status", "--app-id", "999000111", "--review", "nope", "-o", "json"},
	} {
		e, code, _ := run3(t, args...)
		if code != apperr.ExitNotFound || e.Error == nil || e.Error.Code != apperr.CodeReviewNotFound {
			t.Fatalf("%v: exit %d %+v", args, code, e.Error)
		}
	}
	if len(rec.mutations()) != 0 {
		t.Fatalf("%v", rec.mutations())
	}
}
