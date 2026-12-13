package cmd

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/altool"
	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/play"
)

// Seams for tests: the real constructors read credentials from the environment.
var (
	newASCClient  = ascClient
	newPlayClient = func() (*play.Client, error) { return playClient() }
	tuneAltool    = func(*altool.Options) {}
)

// releaseOutput is the common result of the release commands (upload,
// promote, rollout, submit). Mode says how far the command went.
type releaseOutput struct {
	Action  string `json:"action"`
	Store   string `json:"store"`
	App     string `json:"app,omitempty"`
	Mode    string `json:"mode"` // dry-run | not-committed | committed | uploaded | validated | submitted
	Summary string `json:"summary"`
	Details any    `json:"details,omitempty"`
}

func printRelease(out releaseOutput) error {
	setMode(envMode(out.Mode))
	return render(out, func() {
		fmt.Printf("%s [%s] %s\n", strings.ToUpper(out.Mode), out.Store, out.Summary)
	})
}

// resolveAppRef maps an alias, Play package or App Store Connect id to a
// configured app. An unknown dotted name is treated as a raw Play package.
func resolveAppRef(ref string) (string, config.App, error) {
	if app, ok := config.Apps[ref]; ok {
		setApp(ref)
		return ref, app, nil
	}
	for alias, app := range config.Apps {
		if (app.PlayPackage != "" && app.PlayPackage == ref) || (app.ASCAppID != "" && app.ASCAppID == ref) {
			setApp(alias)
			return alias, app, nil
		}
	}
	if strings.Contains(ref, ".") {
		setApp(ref)
		return ref, config.App{PlayPackage: ref}, nil
	}
	return "", config.App{}, apperr.Newf(apperr.CodeUnknownApp, "unknown app %q (use an alias from `appctl apps`, a Play package or an App Store Connect id)", ref)
}

// requirePlayPackage returns the Play package of an app or a clear error.
func requirePlayPackage(ref string) (string, string, error) {
	alias, app, err := resolveAppRef(ref)
	if err != nil {
		return "", "", err
	}
	if app.PlayPackage == "" {
		return "", "", apperr.Newf(apperr.CodeNoPlayPackage, "app %q has no Google Play package", alias)
	}
	return alias, app.PlayPackage, nil
}

// normalizeReleaseStore accepts google|android and apple|ios.
func normalizeReleaseStore(value string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "google", "android", "play":
		return "google", nil
	case "apple", "ios", "app-store":
		return "apple", nil
	case "":
		return "", nil
	}
	return "", apperr.Usage("invalid store %q (expected google or apple)", value)
}

// loadText returns inline text or the contents of a file (not both).
func loadText(inline, file, inlineFlag, fileFlag string) (string, error) {
	if inline != "" && file != "" {
		return "", apperr.Usage("use either --%s or --%s, not both", inlineFlag, fileFlag)
	}
	if file != "" {
		raw, err := os.ReadFile(file)
		if err != nil {
			return "", err
		}
		return strings.TrimRight(string(raw), "\r\n\t "), nil
	}
	return strings.TrimRight(inline, "\r\n\t "), nil
}

func noServer(name string) error {
	if serverAddr != "" {
		return apperr.Newf(apperr.CodeServerUnsupported, "%s does not support --server; run it directly", name)
	}
	return nil
}

func defaultTimeout(d time.Duration) time.Duration {
	if d <= 0 {
		return 60 * time.Minute
	}
	return d
}

// uploadSummary is the local view of a bundle shown by --dry-run.
type uploadSummary struct {
	Package     string `json:"package"`
	Track       string `json:"track"`
	Status      string `json:"status"`
	ReleaseName string `json:"releaseName,omitempty"`
	VersionCode int64  `json:"versionCode"`
	NotesLang   string `json:"notesLanguage,omitempty"`
}
