package keystore

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// ExecFunc runs a tool with extra environment variables (used to hand a
// password to keytool through -storepass:env, never through argv).
type ExecFunc func(ctx context.Context, env []string, name string, args ...string) (string, error)

// DefaultExec runs the real process.
func DefaultExec(ctx context.Context, env []string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

const pwEnv = "APPCTL_KEYTOOL_PW"

var (
	reAlias = regexp.MustCompile(`(?m)^Alias name:\s*(.+?)\s*$`)
	reSHA1  = regexp.MustCompile(`(?m)^\s*SHA1:\s*([0-9A-Fa-f:]{59})\s*$`)
)

// ParseKeytoolList extracts alias -> first-certificate SHA1 from `keytool -list -v` output.
func ParseKeytoolList(out string) (aliases, sha1s []string) {
	parts := reAlias.Split(out, -1)
	names := reAlias.FindAllStringSubmatch(out, -1)
	for i, n := range names {
		if i+1 >= len(parts) {
			break
		}
		if m := reSHA1.FindStringSubmatch(parts[i+1]); m != nil {
			aliases = append(aliases, n[1])
			sha1s = append(sha1s, NormalizeSHA1(m[1]))
		}
	}
	return
}

// KeytoolList opens a (PKCS12 or JKS) keystore with keytool; the password is
// passed through the environment, so it appears in no argument list or log.
func KeytoolList(ctx context.Context, ex ExecFunc, path, password string) (aliases, sha1s []string, err error) {
	out, err := ex(ctx, []string{pwEnv + "=" + password}, "keytool", "-list", "-v", "-keystore", path, "-storepass:env", pwEnv)
	if err != nil {
		return nil, nil, err
	}
	aliases, sha1s = ParseKeytoolList(out)
	return aliases, sha1s, nil
}

func resolveViaKeytool(ctx context.Context, ex ExecFunc, res *Resolution, o Options, cands []candidate) {
	for _, c := range cands {
		res.Tried++
		aliases, sha1s, err := KeytoolList(ctx, ex, o.Path, c.val)
		if err != nil {
			continue
		}
		s := c.src
		res.StoreSource, res.storePass = &s, c.val
		// PKCS12 stores use one password for the store and the key.
		k := c.src
		res.KeySource, res.keyPass = &k, c.val
		res.Notes = append(res.Notes, "PKCS12 keystore: the key password equals the store password")
		for i, a := range aliases {
			if strings.EqualFold(a, o.Alias) || (len(aliases) == 1 && res.Alias == "") {
				res.Alias, res.SHA1 = a, sha1s[i]
			}
		}
		if res.SHA1 == "" && len(sha1s) > 0 {
			res.Notes = append(res.Notes, "alias "+o.Alias+" not found; aliases: "+strings.Join(aliases, ", "))
		}
		res.SHA1Match = res.ExpectedSHA1 != "" && res.SHA1 == res.ExpectedSHA1
		return
	}
	res.Notes = append(res.Notes, "no candidate opened the keystore")
}

// OpenOther inspects a non-JKS keystore by trying every password candidate with keytool.
func OpenOther(ctx context.Context, ex ExecFunc, path string, o Options) (aliases, sha1s []string) {
	env, environ := o.Env, o.Environ
	if env == nil {
		env = os.Getenv
	}
	if environ == nil {
		environ = os.Environ()
	}
	cands, _ := gather(env, environ, o.Files, append(append([]string{}, o.PreferStore...), o.PreferKey...))
	for _, c := range cands {
		if a, s, err := KeytoolList(ctx, ex, path, c.val); err == nil {
			return a, s
		}
	}
	return nil, nil
}
