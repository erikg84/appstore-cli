package play

import (
	"context"
	"fmt"
	"sort"
	"time"

	androidpublisher "google.golang.org/api/androidpublisher/v3"
)

// ReleaseInfo is one release of one track as the Edits API reports it.
type ReleaseInfo struct {
	Track        string   `json:"track"`
	Name         string   `json:"name,omitempty"`
	Status       string   `json:"status"`
	VersionCodes []int64  `json:"version_codes"`
	UserFraction *float64 `json:"user_fraction,omitempty"`
	NotesLangs   []string `json:"release_notes_languages,omitempty"`
	HasNotes     bool     `json:"has_release_notes"`
}

// BundleRef is one uploaded bundle (edits.bundles.list).
type BundleRef struct {
	VersionCode int64  `json:"version_code"`
	SHA1        string `json:"sha1,omitempty"`
	SHA256      string `json:"sha256,omitempty"`
}

// PlayHistory is everything a read-only look at an app's Play state yields.
type PlayHistory struct {
	Package  string        `json:"package"`
	Releases []ReleaseInfo `json:"releases"`
	Bundles  []BundleRef   `json:"bundles"`
	// BundlesErr is set when the bundle list could not be read although the
	// tracks could (the caller degrades to a warning).
	BundlesErr error  `json:"-"`
	EditID     string `json:"-"`
}

// ReadHistory opens a short-lived edit, reads every track release and the
// list of uploaded bundles, then DELETES the edit. Nothing is changed.
func (c *Client) ReadHistory(ctx context.Context, pkg string) (*PlayHistory, error) {
	edit, err := c.service.Edits.Insert(pkg, &androidpublisher.AppEdit{}).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("edits.insert: %w", err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = c.service.Edits.Delete(pkg, edit.Id).Context(cleanup).Do()
	}()
	h := &PlayHistory{Package: pkg, EditID: edit.Id, Releases: []ReleaseInfo{}, Bundles: []BundleRef{}}
	tracks, err := c.service.Edits.Tracks.List(pkg, edit.Id).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("tracks.list: %w", err)
	}
	for _, t := range tracks.Tracks {
		for _, r := range t.Releases {
			ri := ReleaseInfo{Track: t.Track, Name: r.Name, Status: r.Status, VersionCodes: append([]int64{}, r.VersionCodes...)}
			if r.UserFraction > 0 {
				f := r.UserFraction
				ri.UserFraction = &f
			}
			for _, n := range r.ReleaseNotes {
				if n != nil && n.Text != "" {
					ri.HasNotes = true
					ri.NotesLangs = append(ri.NotesLangs, n.Language)
				}
			}
			h.Releases = append(h.Releases, ri)
		}
	}
	bundles, err := c.service.Edits.Bundles.List(pkg, edit.Id).Context(ctx).Do()
	if err != nil {
		h.BundlesErr = fmt.Errorf("bundles.list: %w", err)
		return h, nil
	}
	for _, b := range bundles.Bundles {
		h.Bundles = append(h.Bundles, BundleRef{VersionCode: b.VersionCode, SHA1: b.Sha1, SHA256: b.Sha256})
	}
	sort.Slice(h.Bundles, func(i, j int) bool { return h.Bundles[i].VersionCode > h.Bundles[j].VersionCode })
	return h, nil
}
