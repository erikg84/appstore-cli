package cmd

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/apperr"
)

var requiredTopics = []string{"release-android", "release-ios", "release-both", "signing-ios", "signing-android", "keystores", "versioning", "age-rating",
	"reviews", "history", "diagnose", "errors", "journal", "resume", "human-steps", "new-app-onboarding", "fleet-rollout", "troubleshooting-index", "limitations", "coverage", "frictions", "credentials"}

func TestHelpSystem(t *testing.T) {
	root := newRootCmd()
	for _, c := range treeCommands(root) {
		if !c.Runnable() {
			continue
		}
		p := pathOf(root, c)
		if _, ok := capSpecs[p]; !ok {
			t.Errorf("%s: no capabilities entry", p)
		}
		if len(longOf(c, p)) < 80 {
			t.Errorf("%s: no long help", p)
		}
		if n := len(handExamples(c, p)); n < 3 {
			t.Errorf("%s: %d written examples, need 3", p, n)
		}
		h := renderHelp(root, c)
		for _, sec := range []string{"EXAMPLES", "COMMON ERRORS", "EXIT CODES", "SIDE EFFECTS", "UNDO", "SEE ALSO", "FAILURE SCENARIO"} {
			if !strings.Contains(h, sec) {
				t.Errorf("%s: help lacks %s", p, sec)
			}
		}
		for _, e := range helpSpecs[p].Examples {
			assertRealCommand(t, root, e.Cmd)
		}
	}
	for p := range helpSpecs {
		if c, _, err := root.Find(strings.Fields(p)); err != nil || c == root || pathOf(root, c) != p {
			t.Errorf("helpSpec %q is not a command", p)
		}
	}
	// topics
	for _, id := range requiredTopics {
		tp, ok := helpTopics[id]
		if !ok || len(tp.Body()) < 40 {
			t.Errorf("missing or empty topic %s", id)
			continue
		}
		for _, line := range strings.Split(tp.Body(), "\n") {
			if strings.HasPrefix(line, "  appctl ") {
				cmdline := strings.TrimSpace(line)
				if i := regexp.MustCompile(`\s{3,}`).FindStringIndex(cmdline); i != nil {
					cmdline = cmdline[:i[0]]
				}
				cmdline = strings.Split(cmdline, " | ")[0]
				assertRealCommand(t, root, cmdline)
			}
		}
	}
	tbl, _, _, _ := runRootFull(t, newRootCmd(), "help", "release-both")
	if !strings.Contains(tbl, "release run") {
		t.Fatalf("help topic: %s", tbl)
	}
	out, _, _, _ := runRootFull(t, newRootCmd(), "guide", "sign", "ios", "-o", "json")
	if !strings.Contains(out, "EXAMPLES") {
		t.Fatalf("help command path: %s", out)
	}
	out, _, _, _ = runRootFull(t, newRootCmd(), "docs", "--json", "-o", "json")
	var env map[string]any
	if json.Unmarshal([]byte(out), &env) != nil {
		t.Fatalf("docs --json not JSON")
	}
	// every catalog code documents a fix and is in the manual
	manual := buildManual(root)
	for _, e := range apperr.Catalog() {
		if len(e.Fix) == 0 || strings.TrimSpace(e.Fix[0]) == "" {
			t.Errorf("%s has no documented fix", e.Code)
		}
		if !strings.Contains(manual, "### "+e.Code) {
			t.Errorf("%s missing from the manual", e.Code)
		}
	}
}

func checkGenerated(t *testing.T, rel, want string) {
	t.Helper()
	path := filepath.Join("..", "..", rel)
	if *update {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%s missing: regenerate with go test ./cli/cmd -run 'TestManualIsCurrent|TestCoverageAndFrictions' -update (%v)", rel, err)
	}
	if string(got) != want {
		t.Errorf("%s is stale: regenerate with go test ./cli/cmd -run 'TestManualIsCurrent|TestCoverageAndFrictions' -update", rel)
	}
}

func TestManualIsCurrent(t *testing.T) {
	checkGenerated(t, "docs/MANUAL.md", buildManual(newRootCmd()))
}

func testFuncs(t *testing.T) map[string]bool {
	have := map[string]bool{}
	re := regexp.MustCompile(`(?m)^func (Test\w+)\(`)
	_ = filepath.Walk(filepath.Join("..", ".."), func(p string, info os.FileInfo, err error) error {
		if err == nil && strings.HasSuffix(p, "_test.go") {
			raw, _ := os.ReadFile(p)
			for _, m := range re.FindAllStringSubmatch(string(raw), -1) {
				have[m[1]] = true
			}
		}
		return nil
	})
	return have
}

func TestCoverageAndFrictions(t *testing.T) {
	root := newRootCmd()
	have := testFuncs(t)
	platforms := map[string]int{}
	for _, r := range coverageMatrix {
		platforms[r.Platform]++
		assertRealCommand(t, root, r.Command)
		if !have[r.Test] {
			t.Errorf("coverage row %q names test %s which does not exist", r.Step, r.Test)
		}
		if r.Status != "codified" && r.Note == "" {
			t.Errorf("partial row %q needs a reason", r.Step)
		}
	}
	for _, p := range []string{"ANDROID", "IOS", "BOTH"} {
		if platforms[p] == 0 {
			t.Errorf("no %s rows", p)
		}
	}
	for _, f := range frictions {
		assertRealCommand(t, root, f.Command)
		if !have[f.Test] {
			t.Errorf("friction %d names test %s which does not exist", f.N, f.Test)
		}
	}
	if len(frictions) != 26 {
		t.Errorf("expected the 26 reported frictions, have %d", len(frictions))
	}
	checkGenerated(t, "docs/RELEASE-COVERAGE.md", coverageMarkdown())
	checkGenerated(t, "docs/KNOWN-FRICTIONS.md", frictionsMarkdown())
}
