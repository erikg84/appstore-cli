package admob

import (
	"context"
	"net/http"
	"net/url"
	"testing"
	"time"
)

func TestLoopbackRedirectChecksState(t *testing.T) {
	t.Setenv("ADMOB_TOKEN_FILE", t.TempDir()+"/t.json")
	s, err := StartLogin(ClientConfig{ClientID: "c", AuthURL: "https://a.example/auth"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	u, _ := url.Parse(s.URL)
	state := u.Query().Get("state")
	go func() {
		time.Sleep(50 * time.Millisecond)
		http.Get(s.Redirect + "/?state=wrong&code=zzz")
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.Wait(ctx); err == nil {
		t.Fatal("a wrong state must fail")
	}
	s2, _ := StartLogin(ClientConfig{ClientID: "c", AuthURL: "https://a.example/auth"}, 0)
	defer s2.Close()
	u2, _ := url.Parse(s2.URL)
	_ = state
	go func() {
		time.Sleep(50 * time.Millisecond)
		http.Get(s2.Redirect + "/?state=" + u2.Query().Get("state") + "&code=good")
	}()
	code, err := s2.Wait(ctx)
	if err != nil || code != "good" {
		t.Fatalf("code=%q err=%v", code, err)
	}
	if ParseCode("http://127.0.0.1:5/?state=s&code=abc&scope=x") != "abc" || ParseCode("abc") != "abc" {
		t.Fatal("ParseCode")
	}
}
