// Package redact removes secret-looking material from text and arguments
// before they reach the journal or an error envelope. It is deliberately
// conservative: when in doubt, redact.
package redact

import (
	"path/filepath"
	"regexp"
	"strings"
)

const Mask = "<redacted>"

var (
	pemBlock   = regexp.MustCompile(`(?s)-----BEGIN [A-Z ]*(PRIVATE KEY|CERTIFICATE)-----.*?(-----END [A-Z ]*-----|$)`)
	jwtLike    = regexp.MustCompile(`eyJ[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]{8,}\.[A-Za-z0-9_-]*`)
	bearer     = regexp.MustCompile(`(?i)\b(bearer|basic)\s+[A-Za-z0-9._~+/=-]{8,}`)
	assignment = regexp.MustCompile(`(?i)\b([A-Za-z0-9_.-]*(password|passwd|passphrase|secret|token|api[_-]?key|private[_-]?key|credential|authorization)[A-Za-z0-9_.-]*)(\s*[=:]\s*)("[^"]*"|'[^']*'|\S+)`)
	longToken  = regexp.MustCompile(`[A-Za-z0-9+/_=-]{40,}`)
	googleKey  = regexp.MustCompile(`AIza[0-9A-Za-z_-]{20,}`)
	privKeyID  = regexp.MustCompile(`"private_key(_id)?"\s*:\s*"[^"]*"`)
)

// Text redacts secrets embedded in free text (error messages, tool output).
func Text(s string) string {
	if s == "" {
		return s
	}
	s = pemBlock.ReplaceAllString(s, Mask)
	s = privKeyID.ReplaceAllString(s, `"private_key":"`+Mask+`"`)
	s = jwtLike.ReplaceAllString(s, Mask)
	s = bearer.ReplaceAllString(s, "$1 "+Mask)
	s = assignment.ReplaceAllString(s, "$1$3"+Mask)
	s = googleKey.ReplaceAllString(s, Mask)
	s = longToken.ReplaceAllStringFunc(s, func(m string) string {
		// Keep path-like and fingerprint-like runs readable; mask opaque blobs.
		if strings.Contains(m, "/") && strings.Count(m, "/") > 2 {
			return m
		}
		return Mask
	})
	return s
}

// textFlags carry free text written by a human (release notes); their content
// can hold anything, so only its size is recorded.
var textFlags = map[string]bool{"notes": true, "whats-new": true, "match": true}

// pathFlags name files; only the base name is recorded.
var pathFlags = map[string]bool{"file": true, "notes-file": true, "whats-new-file": true, "key-file": true, "keystore": true}

// secretFlag reports flag names that must never have their value recorded.
func secretFlag(name string) bool {
	n := strings.ToLower(name)
	for _, w := range []string{"password", "passwd", "passphrase", "secret", "token", "key", "credential", "auth"} {
		if strings.Contains(n, w) && !pathFlags[n] {
			return true
		}
	}
	return false
}

// Flag returns the value of a flag as safe to store: "name=value" style value.
func Flag(name, value string) string {
	switch {
	case secretFlag(name):
		return Mask
	case textFlags[name]:
		return "<text " + itoa(len([]rune(value))) + " chars>"
	case pathFlags[name]:
		return Base(value)
	}
	return Text(value)
}

// Arg redacts a positional argument.
func Arg(value string) string {
	if strings.ContainsRune(value, filepath.Separator) {
		return Base(value)
	}
	return Text(value)
}

// Base returns only the last path element ("" stays "").
func Base(path string) string {
	if path == "" {
		return ""
	}
	return filepath.Base(path)
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}
