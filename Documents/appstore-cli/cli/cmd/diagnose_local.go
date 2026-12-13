package cmd

import (
	"archive/zip"
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
)

func execCombined(ctx context.Context, timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		return string(out), fmt.Errorf("%s timed out after %s", name, timeout)
	}
	return string(out), err
}

func readAllStdin() ([]byte, error) { return io.ReadAll(os.Stdin) }

func (d *diagnoser) notMac(what string) (diagnoseCheck, bool) {
	if hostOS != "darwin" {
		return skipCheck(what + " is only checked on macOS (this host is " + hostOS + ")"), true
	}
	return diagnoseCheck{}, false
}

func (d *diagnoser) checkLocalTools() diagnoseCheck {
	if c, skip := d.notMac("the signing toolchain"); skip {
		return c
	}
	out, err := runLocal(d.ctx, "xcrun", "--find", "altool")
	ev := map[string]any{"xcrun": err == nil}
	if err != nil {
		low := strings.ToLower(out + err.Error())
		ev["detail"] = oneLine(out+" "+err.Error(), 160)
		if strings.Contains(low, "not found") || strings.Contains(low, "executable file") || strings.Contains(low, "no developer tools") {
			ev["xcrun"] = false
		}
		return failCheck("xcrun altool is not available", apperr.CodeAltoolNotFound, "Xcode command line tools / altool are missing, so IPA uploads cannot run",
			"Install Xcode (or `xcode-select --install`) and select it with `sudo xcode-select -s`.", ev, act("appctl errors "+apperr.CodeAltoolNotFound, "cause and fix"))
	}
	ev["altool"] = filepath.Base(strings.TrimSpace(out))
	return okCheck("xcrun and altool are present", ev)
}

var identityLine = regexp.MustCompile(`^\s*\d+\)\s+[0-9A-Fa-f]{40}\s+"([^"]+)"(.*)$`)

// parseIdentities returns identity NAMES only (never the SHA1 hash) and the
// ones flagged invalid with their reason.
func parseIdentities(out string) (valid []string, invalid []string) {
	sc := bufio.NewScanner(strings.NewReader(out))
	for sc.Scan() {
		m := identityLine.FindStringSubmatch(sc.Text())
		if m == nil {
			continue
		}
		name, rest := m[1], strings.TrimSpace(m[2])
		if strings.Contains(rest, "CSSMERR") {
			invalid = append(invalid, name+" "+rest)
		} else {
			valid = append(valid, name)
		}
	}
	return
}

func (d *diagnoser) checkLocalIdentities() diagnoseCheck {
	if c, skip := d.notMac("code-signing identities"); skip {
		return c
	}
	out, err := runLocal(d.ctx, "security", "find-identity", "-v", "-p", "codesigning")
	low := strings.ToLower(out + " " + fmt.Sprint(err))
	if strings.Contains(low, "errsecinternalcomponent") || strings.Contains(low, "user interaction is not allowed") {
		return failCheck("the keychain cannot be used for signing (locked or no UI session)", apperr.CodeIOSKeychainLocked, "the login keychain is locked or inaccessible from this session (errSecInternalComponent / user interaction is not allowed)",
			"Unlock it: security unlock-keychain ~/Library/Keychains/login.keychain-db (interactive), then `security set-key-partition-list` for codesign.", map[string]any{"detail": oneLine(out, 200)},
			act("appctl capabilities --playbook locked-keychain", "ordered steps"), act("appctl errors "+apperr.CodeIOSKeychainLocked, "cause and fix"))
	}
	if err != nil && out == "" {
		return warnCheck("`security find-identity` failed: "+oneLine(err.Error(), 120), "the local signing identities could not be listed", "Run `security find-identity -v -p codesigning` in a normal Terminal session.", map[string]any{"error": oneLine(err.Error(), 160)})
	}
	valid, _ := parseIdentities(out)
	// A second listing without -v shows identities that are present but invalid (expired...).
	all, _ := runLocal(d.ctx, "security", "find-identity", "-p", "codesigning")
	_, invalid := parseIdentities(all)
	sort.Strings(valid)
	dist := 0
	for _, n := range valid {
		if strings.Contains(n, "Distribution") {
			dist++
		}
	}
	ev := map[string]any{"valid_identities": valid, "invalid_identities": invalid, "distribution_identities": dist}
	if ev["valid_identities"] == nil || len(valid) == 0 {
		ev["valid_identities"] = []string{}
	}
	if invalid == nil {
		ev["invalid_identities"] = []string{}
	}
	switch {
	case dist == 0:
		reason := "no valid Apple Distribution identity is installed"
		if len(invalid) > 0 {
			reason += "; present but invalid: " + invalid[0]
		}
		c := warnCheck(reason, "no usable Distribution signing identity (with private key) in this machine's keychain: iOS archives cannot be signed HERE (fine if signing happens on another host or in CI)", "Import the Distribution certificate + private key (.p12) or create a new one in Xcode (Settings > Accounts > Manage Certificates).", ev,
			act("appctl signing certs list", "certificates known to App Store Connect"), act("appctl errors "+apperr.CodeIOSNoDistIdentity, "cause and fix"))
		c.ErrorCode = apperr.CodeIOSNoDistIdentity
		return c
	case len(invalid) > 0:
		return warnCheck(fmt.Sprintf("%d Distribution identity(ies) valid; %d identity(ies) present but invalid: %s", dist, len(invalid), invalid[0]), "an expired or invalid signing identity is still installed, which can make Xcode pick the wrong one",
			"Remove the invalid identity from the keychain (Keychain Access).", ev)
	}
	return okCheck(fmt.Sprintf("%d valid identity(ies), %d Distribution", len(valid), dist), ev)
}

