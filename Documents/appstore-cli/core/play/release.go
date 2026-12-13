package play

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	androidpublisher "google.golang.org/api/androidpublisher/v3"
	"google.golang.org/api/googleapi"
)

// Release statuses understood by the Edits API.
const (
	StatusDraft      = "draft"
	StatusCompleted  = "completed"
	StatusInProgress = "inProgress"
	StatusHalted     = "halted"
)

// MaxReleaseNotesChars is Google Play's per-language release-note limit.
const MaxReleaseNotesChars = 500

// Tracks that appctl will release to.
var ReleaseTracks = []string{"internal", "alpha", "beta", "production"}

// NewClientForService wraps an already-built androidpublisher service
// (used by tests that point it at an httptest server).
func NewClientForService(svc *androidpublisher.Service) *Client {
	return &Client{service: svc}
}

// ValidateTrack rejects anything that is not a standard release track.
func ValidateTrack(track string) error {
	for _, t := range ReleaseTracks {
		if t == track {
			return nil
		}
	}
	return fmt.Errorf("invalid track %q (expected one of %s)", track, strings.Join(ReleaseTracks, ", "))
}

// DefaultStatus is the release status used when the caller gives none:
// production starts as a draft so nothing reaches users until it is rolled out.
func DefaultStatus(track string) string {
	if track == "production" {
		return StatusDraft
	}
	return StatusCompleted
}

// ValidateNotes enforces the Play Console release-notes limit.
func ValidateNotes(notes string) error {
	if n := utf8.RuneCountInString(notes); n > MaxReleaseNotesChars {
		return fmt.Errorf("release notes are %d characters; Google Play allows at most %d", n, MaxReleaseNotesChars)
	}
	return nil
}

// EditOutcome says how far an edit got.
type EditOutcome struct {
	EditID    string `json:"editId"`
	Validated bool   `json:"validated"`
	Committed bool   `json:"committed"`
}

