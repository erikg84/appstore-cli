package keystore

import (
	"bufio"
	"context"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Source says where a credential came from (never its value).
type Source struct {
	Kind string `json:"kind"` // env | file
	Name string `json:"name"` // variable name
	File string `json:"file,omitempty"`
}

func (s Source) String() string {
	if s.Kind == "env" {
		return "env:" + s.Name
	}
	return "file:" + s.File + ":" + s.Name
}

type candidate struct {
	src Source
	val string
}

// Resolution is the outcome of a password search. The values stay in
// unexported fields: they cannot be marshalled, logged or printed by accident.
type Resolution struct {
	Path         string   `json:"path"`
	Alias        string   `json:"alias"`
	SHA1         string   `json:"sha1,omitempty"`
	ExpectedSHA1 string   `json:"expected_sha1,omitempty"`
	SHA1Match    bool     `json:"sha1_matches_expected"`
	StoreSource  *Source  `json:"store_password_source,omitempty"`
	KeySource    *Source  `json:"key_password_source,omitempty"`
	Tried        int      `json:"candidates_tried"`
	Sources      []string `json:"sources_scanned"`
	Notes        []string `json:"notes,omitempty"`

	storePass, keyPass string
}

// Secrets hands the matched passwords to the builder (in-process only).
func (r *Resolution) Secrets() (store, key string) { return r.storePass, r.keyPass }

var passName = regexp.MustCompile(`(?i)(store|keystore|key|upload).*(pass|pwd)|(pass|pwd).*(store|key)`)
var assign = regexp.MustCompile(`^\s*(?:export\s+)?([A-Za-z_][A-Za-z0-9_.]*)\s*[=:]\s*(.*?)\s*$`)

func unquote(v string) string {
	v = strings.TrimSpace(v)
	if i := strings.Index(v, " #"); i >= 0 && !strings.ContainsAny(v[:1], `"'`) {
		v = strings.TrimSpace(v[:i])
	}
	if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
		v = v[1 : len(v)-1]
	}
	return v
}

// CredentialFiles are the zshrc-style sources scanned for passwords.
func CredentialFiles(home string, extra ...string) []string {
	files := []string{filepath.Join(home, ".zshrc"), filepath.Join(home, ".zprofile"), filepath.Join(home, ".zshenv"), filepath.Join(home, ".bashrc"),
		filepath.Join(home, ".bash_profile"), filepath.Join(home, ".gradle", "gradle.properties"), filepath.Join(home, ".config", "appctl", "secrets.env")}
	return append(files, extra...)
}

func gather(env func(string) string, environ []string, files []string, preferred []string) ([]candidate, []string) {
	var out []candidate
	var scanned []string
	pref := map[string]int{}
	for i, n := range preferred {
		pref[n] = i + 1
	}
	want := func(name string) bool { return pref[name] > 0 || passName.MatchString(name) }
	for _, kv := range environ {
		if n, v, ok := strings.Cut(kv, "="); ok && v != "" && want(n) {
			out = append(out, candidate{Source{Kind: "env", Name: n}, v})
		}
	}
	for _, n := range preferred {
		if v := env(n); v != "" {
			out = append(out, candidate{Source{Kind: "env", Name: n}, v})
		}
	}
	for _, f := range files {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		scanned = append(scanned, filepath.Base(f))
		sc := bufio.NewScanner(fh)
		for sc.Scan() {
			line := sc.Text()
			if strings.HasPrefix(strings.TrimSpace(line), "#") {
				continue
			}
			if m := assign.FindStringSubmatch(line); m != nil && want(m[1]) {
				if v := unquote(m[2]); v != "" && !strings.Contains(v, "$") {
					out = append(out, candidate{Source{Kind: "file", Name: m[1], File: filepath.Base(f)}, v})
				}
			}
		}
		fh.Close()
	}
	sort.SliceStable(out, func(i, j int) bool {
		return pref[out[i].src.Name] > 0 && (pref[out[j].src.Name] == 0 || pref[out[i].src.Name] < pref[out[j].src.Name])
	})
	return out, scanned
}

// Options controls a resolution.
type Options struct {
	Path, Alias, Expected  string
	PreferStore, PreferKey []string // variable NAMES to try first
	Files                  []string // zshrc-style files to scan
	Env                    func(string) string
	Environ                []string
	Exec                   ExecFunc // keytool runner for PKCS12 stores (default: the real keytool)
}

// Resolve opens the keystore, checks its certificate against Expected and
// finds the store and key passwords among the environment and the given files.
// Only source names are recorded. JKS only: for PKCS12 the notes say to use keytool.
func Resolve(o Options) (*Resolution, error) {
	data, err := os.ReadFile(o.Path)
	if err != nil {
		return nil, err
	}
	res := &Resolution{Path: o.Path, Alias: o.Alias, ExpectedSHA1: NormalizeSHA1(o.Expected)}
	j, err := ParseJKS(data)
	if err == ErrNotJKS {
		ex := o.Exec
		if ex == nil {
			ex = DefaultExec
		}
		env, environ := o.Env, o.Environ
		if env == nil {
			env = os.Getenv
		}
		if environ == nil {
			environ = os.Environ()
		}
		cands, scanned := gather(env, environ, o.Files, append(append([]string{}, o.PreferStore...), o.PreferKey...))
		res.Sources = scanned
		resolveViaKeytool(context.Background(), ex, res, o, cands)
		return res, nil
	}
	if err != nil {
		res.Notes = append(res.Notes, err.Error())
		return res, err
	}
	e, ok := j.Lookup(o.Alias)
	if !ok && len(j.Entries) > 0 {
		res.Notes = append(res.Notes, "alias "+o.Alias+" not in this keystore; aliases: "+strings.Join(j.Aliases(), ", "))
	} else {
		res.Alias = e.Alias
		res.SHA1 = e.CertSHA1
		res.SHA1Match = res.ExpectedSHA1 != "" && res.SHA1 == res.ExpectedSHA1
	}
	env, environ := o.Env, o.Environ
	if env == nil {
		env = os.Getenv
	}
	if environ == nil {
		environ = os.Environ()
	}
	cands, scanned := gather(env, environ, o.Files, append(append([]string{}, o.PreferStore...), o.PreferKey...))
	res.Sources = scanned
	for _, c := range cands {
		res.Tried++
		if j.StorePasswordOK(c.val) {
			s := c.src
			res.StoreSource, res.storePass = &s, c.val
			break
		}
	}
	if res.StoreSource == nil {
		res.Notes = append(res.Notes, "no candidate opened the keystore")
		return res, nil
	}
	// The key password is usually the store password; try the named key variables first.
	keyCands := append([]candidate{{*res.StoreSource, res.storePass}}, cands...)
	if len(o.PreferKey) > 0 {
		var pk []candidate
		for _, c := range cands {
			for _, n := range o.PreferKey {
				if c.src.Name == n {
					pk = append(pk, c)
				}
			}
		}
		keyCands = append(pk, keyCands...)
	}
	for _, c := range keyCands {
		if j.KeyPasswordOK(res.Alias, c.val) {
			s := c.src
			res.KeySource, res.keyPass = &s, c.val
			break
		}
	}
	if res.KeySource == nil {
		res.Notes = append(res.Notes, "the keystore opened but no candidate decrypts the key of alias "+res.Alias)
	}
	return res, nil
}
