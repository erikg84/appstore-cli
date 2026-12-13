package apperr

import (
	"regexp"
	"sort"
	"strings"
	"sync"
)

// Entry is one catalog record. The catalog order is the match priority:
// the first matching entry wins, so specific entries precede generic ones.
type Entry struct {
	Code        string       `json:"code"`
	Category    Category     `json:"category"`
	ExitCode    int          `json:"exit_code"`
	Store       string       `json:"store,omitempty"` // apple | google | local | "" (any)
	Summary     string       `json:"summary"`
	Cause       string       `json:"cause"`
	Confirm     []string     `json:"how_to_confirm"`
	Fix         []string     `json:"fix_steps"`
	Hint        string       `json:"hint"`
	NextActions []NextAction `json:"next_actions"`
	Retryable   bool         `json:"retryable"`
	Example     string       `json:"example_upstream_text,omitempty"`
	Related     []string     `json:"related_codes,omitempty"`

	// Matching: any regexp in Match hits (case-insensitive), optionally
	// restricted to HTTPStatuses / [StatusMin,StatusMax]. An entry with no
	// Match matches on status alone.
	Match        []string `json:"match_patterns"`
	HTTPStatuses []int    `json:"http_statuses,omitempty"`
	StatusMin    int      `json:"http_status_min,omitempty"`
	StatusMax    int      `json:"http_status_max,omitempty"`

	extract func(text string) (detail string, fields map[string]string)
	re      []*regexp.Regexp
}

var (
	catalogOnce sync.Once
	catalogList []*Entry
	catalogMap  map[string]*Entry
)

func loadCatalog() {
	catalogOnce.Do(func() {
		catalogList = buildCatalog()
		catalogMap = map[string]*Entry{}
		for _, e := range catalogList {
			e.ExitCode = e.Category.ExitCode()
			for _, p := range e.Match {
				e.re = append(e.re, regexp.MustCompile("(?i)"+p))
			}
			if e.Hint == "" && len(e.Fix) > 0 {
				e.Hint = e.Fix[0]
			}
			if _, dup := catalogMap[e.Code]; dup {
				panic("apperr: duplicate catalog code " + e.Code)
			}
			catalogMap[e.Code] = e
		}
	})
}

// Catalog returns every entry in match-priority order.
func Catalog() []*Entry { loadCatalog(); return catalogList }

// Lookup returns the entry for a code, or nil.
func Lookup(code string) *Entry { loadCatalog(); return catalogMap[strings.ToUpper(code)] }

// Codes lists every catalog code, sorted.
func Codes() []string {
	loadCatalog()
	out := make([]string, 0, len(catalogList))
	for _, e := range catalogList {
		out = append(out, e.Code)
	}
	sort.Strings(out)
	return out
}

// Signal is what the classifier knows about a failure.
type Signal struct {
	Text       string            // message plus upstream detail/codes
	Store      string            // apple | google | "" (unknown)
	HTTPStatus int               // 0 when unknown
	APICodes   []string          // upstream error codes
	Fields     map[string]string // structured upstream facts (e.g. associated errors)
}

func (e *Entry) matches(sig Signal) bool {
	if e.Store != "" && e.Store != "local" && sig.Store != "" && sig.Store != e.Store {
		return false
	}
	statusKnown := sig.HTTPStatus != 0
	statusOK := true
	if len(e.HTTPStatuses) > 0 || e.StatusMax != 0 {
		statusOK = false
		for _, s := range e.HTTPStatuses {
			if s == sig.HTTPStatus {
				statusOK = true
			}
		}
		if e.StatusMax != 0 && sig.HTTPStatus >= e.StatusMin && sig.HTTPStatus <= e.StatusMax {
			statusOK = true
		}
	}
	if len(e.re) == 0 {
		return statusKnown && statusOK
	}
	if statusKnown && !statusOK {
		return false
	}
	for _, re := range e.re {
		if re.MatchString(sig.Text) {
			return true
		}
	}
	return false
}

