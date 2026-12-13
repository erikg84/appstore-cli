// Package altool uploads iOS builds to App Store Connect by driving Apple's
// `xcrun altool`. App Store Connect has no REST endpoint for the binary
// itself, so altool (shipped with Xcode) performs the delivery. The key is
// never printed and never copied: newer altool takes the .p8 path directly.
package altool

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
)

// Runner executes a command; tests replace it.
type Runner func(ctx context.Context, name string, args ...string) (stdout, stderr string, err error)

// ExecRunner runs a real process.
func ExecRunner(ctx context.Context, name string, args ...string) (string, string, error) {
	var out, errBuf bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Stdout, cmd.Stderr = &out, &errBuf
	err := cmd.Run()
	return out.String(), errBuf.String(), err
}

// Options describes one delivery.
type Options struct {
	File     string
	KeyID    string
	IssuerID string
	KeyFile  string
	// Validate runs --validate-app (checks the build with Apple, delivers nothing).
	Validate bool
	Runner   Runner
	// GOOS and Home are overridable for tests.
	GOOS string
	Home string
	Env  func(string) string
}

// Result is what altool reported.
type Result struct {
	Action  string   `json:"action"` // upload|validate
	File    string   `json:"file"`
	Command []string `json:"command"` // redacted: credential values replaced
	Output  string   `json:"output,omitempty"`
}

// keySearchDirs are where altool looks for AuthKey_<id>.p8 when it cannot
// be given the file path directly (see `xcrun altool --help`).
func keySearchDirs(home string, env func(string) string) []string {
	dirs := []string{"./private_keys", filepath.Join(home, "private_keys"),
		filepath.Join(home, ".private_keys"), filepath.Join(home, ".appstoreconnect", "private_keys")}
	if d := env("API_PRIVATE_KEYS_DIR"); d != "" {
		dirs = append(dirs, d)
	}
	return dirs
}

var apiKeyFlagRE = regexp.MustCompile(`--api-key\s+<`)

// buildArgs derives the altool argument list from its own --help text so it
// follows Apple's flag spelling (--api-key vs the older --apiKey) and the
// availability of --p8-file-path.
func buildArgs(help string, o Options, home string, env func(string) string) (args []string, redacted []string, err error) {
	verb := "--upload-app"
	if o.Validate {
		verb = "--validate-app"
	}
	keyFlag, issuerFlag := "--apiKey", "--apiIssuer"
	if apiKeyFlagRE.MatchString(help) {
		keyFlag, issuerFlag = "--api-key", "--api-issuer"
	}
	args = []string{"altool", verb, "-f", o.File, "-t", "ios", keyFlag, o.KeyID, issuerFlag, o.IssuerID}
	redacted = append([]string(nil), args...)
	redacted[7], redacted[9] = "<key-id>", "<issuer-id>"
	if strings.Contains(help, "--p8-file-path") {
		args = append(args, "--p8-file-path", o.KeyFile)
		redacted = append(redacted, "--p8-file-path", "<key-file>")
		return args, redacted, nil
	}
	want := "AuthKey_" + o.KeyID + ".p8"
	for _, dir := range keySearchDirs(home, env) {
		if _, statErr := os.Stat(filepath.Join(dir, want)); statErr == nil {
			return args, redacted, nil
		}
	}
	return nil, nil, fmt.Errorf("this altool cannot take a key path and %s is not in any of its key folders (%s); "+
		"place or symlink the key there (do not paste it anywhere)", want, strings.Join(keySearchDirs(home, env), ", "))
}

// CheckIPA does cheap local validation: the file exists and looks like an app archive.
func CheckIPA(path string) error {
	if strings.ToLower(filepath.Ext(path)) != ".ipa" {
		return fmt.Errorf("%s is not an .ipa", path)
	}
	zr, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("%s is not a valid .ipa (zip): %w", path, err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if strings.HasPrefix(f.Name, "Payload/") && strings.HasSuffix(f.Name, ".app/Info.plist") {
			return nil
		}
	}
	return fmt.Errorf("%s has no Payload/<name>.app/Info.plist (not an iOS app archive)", path)
}

// Plan returns the redacted command that Run would execute, after the same
// local checks (IPA, key file, altool availability), without delivering anything.
func Plan(ctx context.Context, o Options) (*Result, error) {
	res, _, err := prepare(ctx, o)
	return res, err
}

func prepare(ctx context.Context, o Options) (*Result, []string, error) {
	if o.Runner == nil {
		o.Runner = ExecRunner
	}
	if o.Env == nil {
		o.Env = os.Getenv
	}
	if o.GOOS == "" {
		o.GOOS = runtime.GOOS
	}
	if o.Home == "" {
		o.Home, _ = os.UserHomeDir()
	}
	if o.GOOS != "darwin" {
		return nil, nil, errors.New("Apple uploads need macOS with Xcode (xcrun altool)")
	}
	if o.File == "" || o.KeyID == "" || o.IssuerID == "" || o.KeyFile == "" {
		return nil, nil, errors.New("IPA file, ASC_KEY_ID, ASC_ISSUER_ID and ASC_KEY_FILE are all required")
	}
	if err := CheckIPA(o.File); err != nil {
		return nil, nil, err
	}
	if _, err := os.Stat(o.KeyFile); err != nil {
		return nil, nil, fmt.Errorf("ASC_KEY_FILE is not readable: %w", pathless(err))
	}
	help, helpErr, err := o.Runner(ctx, "xcrun", "altool", "--help")
	if err != nil && strings.TrimSpace(help+helpErr) == "" {
		return nil, nil, fmt.Errorf("xcrun altool is unavailable (install Xcode command line tools): %w", err)
	}
	args, redacted, err := buildArgs(help+"\n"+helpErr, o, o.Home, o.Env)
	if err != nil {
		return nil, nil, err
	}
	action := "upload"
	if o.Validate {
		action = "validate"
	}
	return &Result{Action: action, File: o.File, Command: append([]string{"xcrun"}, redacted...)}, args, nil
}

// pathless drops the file path from *PathError so the key location is not echoed.
func pathless(err error) error {
	var pe *os.PathError
	if errors.As(err, &pe) {
		return pe.Err
	}
	return err
}

// Run delivers (or validates) the IPA. This is a real App Store Connect
// mutation unless Validate is set.
func Run(ctx context.Context, o Options) (*Result, error) {
	res, args, err := prepare(ctx, o)
	if err != nil {
		return nil, err
	}
	runner := o.Runner
	if runner == nil {
		runner = ExecRunner
	}
	stdout, stderr, runErr := runner(ctx, "xcrun", args...)
	res.Output = tail(strings.TrimSpace(stdout+"\n"+stderr), 40)
	if runErr != nil {
		return res, fmt.Errorf("altool %s failed: %v\n%s", res.Action, runErr, res.Output)
	}
	if strings.Contains(strings.ToUpper(res.Output), "ERROR:") {
		return res, fmt.Errorf("altool %s reported errors:\n%s", res.Action, res.Output)
	}
	return res, nil
}

func tail(text string, lines int) string {
	parts := strings.Split(text, "\n")
	if len(parts) > lines {
		parts = parts[len(parts)-lines:]
	}
	return strings.Join(parts, "\n")
}
