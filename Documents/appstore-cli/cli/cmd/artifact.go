package cmd

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"

	"github.com/dallaslabs/appctl/core/altool"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/dallaslabs/appctl/core/journal"
	"github.com/dallaslabs/appctl/core/play"
)

// fileArtifact describes a build file for the journal: base name, size and
// SHA-256 only (never the directory).
func fileArtifact(path string) *journal.Artifact {
	a := &journal.Artifact{Name: filepath.Base(path)}
	f, err := os.Open(path)
	if err != nil {
		return a
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err == nil {
		a.SHA256, a.Size = hex.EncodeToString(h.Sum(nil)), n
	}
	return a
}

// recordAAB notes an Android bundle and what its manifest declares.
func recordAAB(path string, info play.BundleInfo) {
	a := fileArtifact(path)
	a.Package, a.VersionName, a.VersionCode = info.Package, info.VersionName, info.VersionCode
	// The signing certificate fingerprint lets `appctl diagnose` compare a
	// failing bundle with the one that last uploaded successfully.
	if signers, err := play.ReadBundleSigners(path); err == nil && len(signers) > 0 {
		a.SignerSHA1, a.SignerSHA256 = signers[0].SHA1, signers[0].SHA256
	}
	cur.artifact = a
}

// recordIPA notes an iOS archive and what its Info.plist declares.
func recordIPA(path string) {
	a := fileArtifact(path)
	if info, err := altool.ReadIPAInfo(path); err == nil {
		a.Package, a.VersionName, a.BuildVersion = info.BundleID, info.Version, info.Build
	}
	cur.artifact = a
}

// envMode maps a release command's mode word onto the envelope mode.
func envMode(releaseMode string) string {
	switch releaseMode {
	case "dry-run":
		return envelope.ModeDryRun
	case "not-committed", "validated":
		return envelope.ModeValidate
	case "committed", "uploaded", "submitted":
		return envelope.ModeApplied
	}
	return envelope.ModeRead
}

// attemptMode is the mode a failed mutating command was attempting.
func attemptMode(yes, dryRun bool) string {
	switch {
	case dryRun:
		return envelope.ModeDryRun
	case yes:
		return envelope.ModeApplied
	}
	return envelope.ModeValidate
}