// MatchResult is one catalog hit for pasted text.
type MatchResult struct {
	Entry    *Entry            `json:"entry"`
	Detail   string            `json:"detail,omitempty"`
	Fields   map[string]string `json:"fields,omitempty"`
	Position int               `json:"rank"`
}

var statusInText = regexp.MustCompile(`(?:\((\d{3})\)|[Ee]rror (\d{3}):|\bstatus[ :=]+(\d{3})\b|\bHTTP/?\d?\.?\d? (\d{3})\b)`)

// StatusFromText finds an HTTP status quoted in free text ("(409)", "Error 403:").
func StatusFromText(text string) int {
	m := statusInText.FindStringSubmatch(text)
	for _, g := range m[min(1, len(m)):] {
		if g != "" {
			n := 0
			for _, c := range g {
				n = n*10 + int(c-'0')
			}
			return n
		}
	}
	return 0
}

// Match returns every catalog entry matching pasted error text, best first.
func Match(text string) []MatchResult {
	loadCatalog()
	sig := Signal{Text: text, HTTPStatus: StatusFromText(text)}
	var out []MatchResult
	for _, e := range catalogList {
		if e.matches(sig) {
			r := MatchResult{Entry: e, Position: len(out) + 1}
			if e.extract != nil {
				r.Detail, r.Fields = e.extract(text)
			}
			out = append(out, r)
		}
	}
	return out
}

func rx(p string) *regexp.Regexp { return regexp.MustCompile(p) }

var sha1fp = `[0-9A-Fa-f]{2}(?::[0-9A-Fa-f]{2}){19}`

func extractSigning(text string) (string, map[string]string) {
	found := rx(`(?is)found:?\s*(?:SHA-?1:?\s*)?(` + sha1fp + `)`).FindStringSubmatch(text)
	expected := rx(`(?is)expected:?\s*(?:SHA-?1:?\s*)?(` + sha1fp + `)`).FindStringSubmatch(text)
	f := map[string]string{}
	var parts []string
	if len(found) > 1 {
		f["found_sha1"] = strings.ToUpper(found[1])
		parts = append(parts, "found SHA1 "+f["found_sha1"])
	}
	if len(expected) > 1 {
		f["expected_sha1"] = strings.ToUpper(expected[1])
		f["expected"] = f["expected_sha1"]
		parts = append(parts, "expected SHA1 "+f["expected_sha1"])
	}
	return strings.Join(parts, ", "), f
}

func extractVersionCode(text string) (string, map[string]string) {
	m := rx(`(?i)version code:?\s*(\d+)`).FindStringSubmatch(text)
	if len(m) > 1 {
		return "versionCode " + m[1], map[string]string{"version_code": m[1]}
	}
	return "", nil
}

func extractTeam(text string) (string, map[string]string) {
	m := rx(`(?i)team (?:matching )?['"]?([A-Z0-9]{10})\b`).FindStringSubmatch(text)
	if len(m) > 1 {
		return "team " + m[1], map[string]string{"team_id": m[1]}
	}
	return "", nil
}

func extractPackage(text string) (string, map[string]string) {
	m := rx(`(?i)package(?: not found)?:? ([a-z][a-z0-9_]*(?:\.[a-z0-9_]+)+)`).FindStringSubmatch(text)
	if len(m) > 1 {
		return "package " + m[1], map[string]string{"package": m[1]}
	}
	return "", nil
}

func extractBuildNumber(text string) (string, map[string]string) {
	m := rx(`(?i)build number ['"‘’]?(\d+)|uploaded version:? ['"‘’]?(\d+)`).FindStringSubmatch(text)
	for _, g := range m[min(1, len(m)):] {
		if g != "" {
			return "build " + g, map[string]string{"build": g}
		}
	}
	return "", nil
}

func na(cmd, why string) NextAction { return NextAction{Command: cmd, Why: why} }

func errorsAction(code string) NextAction {
	return na("appctl errors "+code, "full cause, confirmation steps and fix for this code")
}
