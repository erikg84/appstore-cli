package project

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/dallaslabs/appctl/core/config"
)

var (
	reAppID    = regexp.MustCompile(`applicationId\s*=?\s*"([^"]+)"`)
	reGradleKS = regexp.MustCompile(`gradleProperty\("([A-Z0-9_]+?)_KEYSTORE"\)`)
	reTeam     = regexp.MustCompile(`DEVELOPMENT_TEAM\s*=\s*([A-Z0-9]{10})`)
	reTeamX    = regexp.MustCompile(`(?m)^\s*TEAM_ID\s*=\s*([A-Z0-9]{10})`)
	reBundleP  = regexp.MustCompile(`PRODUCT_BUNDLE_IDENTIFIER\s*=\s*"?([A-Za-z0-9.\-]+)"?;`)
)

var skipDirs = map[string]bool{"build": true, "node_modules": true, ".git": true, "Pods": true, ".gradle": true, "DerivedData": true, ".idea": true}

func walk(root string, depth int, fn func(rel string, dir bool) bool) {
	base := strings.Count(root, string(filepath.Separator))
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && (skipDirs[d.Name()] || strings.Count(p, string(filepath.Separator))-base > depth) {
			return filepath.SkipDir
		}
		rel, _ := filepath.Rel(root, p)
		if !fn(rel, d.IsDir()) {
			return filepath.SkipAll
		}
		return nil
	})
}

// GitRemote returns origin's URL ("" when none).
func GitRemote(repo string) string {
	cmd := exec.Command("git", "-C", repo, "remote", "get-url", "origin")
	var out bytes.Buffer
	cmd.Stdout = &out
	if cmd.Run() != nil {
		return ""
	}
	return strings.TrimSpace(out.String())
}

// IsOwnerRemote is true for the owner's repos (github erikg84/*), the only
// remotes appctl may push to. OpenTrade and any other remote are never pushed.
func IsOwnerRemote(url string) bool {
	return strings.Contains(url, "github.com:erikg84/") || strings.Contains(url, "github.com/erikg84/")
}

// Scan discovers the profile facts of the repo at path. It only reads files.
func Scan(repo string) config.Profile {
	p := config.Profile{Repos: map[string]string{"*": repo}}
	if remote := GitRemote(repo); remote != "" {
		p.OwnerRepo = IsOwnerRemote(remote)
	}
	if _, err := os.Stat(filepath.Join(repo, "CHANGELOG.md")); err == nil {
		p.Changelog = "CHANGELOG.md"
	}
	// Android: the module whose gradle file applies the application plugin.
	var android *config.AndroidProfile
	walk(repo, 3, func(rel string, dir bool) bool {
		if dir || !(strings.HasSuffix(rel, "build.gradle.kts") || strings.HasSuffix(rel, "build.gradle")) {
			return true
		}
		b, _ := os.ReadFile(filepath.Join(repo, rel))
		text := string(b)
		if !(strings.Contains(text, "com.android.application") || strings.Contains(text, "android.application") || reAppID.MatchString(text)) || !reCode.MatchString(text) {
			return true
		}
		mod := filepath.Dir(rel)
		android = &config.AndroidProfile{Module: filepath.ToSlash(mod), GradleFile: filepath.ToSlash(rel),
			BuildTask:   ":" + strings.ReplaceAll(filepath.ToSlash(mod), "/", ":") + ":bundleRelease",
			AABPath:     filepath.ToSlash(filepath.Join(mod, "build/outputs/bundle/release", filepath.Base(mod)+"-release.aab")),
			SigningMode: "gradle-properties"}
		if strings.Contains(text, "keystore.properties") {
			android.SigningMode, android.SigningPropsFile = "keystore.properties", filepath.ToSlash(filepath.Join(mod, "keystore.properties"))
		}
		if m := reGradleKS.FindStringSubmatch(text); m != nil {
			android.PropPrefix = m[1]
			android.Keystore.PasswordEnv = []string{m[1] + "_STORE_PASSWORD"}
			android.Keystore.KeyPasswordEnv = []string{m[1] + "_KEY_PASSWORD"}
		}
		android.Keystore.Alias = "upload"
		return false
	})
	if android != nil {
		android.ChangelogDir = "fastlane/metadata/android/en-US/changelogs"
		p.Android = android
	}
	// iOS: first .xcodeproj (outside Pods), shared scheme, xcconfig, team id.
	ios := &config.IOSProfile{Configuration: "Release"}
	found := false
	walk(repo, 3, func(rel string, dir bool) bool {
		switch {
		case dir && strings.HasSuffix(rel, ".xcodeproj") && !found:
			found = true
			ios.Project = filepath.ToSlash(rel)
			ios.PbxprojFile = filepath.ToSlash(filepath.Join(rel, "project.pbxproj"))
			schemes, _ := filepath.Glob(filepath.Join(repo, rel, "xcshareddata", "xcschemes", "*.xcscheme"))
			if len(schemes) > 0 {
				ios.Scheme = strings.TrimSuffix(filepath.Base(schemes[0]), ".xcscheme")
			} else {
				ios.Scheme = strings.TrimSuffix(filepath.Base(rel), ".xcodeproj")
			}
			return true
		case dir && strings.HasSuffix(rel, ".xcworkspace") && !strings.Contains(rel, ".xcodeproj") && ios.Workspace == "":
			ios.Workspace = filepath.ToSlash(rel)
		case !dir && filepath.Base(rel) == "Config.xcconfig" && ios.XcconfigFile == "":
			ios.XcconfigFile = filepath.ToSlash(rel)
		}
		return true
	})
	if found {
		if b, err := os.ReadFile(filepath.Join(repo, ios.PbxprojFile)); err == nil {
			if m := reTeam.FindStringSubmatch(string(b)); m != nil {
				ios.TeamID = m[1]
			}
			if m := reBundleP.FindStringSubmatch(string(b)); m != nil && !strings.Contains(m[1], "Tests") {
				ios.BundleID = m[1]
			}
		}
		if b, err := os.ReadFile(filepath.Join(repo, ios.XcconfigFile)); err == nil && ios.XcconfigFile != "" {
			if _, _, bid := ReadXcconfig(string(b)); bid != "" {
				ios.BundleID = bid
			}
			if ios.TeamID == "" {
				if m := reTeamX.FindStringSubmatch(string(b)); m != nil {
					ios.TeamID = m[1]
				}
			}
		}
		ios.ReleaseNotesFile = "fastlane/metadata/en-US/release_notes.txt"
		p.IOS = ios
	}
	return p
}

