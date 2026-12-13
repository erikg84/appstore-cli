// Package project reads and edits the version sources of an app repo and
// discovers its build profile by scanning the files (gradle, xcode, fastlane).
package project

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
)

// Versions is what the repo declares (not what a store has).
type Versions struct {
	AndroidCode int64             `json:"android_version_code,omitempty"`
	AndroidName string            `json:"android_version_name,omitempty"`
	IOSVersion  string            `json:"ios_marketing_version,omitempty"`
	IOSBuild    string            `json:"ios_build,omitempty"`
	Sources     map[string]string `json:"sources,omitempty"` // which file each value came from (repo relative)
}

var (
	reCode    = regexp.MustCompile(`(versionCode\s*=?\s*)(\d+)`)
	reName    = regexp.MustCompile(`(versionName\s*=?\s*)"([^"]*)"`)
	reMarkX   = regexp.MustCompile(`(?m)^(\s*MARKETING_VERSION\s*=\s*)([^\s;/]+)`)
	reBuildX  = regexp.MustCompile(`(?m)^(\s*CURRENT_PROJECT_VERSION\s*=\s*)([^\s;/]+)`)
	reMarkP   = regexp.MustCompile(`(MARKETING_VERSION\s*=\s*)"?([^";\s]+)"?;`)
	reBuildP  = regexp.MustCompile(`(CURRENT_PROJECT_VERSION\s*=\s*)"?([^";\s]+)"?;`)
	reBundleX = regexp.MustCompile(`(?m)^\s*PRODUCT_BUNDLE_IDENTIFIER\s*=\s*([^\s;]+)`)
)

// ReadGradleVersions parses versionCode/versionName out of a gradle file's text.
func ReadGradleVersions(text string) (code int64, name string, err error) {
	m := reCode.FindStringSubmatch(text)
	if m == nil {
		return 0, "", fmt.Errorf("no versionCode found")
	}
	code, _ = strconv.ParseInt(m[2], 10, 64)
	if n := reName.FindStringSubmatch(text); n != nil {
		name = n[2]
	} else {
		return 0, "", fmt.Errorf("no versionName found")
	}
	return code, name, nil
}

// EditGradleVersions rewrites versionCode/versionName keeping the file's formatting.
func EditGradleVersions(text string, code int64, name string) (string, error) {
	if !reCode.MatchString(text) || !reName.MatchString(text) {
		return "", fmt.Errorf("versionCode/versionName not found in the gradle file")
	}
	text = reCode.ReplaceAllString(text, fmt.Sprintf("${1}%d", code))
	return reName.ReplaceAllString(text, fmt.Sprintf(`${1}"%s"`, name)), nil
}

// ReadXcconfig returns marketing version and build from an xcconfig's text ("" when absent).
func ReadXcconfig(text string) (version, build, bundleID string) {
	if m := reMarkX.FindStringSubmatch(text); m != nil {
		version = m[2]
	}
	if m := reBuildX.FindStringSubmatch(text); m != nil {
		build = m[2]
	}
	if m := reBundleX.FindStringSubmatch(text); m != nil {
		bundleID = m[1]
	}
	return
}

// EditXcconfig sets MARKETING_VERSION / CURRENT_PROJECT_VERSION; errors when neither exists.
func EditXcconfig(text, version, build string) (string, error) {
	if !reMarkX.MatchString(text) && !reBuildX.MatchString(text) {
		return "", fmt.Errorf("no MARKETING_VERSION / CURRENT_PROJECT_VERSION in the xcconfig")
	}
	if version != "" {
		text = reMarkX.ReplaceAllString(text, "${1}"+version)
	}
	if build != "" {
		text = reBuildX.ReplaceAllString(text, "${1}"+build)
	}
	return text, nil
}

// ReadPbxproj returns the first MARKETING_VERSION / CURRENT_PROJECT_VERSION in a project file.
func ReadPbxproj(text string) (version, build string) {
	if m := reMarkP.FindStringSubmatch(text); m != nil {
		version = m[2]
	}
	if m := reBuildP.FindStringSubmatch(text); m != nil {
		build = m[2]
	}
	return
}

// EditPbxproj rewrites every occurrence; ok is false when the project holds none.
func EditPbxproj(text, version, build string) (out string, ok bool) {
	ok = reMarkP.MatchString(text) || reBuildP.MatchString(text)
	if version != "" {
		text = reMarkP.ReplaceAllString(text, "${1}"+version+";")
	}
	if build != "" {
		text = reBuildP.ReplaceAllString(text, "${1}"+build+";")
	}
	return text, ok
}

func readFile(repo, rel string) (string, bool) {
	if rel == "" {
		return "", false
	}
	b, err := os.ReadFile(filepath.Join(repo, rel))
	return string(b), err == nil
}

// Read collects the repo's declared versions using the profile's file paths.
func Read(repo, gradleFile, xcconfig, pbxproj string) (Versions, []string) {
	v := Versions{Sources: map[string]string{}}
	var problems []string
	if gradleFile != "" {
		if text, ok := readFile(repo, gradleFile); !ok {
			problems = append(problems, "cannot read "+gradleFile)
		} else if c, n, err := ReadGradleVersions(text); err != nil {
			problems = append(problems, gradleFile+": "+err.Error())
		} else {
			v.AndroidCode, v.AndroidName = c, n
			v.Sources["android"] = gradleFile
		}
	}
	if text, ok := readFile(repo, xcconfig); ok {
		if ver, b, _ := ReadXcconfig(text); ver != "" || b != "" {
			v.IOSVersion, v.IOSBuild, v.Sources["ios"] = ver, b, xcconfig
		}
	}
	if v.IOSVersion == "" && v.IOSBuild == "" {
		if text, ok := readFile(repo, pbxproj); ok {
			if ver, b := ReadPbxproj(text); ver != "" || b != "" {
				v.IOSVersion, v.IOSBuild, v.Sources["ios"] = ver, b, pbxproj
			}
		}
	}
	return v, problems
}