// inEdit opens an edit, runs fn, validates, then commits only when commit is
// true. The edit is always deleted when it is not committed, so a failed or
// uncommitted run never leaves changes behind.
func (c *Client) inEdit(ctx context.Context, pkg string, commit bool, fn func(editID string) error) (out EditOutcome, err error) {
	edit, err := c.service.Edits.Insert(pkg, &androidpublisher.AppEdit{}).Context(ctx).Do()
	if err != nil {
		return out, fmt.Errorf("edits.insert: %w", err)
	}
	out.EditID = edit.Id
	defer func() {
		if out.Committed {
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = c.service.Edits.Delete(pkg, edit.Id).Context(cleanup).Do()
	}()
	if err = fn(edit.Id); err != nil {
		return out, err
	}
	if _, err = c.service.Edits.Validate(pkg, edit.Id).Context(ctx).Do(); err != nil {
		return out, fmt.Errorf("edits.validate: %w", err)
	}
	out.Validated = true
	if !commit {
		return out, nil
	}
	if _, err = c.service.Edits.Commit(pkg, edit.Id).Context(ctx).Do(); err != nil {
		return out, fmt.Errorf("edits.commit: %w", err)
	}
	out.Committed = true
	return out, nil
}

func isNotFound(err error) bool {
	var gerr *googleapi.Error
	return errors.As(err, &gerr) && gerr.Code == http.StatusNotFound
}

// getTrack reads a track inside an edit; a track nobody used yet is empty.
func (c *Client) getTrack(ctx context.Context, pkg, editID, track string) (*androidpublisher.Track, error) {
	t, err := c.service.Edits.Tracks.Get(pkg, editID, track).Context(ctx).Do()
	if err != nil {
		if isNotFound(err) {
			return &androidpublisher.Track{Track: track}, nil
		}
		return nil, fmt.Errorf("tracks.get %s: %w", track, err)
	}
	return t, nil
}

func maxCode(r *androidpublisher.TrackRelease) int64 {
	var m int64
	for _, code := range r.VersionCodes {
		if code > m {
			m = code
		}
	}
	return m
}

// latestRelease returns the release with the highest version code.
func latestRelease(releases []*androidpublisher.TrackRelease) *androidpublisher.TrackRelease {
	var best *androidpublisher.TrackRelease
	for _, r := range releases {
		if r != nil && (best == nil || maxCode(r) > maxCode(best)) {
			best = r
		}
	}
	return best
}

// refuseActiveRollout stops a new release from replacing a staged rollout.
func refuseActiveRollout(track *androidpublisher.Track) error {
	for _, r := range track.Releases {
		if r != nil && (r.Status == StatusInProgress || r.Status == StatusHalted) {
			return fmt.Errorf("track %s has a %s release %v; complete or halt-and-replace it first (appctl rollout complete)", track.Track, r.Status, r.VersionCodes)
		}
	}
	return nil
}

// ─── upload ──────────────────────────────────────────────────────────────

// UploadOptions describes one bundle release.
type UploadOptions struct {
	Package     string
	File        string
	Track       string
	Status      string // draft|completed (default per track)
	ReleaseName string // default: the bundle's versionName
	Notes       string
	NotesLang   string // default en-US
	Commit      bool
}

// UploadReport is what an upload did (or, uncommitted, would have done).
type UploadReport struct {
	Package     string `json:"package"`
	Track       string `json:"track"`
	Status      string `json:"status"`
	ReleaseName string `json:"releaseName,omitempty"`
	VersionCode int64  `json:"versionCode"`
	NotesLang   string `json:"notesLanguage,omitempty"`
	EditOutcome
}

// ResolveUpload fills defaults and validates an upload locally (no network).
func ResolveUpload(o UploadOptions) (UploadOptions, BundleInfo, error) {
	var info BundleInfo
	if o.Package == "" || o.File == "" {
		return o, info, fmt.Errorf("package and file are required")
	}
	if err := ValidateTrack(o.Track); err != nil {
		return o, info, err
	}
	if o.Status == "" {
		o.Status = DefaultStatus(o.Track)
	}
	if o.Status != StatusDraft && o.Status != StatusCompleted {
		return o, info, fmt.Errorf("invalid status %q for upload (expected draft or completed)", o.Status)
	}
	if o.NotesLang == "" {
		o.NotesLang = "en-US"
	}
	if err := ValidateNotes(o.Notes); err != nil {
		return o, info, err
	}
	if _, err := os.Stat(o.File); err != nil {
		return o, info, err
	}
	info, err := ReadBundleInfo(o.File)
	if err != nil {
		return o, info, err
	}
	if info.Package != o.Package {
		return o, info, fmt.Errorf("bundle package %q does not match app package %q", info.Package, o.Package)
	}
	if o.ReleaseName == "" {
		o.ReleaseName = info.VersionName
	}
	return o, info, nil
}

// UploadBundle uploads an .aab into a new edit and puts it on a track as one
// release. Without Commit the edit is validated and then deleted.
func (c *Client) UploadBundle(ctx context.Context, o UploadOptions) (*UploadReport, error) {
	o, _, err := ResolveUpload(o)
	if err != nil {
		return nil, err
	}
	report := &UploadReport{Package: o.Package, Track: o.Track, Status: o.Status, ReleaseName: o.ReleaseName, NotesLang: o.NotesLang}
	if o.Notes == "" {
		report.NotesLang = ""
	}
	outcome, err := c.inEdit(ctx, o.Package, o.Commit, func(editID string) error {
		existing, err := c.getTrack(ctx, o.Package, editID, o.Track)
		if err != nil {
			return err
		}
		if err := refuseActiveRollout(existing); err != nil {
			return err
		}
		f, err := os.Open(o.File)
		if err != nil {
			return err
		}
		defer f.Close()
		bundle, err := c.service.Edits.Bundles.Upload(o.Package, editID).
			Media(f, googleapi.ContentType("application/octet-stream")).Context(ctx).Do()
		if err != nil {
			return fmt.Errorf("bundles.upload: %w", err)
		}
		report.VersionCode = bundle.VersionCode
		release := &androidpublisher.TrackRelease{
			Name:         o.ReleaseName,
			Status:       o.Status,
			VersionCodes: []int64{bundle.VersionCode},
		}
		if o.Notes != "" {
			release.ReleaseNotes = []*androidpublisher.LocalizedText{{Language: o.NotesLang, Text: o.Notes}}
		}
		_, err = c.service.Edits.Tracks.Update(o.Package, editID, o.Track,
			&androidpublisher.Track{Track: o.Track, Releases: []*androidpublisher.TrackRelease{release}}).Context(ctx).Do()
		if err != nil {
			return fmt.Errorf("tracks.update %s: %w", o.Track, err)
		}
		return nil
	})
	report.EditOutcome = outcome
	if err != nil {
		return report, err
	}
	return report, nil
}

// ─── promote ─────────────────────────────────────────────────────────────

// PromoteOptions copies the latest release of one track to another.
type PromoteOptions struct {
	Package string
	From    string
	To      string
	Status  string // default per destination track
	Commit  bool
}

// PromoteReport describes a promotion.
type PromoteReport struct {
	Package      string  `json:"package"`
	From         string  `json:"from"`
	To           string  `json:"to"`
	Status       string  `json:"status"`
	ReleaseName  string  `json:"releaseName,omitempty"`
	VersionCodes []int64 `json:"versionCodes"`
	EditOutcome
}

// PromoteRelease copies the highest-version release of From onto To.
func (c *Client) PromoteRelease(ctx context.Context, o PromoteOptions) (*PromoteReport, error) {
	if o.Package == "" {
		return nil, fmt.Errorf("package is required")
	}
	if err := ValidateTrack(o.From); err != nil {
		return nil, err
	}
	if err := ValidateTrack(o.To); err != nil {
		return nil, err
	}
	if o.From == o.To {
		return nil, fmt.Errorf("--from and --to are the same track (%s)", o.From)
	}
	if o.Status == "" {
		o.Status = DefaultStatus(o.To)
	}
	if o.Status != StatusDraft && o.Status != StatusCompleted {
		return nil, fmt.Errorf("invalid status %q for promote (expected draft or completed)", o.Status)
	}
	report := &PromoteReport{Package: o.Package, From: o.From, To: o.To, Status: o.Status}
	outcome, err := c.inEdit(ctx, o.Package, o.Commit, func(editID string) error {
		src, err := c.getTrack(ctx, o.Package, editID, o.From)
		if err != nil {
			return err
		}
		latest := latestRelease(src.Releases)
		if latest == nil || len(latest.VersionCodes) == 0 {
			return fmt.Errorf("track %s has no release to promote", o.From)
		}
		dst, err := c.getTrack(ctx, o.Package, editID, o.To)
		if err != nil {
			return err
		}
		if err := refuseActiveRollout(dst); err != nil {
			return err
		}
		release := &androidpublisher.TrackRelease{
			Name:         latest.Name,
			Status:       o.Status,
			VersionCodes: append([]int64(nil), latest.VersionCodes...),
			ReleaseNotes: latest.ReleaseNotes,
		}
		report.ReleaseName = latest.Name
		report.VersionCodes = release.VersionCodes
		_, err = c.service.Edits.Tracks.Update(o.Package, editID, o.To,
			&androidpublisher.Track{Track: o.To, Releases: []*androidpublisher.TrackRelease{release}}).Context(ctx).Do()
		if err != nil {
			return fmt.Errorf("tracks.update %s: %w", o.To, err)
		}
		return nil
	})
	report.EditOutcome = outcome
	if err != nil {
		return report, err
	}
	return report, nil
}

// ─── rollout ─────────────────────────────────────────────────────────────

// Rollout actions.
const (
	RolloutSet      = "set"
	RolloutHalt     = "halt"
	RolloutComplete = "complete"
)

// RolloutOptions changes the staged rollout of one track.
type RolloutOptions struct {
	Package  string
	Track    string
	Action   string  // set|halt|complete
	Fraction float64 // 0<f<=1 for set; 1 completes the release
	Commit   bool
}

// RolloutReport describes a rollout change.
type RolloutReport struct {
	Package      string   `json:"package"`
	Track        string   `json:"track"`
	Action       string   `json:"action"`
	VersionCodes []int64  `json:"versionCodes"`
	FromStatus   string   `json:"fromStatus"`
	ToStatus     string   `json:"toStatus"`
	UserFraction *float64 `json:"userFraction,omitempty"`
	EditOutcome
}

// ChangeRollout updates the active release of a track. All other releases on
// the track are sent back unchanged so nothing else is dropped.
func (c *Client) ChangeRollout(ctx context.Context, o RolloutOptions) (*RolloutReport, error) {
	if o.Package == "" {
		return nil, fmt.Errorf("package is required")
	}
	if err := ValidateTrack(o.Track); err != nil {
		return nil, err
	}
	switch o.Action {
	case RolloutSet:
		if o.Fraction <= 0 || o.Fraction > 1 {
			return nil, fmt.Errorf("rollout fraction %.4f out of range (0, 1]", o.Fraction)
		}
	case RolloutHalt, RolloutComplete:
	default:
		return nil, fmt.Errorf("unknown rollout action %q", o.Action)
	}
	report := &RolloutReport{Package: o.Package, Track: o.Track, Action: o.Action}
	outcome, err := c.inEdit(ctx, o.Package, o.Commit, func(editID string) error {
		track, err := c.getTrack(ctx, o.Package, editID, o.Track)
		if err != nil {
			return err
		}
		var allowed []string
		switch o.Action {
		case RolloutSet:
			allowed = []string{StatusInProgress, StatusHalted, StatusDraft}
		case RolloutHalt:
			allowed = []string{StatusInProgress}
		case RolloutComplete:
			allowed = []string{StatusInProgress, StatusHalted}
		}
		var candidates []*androidpublisher.TrackRelease
		for _, r := range track.Releases {
			if r != nil && contains(allowed, r.Status) {
				candidates = append(candidates, r)
			}
		}
		target := latestRelease(candidates)
		if target == nil {
			return fmt.Errorf("track %s has no release in status %s; cannot %s the rollout", o.Track, strings.Join(allowed, "/"), o.Action)
		}
		report.VersionCodes = target.VersionCodes
		report.FromStatus = target.Status
		switch {
		case o.Action == RolloutHalt:
			target.Status = StatusHalted
		case o.Action == RolloutComplete, o.Fraction >= 1:
			target.Status = StatusCompleted
			target.UserFraction = 0
		default:
			target.Status = StatusInProgress
			target.UserFraction = o.Fraction
		}
		report.ToStatus = target.Status
		if target.UserFraction > 0 {
			fraction := target.UserFraction
			report.UserFraction = &fraction
		}
		_, err = c.service.Edits.Tracks.Update(o.Package, editID, o.Track, track).Context(ctx).Do()
		if err != nil {
			return fmt.Errorf("tracks.update %s: %w", o.Track, err)
		}
		return nil
	})
	report.EditOutcome = outcome
	if err != nil {
		return report, err
	}
	return report, nil
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}

// DeleteEdit deletes an open (uncommitted) edit; a missing edit is not an error.
// appctl always deletes its own uncommitted edits; this exists to clean up an
// edit a crashed run recorded.
func (c *Client) DeleteEdit(ctx context.Context, pkg, editID string) error {
	err := c.service.Edits.Delete(pkg, editID).Context(ctx).Do()
	if err != nil && isNotFound(err) {
		return nil
	}
	return err
}