// Merge fills the empty fields of base from scanned (base wins on conflict).
func Merge(base, scanned config.Profile) config.Profile {
	if base.Repos == nil {
		base.Repos = scanned.Repos
	}
	if base.Changelog == "" {
		base.Changelog = scanned.Changelog
	}
	if scanned.Android != nil {
		if base.Android == nil {
			base.Android = scanned.Android
		} else {
			a, s := base.Android, scanned.Android
			fill := func(dst *string, v string) {
				if *dst == "" {
					*dst = v
				}
			}
			fill(&a.Module, s.Module)
			fill(&a.BuildTask, s.BuildTask)
			fill(&a.GradleFile, s.GradleFile)
			fill(&a.AABPath, s.AABPath)
			fill(&a.SigningMode, s.SigningMode)
			fill(&a.SigningPropsFile, s.SigningPropsFile)
			fill(&a.PropPrefix, s.PropPrefix)
			fill(&a.ChangelogDir, s.ChangelogDir)
			fill(&a.Keystore.Alias, s.Keystore.Alias)
			if len(a.Keystore.PasswordEnv) == 0 {
				a.Keystore.PasswordEnv, a.Keystore.KeyPasswordEnv = s.Keystore.PasswordEnv, s.Keystore.KeyPasswordEnv
			}
		}
	}
	if scanned.IOS != nil {
		if base.IOS == nil {
			base.IOS = scanned.IOS
		} else {
			a, s := base.IOS, scanned.IOS
			for _, pair := range [][2]*string{{&a.Project, &s.Project}, {&a.Workspace, &s.Workspace}, {&a.Scheme, &s.Scheme}, {&a.Configuration, &s.Configuration},
				{&a.BundleID, &s.BundleID}, {&a.TeamID, &s.TeamID}, {&a.XcconfigFile, &s.XcconfigFile}, {&a.PbxprojFile, &s.PbxprojFile}, {&a.ReleaseNotesFile, &s.ReleaseNotesFile}} {
				if *pair[0] == "" {
					*pair[0] = *pair[1]
				}
			}
		}
	}
	return base
}

// GradleAppID returns the applicationId declared in a gradle file ("" when absent).
func GradleAppID(text string) string {
	if m := reAppID.FindStringSubmatch(text); m != nil {
		return m[1]
	}
	return ""
}