func (d *diagnoser) checkLocalKeychain() diagnoseCheck {
	if c, skip := d.notMac("the keychain state"); skip {
		return c
	}
	out, err := runLocal(d.ctx, "security", "default-keychain")
	path := strings.Trim(strings.TrimSpace(out), `"`)
	if err != nil || path == "" {
		return warnCheck("no default keychain could be determined", "the default keychain is not set or not accessible from this session", "Run `security default-keychain -s ~/Library/Keychains/login.keychain-db`.", map[string]any{"detail": oneLine(out, 120)})
	}
	info, ierr := runLocal(d.ctx, "security", "show-keychain-info", path)
	low := strings.ToLower(info + " " + fmt.Sprint(ierr))
	ev := map[string]any{"default_keychain": filepath.Base(path)}
	if strings.Contains(low, "user interaction is not allowed") || strings.Contains(low, "errsecinternalcomponent") || strings.Contains(low, "locked") {
		ev["locked"] = true
		return failCheck("the default keychain "+filepath.Base(path)+" is locked or inaccessible", apperr.CodeIOSKeychainLocked, "the default keychain is locked or the session has no UI access, so codesign fails (errSecInternalComponent)",
			"Unlock it interactively (security unlock-keychain), or run the build from a logged-in GUI session.", ev, act("appctl capabilities --playbook locked-keychain", "ordered steps"), act("appctl errors "+apperr.CodeIOSKeychainLocked, "cause and fix"))
	}
	ev["locked"] = false
	return okCheck("the default keychain "+filepath.Base(path)+" looks unlocked", ev)
}

// checkIPASigner extracts the .ipa to a temp dir and asks codesign for the signer authority (macOS, --deep).
func (d *diagnoser) checkIPASigner() diagnoseCheck {
	if d.ipa == "" {
		return skipCheck("pass --ipa FILE to check the signer authority")
	}
	if c, skip := d.notMac("the signer authority"); skip {
		return c
	}
	dir, err := os.MkdirTemp("", "appctl-ipa-")
	if err != nil {
		return warnCheck("cannot create a temp dir: "+err.Error(), "the archive could not be unpacked for codesign", "Check free disk space and permissions of the temp directory.", nil)
	}
	defer os.RemoveAll(dir)
	app, err := unzipApp(d.ipa, dir)
	if err != nil {
		return warnCheck("cannot unpack the archive: "+oneLine(err.Error(), 120), "the archive could not be unpacked for codesign", "Re-export the archive.", nil)
	}
	out, err := runLocal(d.ctx, "codesign", "-dvv", app)
	authorities := []string{}
	team := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(line, "Authority="):
			authorities = append(authorities, strings.TrimPrefix(line, "Authority="))
		case strings.HasPrefix(line, "TeamIdentifier="):
			team = strings.TrimPrefix(line, "TeamIdentifier=")
		}
	}
	ev := map[string]any{"authority": authorities, "team_identifier": team}
	if err != nil && len(authorities) == 0 {
		return failCheck("codesign could not read the signature: "+oneLine(out, 120), apperr.CodeIOSProfileMismatch, "the archive's main executable is unsigned or the signature is damaged", "Re-export the archive with signing enabled.", ev)
	}
	if len(authorities) == 0 || !strings.Contains(authorities[0], "Distribution") {
		return warnCheck("the signer is not an Apple Distribution identity: "+orDash(strings.Join(authorities, " > ")), "the archive is signed with a non-distribution identity (App Store rejects it)", "Re-export with method app-store-connect.", ev)
	}
	return okCheck("signed by "+authorities[0], ev)
}

// unzipApp unpacks Payload/*.app of an ipa into dir (zip-slip safe, size capped) and returns the .app path.
func unzipApp(ipa, dir string) (string, error) {
	zr, err := zip.OpenReader(ipa)
	if err != nil {
		return "", err
	}
	defer zr.Close()
	const maxTotal = 4 << 30
	var total int64
	app := ""
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "Payload/") {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(f.Name))
		if !strings.HasPrefix(target, filepath.Clean(dir)+string(os.PathSeparator)) {
			return "", fmt.Errorf("unsafe path in archive: %s", f.Name)
		}
		if parts := strings.Split(f.Name, "/"); len(parts) >= 2 && strings.HasSuffix(parts[1], ".app") && app == "" {
			app = filepath.Join(dir, "Payload", parts[1])
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(target, 0o755); err != nil {
				return "", err
			}
			continue
		}
		total += int64(f.UncompressedSize64)
		if total > maxTotal {
			return "", fmt.Errorf("archive larger than %d bytes", int64(maxTotal))
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return "", err
		}
		rc, err := f.Open()
		if err != nil {
			return "", err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, f.Mode()|0o600)
		if err != nil {
			rc.Close()
			return "", err
		}
		_, err = io.Copy(out, rc)
		rc.Close()
		out.Close()
		if err != nil {
			return "", err
		}
	}
	if app == "" {
		return "", fmt.Errorf("no Payload/*.app in the archive")
	}
	return app, nil
}
