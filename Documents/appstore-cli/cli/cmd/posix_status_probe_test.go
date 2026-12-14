package cmd

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/dallaslabs/appctl/core/redact"
)

// The real status script, run in bash, must survive redact.Text: a variable named *TOKEN* would have its value blanked.
func TestPosixStatusScriptSurvivesRedaction(t *testing.T) {
	dir := t.TempDir()
	tok := dir + "/t.json"
	_ = exec.Command("sh", "-c", "echo x > "+tok+"; chmod 600 "+tok).Run()
	items := []credItem{{Name: "ADMOB_TOKEN_FILE", Store: "admob", File: true, Remote: "admob-token.json"}}
	script := posixStatusScript(items, nil)
	script = strings.Split(script, "if ! bash -lc 'command -v appctl'")[0]
	c := exec.Command("bash", "-s")
	c.Env = append(c.Environ(), "ADMOB_TOKEN_FILE="+tok, "HOME="+dir)
	c.Stdin = strings.NewReader(script)
	out, _ := c.CombinedOutput()
	kv := parseKV(redact.Text(string(out)))
	vars := hostVars(items, kv)
	if len(vars) != 1 || !vars[0].Set || !vars[0].FileExists || vars[0].Mode != "600" {
		t.Fatalf("status of a TOKEN-named variable: %+v from %q", vars, redact.Text(string(out)))
	}
}
