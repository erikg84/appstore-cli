// Package keystore finds Android upload keystores, reads their certificate
// fingerprints and proves which password opens them, all in pure Go (JKS) so
// no password ever reaches a process argument list, a log or an envelope.
package keystore

import (
	"bytes"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"unicode/utf16"
)

// Entry is one JKS entry (a key with a chain, or a trusted certificate).
type Entry struct {
	Alias     string
	IsKey     bool
	CertSHA1  string // SHA1 of the first certificate, colon-separated upper-case hex
	CertSHA25 string
	encKey    []byte
}

// JKS is a parsed Java KeyStore (no secrets are retained besides the encrypted key blobs).
type JKS struct {
	Entries []Entry
	raw     []byte
}

var jksMagic = []byte{0xFE, 0xED, 0xFE, 0xED}

// ErrNotJKS means the file is not a JKS keystore (PKCS12 needs keytool).
var ErrNotJKS = errors.New("not a JKS keystore (PKCS12/BKS stores are verified with keytool)")

type reader struct {
	b   []byte
	err error
}

func (r *reader) take(n int) []byte {
	if r.err != nil || n < 0 || n > len(r.b) {
		r.err = errors.New("truncated keystore")
		return nil
	}
	out := r.b[:n]
	r.b = r.b[n:]
	return out
}
func (r *reader) u32() uint32 {
	if b := r.take(4); b != nil {
		return binary.BigEndian.Uint32(b)
	}
	return 0
}
func (r *reader) utf() string {
	b := r.take(2)
	if b == nil {
		return ""
	}
	return string(r.take(int(binary.BigEndian.Uint16(b))))
}

func colon(sum []byte) string {
	var sb strings.Builder
	for i, c := range sum {
		if i > 0 {
			sb.WriteByte(':')
		}
		fmt.Fprintf(&sb, "%02X", c)
	}
	return sb.String()
}

// NormalizeSHA1 upper-cases and colon-separates a fingerprint ("" when invalid).
func NormalizeSHA1(s string) string {
	var h strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
			h.WriteRune(r)
		case r == ':' || r == ' ':
		default:
			return ""
		}
	}
	x := strings.ToUpper(h.String())
	if len(x) != 40 {
		return ""
	}
	parts := make([]string, 0, 20)
	for i := 0; i < len(x); i += 2 {
		parts = append(parts, x[i:i+2])
	}
	return strings.Join(parts, ":")
}

// ParseJKS reads the structure of a JKS file. It needs no password.
func ParseJKS(data []byte) (*JKS, error) {
	if len(data) < 12 || !bytes.Equal(data[:4], jksMagic) {
		return nil, ErrNotJKS
	}
	r := &reader{b: data[4:]}
	version := r.u32()
	count := r.u32()
	if version != 1 && version != 2 {
		return nil, fmt.Errorf("unsupported JKS version %d", version)
	}
	j := &JKS{raw: data}
	for i := uint32(0); i < count && r.err == nil; i++ {
		tag := r.u32()
		e := Entry{Alias: r.utf()}
		r.take(8) // timestamp
		readCert := func() []byte {
			if version == 2 {
				r.utf()
			}
			return r.take(int(r.u32()))
		}
		switch tag {
		case 1:
			e.IsKey = true
			e.encKey = append([]byte(nil), r.take(int(r.u32()))...)
			n := r.u32()
			for c := uint32(0); c < n && r.err == nil; c++ {
				der := readCert()
				if c == 0 && der != nil {
					e.CertSHA1, e.CertSHA25 = certPrints(der)
				}
			}
		case 2:
			if der := readCert(); der != nil {
				e.CertSHA1, e.CertSHA25 = certPrints(der)
			}
		default:
			return nil, fmt.Errorf("unknown JKS entry tag %d", tag)
		}
		j.Entries = append(j.Entries, e)
	}
	if r.err != nil {
		return nil, r.err
	}
	return j, nil
}

func certPrints(der []byte) (string, string) {
	s1 := sha1.Sum(der)
	if c, err := x509.ParseCertificate(der); err == nil {
		s1 = sha1.Sum(c.Raw)
	}
	return colon(s1[:]), ""
}

func pwBytes(pw string) []byte {
	var out []byte
	for _, u := range utf16.Encode([]rune(pw)) {
		out = append(out, byte(u>>8), byte(u))
	}
	return out
}

// StorePasswordOK reports whether pw is the keystore (integrity) password.
func (j *JKS) StorePasswordOK(pw string) bool {
	if len(j.raw) < 20 {
		return false
	}
	h := sha1.New()
	h.Write(pwBytes(pw))
	h.Write([]byte("Mighty Aphrodite"))
	h.Write(j.raw[:len(j.raw)-20])
	return bytes.Equal(h.Sum(nil), j.raw[len(j.raw)-20:])
}

// KeyPasswordOK reports whether pw decrypts the private key stored under alias.
func (j *JKS) KeyPasswordOK(alias, pw string) bool {
	for _, e := range j.Entries {
		if !e.IsKey || !strings.EqualFold(e.Alias, alias) {
			continue
		}
		var epki struct {
			Algo pkix.AlgorithmIdentifier
			Data []byte
		}
		if _, err := asn1.Unmarshal(e.encKey, &epki); err != nil || len(epki.Data) < 40 {
			return false
		}
		salt, enc, check := epki.Data[:20], epki.Data[20:len(epki.Data)-20], epki.Data[len(epki.Data)-20:]
		p := pwBytes(pw)
		digest := salt
		plain := make([]byte, len(enc))
		for i := 0; i < len(enc); i += 20 {
			h := sha1.New()
			h.Write(p)
			h.Write(digest)
			digest = h.Sum(nil)
			for k := 0; k < 20 && i+k < len(enc); k++ {
				plain[i+k] = enc[i+k] ^ digest[k]
			}
		}
		h := sha1.New()
		h.Write(p)
		h.Write(plain)
		return bytes.Equal(h.Sum(nil), check)
	}
	return false
}

// Aliases lists the entry aliases.
func (j *JKS) Aliases() []string {
	out := make([]string, 0, len(j.Entries))
	for _, e := range j.Entries {
		out = append(out, e.Alias)
	}
	return out
}

// Lookup returns the entry for alias (case-insensitive).
func (j *JKS) Lookup(alias string) (Entry, bool) {
	for _, e := range j.Entries {
		if strings.EqualFold(e.Alias, alias) {
			return e, true
		}
	}
	return Entry{}, false
}
