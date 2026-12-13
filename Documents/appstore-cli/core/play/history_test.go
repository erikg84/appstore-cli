package play

import (
	"context"
	"testing"
)

func TestReadHistoryReadsTracksAndBundlesThenDeletesTheEdit(t *testing.T) {
	c, fake := newFakePlay(t)
	fake.TrackList = `{"tracks":[{"track":"production","releases":[{"name":"1.2.0","status":"inProgress","versionCodes":["12"],"userFraction":0.2,"releaseNotes":[{"language":"en-US","text":"Fixes"}]},{"name":"1.1.0","status":"completed","versionCodes":["11"]}]},{"track":"internal","releases":[]}]}`
	fake.BundleList = `{"bundles":[{"versionCode":11,"sha1":"aa","sha256":"bb"},{"versionCode":12,"sha1":"cc"}]}`
	h, err := c.ReadHistory(context.Background(), "com.x")
	if err != nil || h.BundlesErr != nil {
		t.Fatalf("%v %v", err, h)
	}
	if len(h.Releases) != 2 || h.Releases[0].Status != "inProgress" || h.Releases[0].UserFraction == nil || *h.Releases[0].UserFraction != 0.2 || !h.Releases[0].HasNotes || h.Releases[1].HasNotes {
		t.Fatalf("%+v", h.Releases)
	}
	if len(h.Bundles) != 2 || h.Bundles[0].VersionCode != 12 {
		t.Fatalf("%+v", h.Bundles)
	}
	if !fake.has("DELETE", "/edits/edit1") || fake.has("POST", ":commit") {
		t.Fatalf("edit must be deleted, never committed: %v", fake.summary())
	}
}
