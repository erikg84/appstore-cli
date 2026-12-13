package asc

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type recordedRequest struct {
	Method string
	Path   string
	Query  string
	Body   string
}

// fakeASC is an httptest App Store Connect. Routes are keyed "METHOD /path".
type fakeASC struct {
	t      *testing.T
	mu     sync.Mutex
	routes map[string]func(body string) (int, string)
	Calls  []recordedRequest
}

func newFakeClient(t *testing.T, routes map[string]func(body string) (int, string)) (*Client, *fakeASC) {
	t.Helper()
	fake := &fakeASC{t: t, routes: routes}
	srv := httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(srv.Close)

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(t.TempDir(), "AuthKey_TEST.p8")
	if err := os.WriteFile(keyFile, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	client := NewClient("TESTKEYID", "test-issuer", keyFile)
	client.baseURL = srv.URL
	return client, fake
}

func (f *fakeASC) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.Calls = append(f.Calls, recordedRequest{r.Method, r.URL.Path, r.URL.RawQuery, string(body)})
	f.mu.Unlock()
	if !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		http.Error(w, "no bearer", http.StatusUnauthorized)
		return
	}
	handler, ok := f.routes[r.Method+" "+r.URL.Path]
	if !ok {
		f.t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		http.Error(w, `{"errors":[{"detail":"unexpected route"}]}`, http.StatusNotFound)
		return
	}
	status, payload := handler(string(body))
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, payload)
}

func (f *fakeASC) mutations() []recordedRequest {
	var out []recordedRequest
	for _, c := range f.Calls {
		if c.Method != http.MethodGet {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeASC) callIndex(method, path string) int {
	for i, c := range f.Calls {
		if c.Method == method && c.Path == path {
			return i
		}
	}
	return -1
}

func reply(status int, payload string) func(string) (int, string) {
	return func(string) (int, string) { return status, payload }
}

func jsonField(t *testing.T, body, path string) any {
	t.Helper()
	var doc any
	if err := json.Unmarshal([]byte(body), &doc); err != nil {
		t.Fatalf("bad json %q: %v", body, err)
	}
	cur := doc
	for _, part := range strings.Split(path, ".") {
		m, ok := cur.(map[string]any)
		if !ok {
			t.Fatalf("path %s: %q is not an object in %s", path, part, body)
		}
		cur = m[part]
	}
	return cur
}
