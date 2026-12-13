package play

import (
	"archive/zip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"google.golang.org/api/androidpublisher/v3"
	"google.golang.org/api/option"
	"google.golang.org/protobuf/encoding/protowire"
)

type call struct {
	Method string
	Path   string
	Body   string
}

// fakePlay is an httptest androidpublisher v3 with one edit ("edit1").
type fakePlay struct {
	t      *testing.T
	mu     sync.Mutex
	Calls  []call
	Tracks map[string]string // track -> JSON returned by GET (absent => 404)
	Bundle string            // JSON returned by bundles.upload
	// TrackList is the JSON returned by tracks.list.
	TrackList string
	// BundleList is the JSON returned by bundles.list ("" => {}).
	BundleList string
	// FailPath makes a request whose path ends with it return HTTP 400.
	FailPath string
}

func newFakePlay(t *testing.T) (*Client, *fakePlay) {
	t.Helper()
	fake := &fakePlay{t: t, Tracks: map[string]string{}, Bundle: `{"versionCode":42}`}
	srv := httptest.NewServer(http.HandlerFunc(fake.serve))
	t.Cleanup(srv.Close)
	svc, err := androidpublisher.NewService(t.Context(), option.WithHTTPClient(srv.Client()), option.WithEndpoint(srv.URL+"/"))
	if err != nil {
		t.Fatal(err)
	}
	return NewClientForService(svc), fake
}

func (f *fakePlay) serve(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.Calls = append(f.Calls, call{r.Method, r.URL.Path, string(body)})
	f.mu.Unlock()
	w.Header().Set("Content-Type", "application/json")
	path := r.URL.Path
	if f.FailPath != "" && strings.HasSuffix(path, f.FailPath) {
		w.WriteHeader(400)
		io.WriteString(w, `{"error":{"code":400,"message":"fake failure"}}`)
		return
	}
	switch {
	case r.Method == "POST" && strings.HasSuffix(path, "/edits"):
		io.WriteString(w, `{"id":"edit1","expiryTimeSeconds":"9999999999"}`)
	case r.Method == "POST" && strings.Contains(path, "/upload/") && strings.HasSuffix(path, "/bundles"):
		if len(body) == 0 {
			f.t.Errorf("bundle upload had an empty body")
		}
		io.WriteString(w, f.Bundle)
	case r.Method == "GET" && strings.HasSuffix(path, "/edits/edit1/bundles"):
		if f.BundleList == "" {
			io.WriteString(w, `{}`)
		} else {
			io.WriteString(w, f.BundleList)
		}
	case r.Method == "GET" && strings.HasSuffix(path, "/edits/edit1/tracks"):
		io.WriteString(w, f.TrackList)
	case r.Method == "GET" && strings.Contains(path, "/tracks/"):
		track := path[strings.LastIndex(path, "/")+1:]
		payload, ok := f.Tracks[track]
		if !ok {
			w.WriteHeader(404)
			io.WriteString(w, `{"error":{"code":404,"message":"track not found"}}`)
			return
		}
		io.WriteString(w, payload)
	case r.Method == "PUT" && strings.Contains(path, "/tracks/"):
		io.WriteString(w, string(body))
	case r.Method == "POST" && strings.HasSuffix(path, "/edits/edit1:validate"):
		io.WriteString(w, `{"id":"edit1"}`)
	case r.Method == "POST" && strings.HasSuffix(path, "/edits/edit1:commit"):
		io.WriteString(w, `{"id":"edit1"}`)
	case r.Method == "DELETE" && strings.HasSuffix(path, "/edits/edit1"):
		w.WriteHeader(204)
	default:
		f.t.Errorf("unexpected request %s %s", r.Method, path)
		w.WriteHeader(404)
	}
}

// summary returns "METHOD suffix" pairs with the edit prefix removed.
func (f *fakePlay) summary() []string {
	var out []string
	for _, c := range f.Calls {
		p := c.Path
		if i := strings.Index(p, "/edits"); i >= 0 {
			p = p[i:]
		}
		out = append(out, c.Method+" "+p)
	}
	return out
}

func (f *fakePlay) has(method, suffix string) bool {
	for _, c := range f.Calls {
		if c.Method == method && strings.HasSuffix(c.Path, suffix) {
			return true
		}
	}
	return false
}

func (f *fakePlay) bodyOf(method, suffix string) map[string]any {
	for _, c := range f.Calls {
		if c.Method == method && strings.HasSuffix(c.Path, suffix) {
			var m map[string]any
			if err := json.Unmarshal([]byte(c.Body), &m); err != nil {
				f.t.Fatalf("body of %s %s is not json: %q", method, suffix, c.Body)
			}
			return m
		}
	}
	f.t.Fatalf("no %s ...%s call; calls=%v", method, suffix, f.summary())
	return nil
}

// manifestProto hand-encodes aapt2's XmlNode for a <manifest> element.
func manifestProto(pkg, versionName, versionCode string) []byte {
	attr := func(ns, name, value string) []byte {
		var a []byte
		if ns != "" {
			a = protowire.AppendTag(a, 1, protowire.BytesType)
			a = protowire.AppendString(a, ns)
		}
		a = protowire.AppendTag(a, 2, protowire.BytesType)
		a = protowire.AppendString(a, name)
		a = protowire.AppendTag(a, 3, protowire.BytesType)
		a = protowire.AppendString(a, value)
		return a
	}
	var el []byte
	el = protowire.AppendTag(el, 3, protowire.BytesType)
	el = protowire.AppendString(el, "manifest")
	for _, a := range [][]byte{
		attr("", "package", pkg),
		attr("http://schemas.android.com/apk/res/android", "versionCode", versionCode),
		attr("http://schemas.android.com/apk/res/android", "versionName", versionName),
	} {
		el = protowire.AppendTag(el, 4, protowire.BytesType)
		el = protowire.AppendBytes(el, a)
	}
	var node []byte
	node = protowire.AppendTag(node, 1, protowire.BytesType)
	node = protowire.AppendBytes(node, el)
	return node
}

func writeAAB(t *testing.T, pkg, versionName, versionCode string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app.aab")
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	w, _ := zw.Create("base/manifest/AndroidManifest.xml")
	w.Write(manifestProto(pkg, versionName, versionCode))
	w, _ = zw.Create("BundleConfig.pb")
	w.Write([]byte("config"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	return path
}
