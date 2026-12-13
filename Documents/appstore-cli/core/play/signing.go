package play

import (
	"archive/zip"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/x509"
	"encoding/asn1"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
)

// Signer describes one signing certificate found in a bundle's META-INF.
type Signer struct {
	File      string `json:"file"`
	Subject   string `json:"subject"`
	Issuer    string `json:"issuer,omitempty"`
	SHA1      string `json:"sha1"`
	SHA256    string `json:"sha256"`
	NotBefore string `json:"not_before,omitempty"`
	NotAfter  string `json:"not_after,omitempty"`
	Expired   bool   `json:"expired,omitempty"`
}

// Fingerprint formats a digest as upper-case colon-separated hex.
func Fingerprint(sum []byte) string {
	var b strings.Builder
	for i, c := range sum {
		if i > 0 {
			b.WriteByte(':')
		}
		fmt.Fprintf(&b, "%02X", c)
	}
	return b.String()
}

// NormalizeFingerprint upper-cases a SHA1/SHA256 and inserts colons, so
// "4be1..." and "4B:E1:..." compare equal. It returns "" for non-hex input.
func NormalizeFingerprint(s string) string {
	var hex strings.Builder
	for _, r := range strings.TrimSpace(s) {
		switch {
		case r >= '0' && r <= '9', r >= 'a' && r <= 'f', r >= 'A' && r <= 'F':
			hex.WriteRune(r)
		case r == ':' || r == ' ' || r == '-':
		default:
			return ""
		}
	}
	h := strings.ToUpper(hex.String())
	if len(h)%2 != 0 || h == "" {
		return ""
	}
	var parts []string
	for i := 0; i < len(h); i += 2 {
		parts = append(parts, h[i:i+2])
	}
	return strings.Join(parts, ":")
}

// ReadBundleSigners returns the certificate(s) the bundle's jar signature
// (META-INF/*.RSA, *.DSA, *.EC) carries, using only the standard library.
// An unsigned bundle returns no signers and no error.
func ReadBundleSigners(file string) ([]Signer, error) {
	zr, err := zip.OpenReader(file)
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid .aab (zip): %w", file, err)
	}
	defer zr.Close()
	var out []Signer
	for _, f := range zr.File {
		upper := strings.ToUpper(f.Name)
		if path.Dir(upper) != "META-INF" {
			continue
		}
		ext := path.Ext(upper)
		if ext != ".RSA" && ext != ".DSA" && ext != ".EC" {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return out, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 4<<20))
		rc.Close()
		if err != nil {
			return out, err
		}
		certs, err := pkcs7Certificates(data)
		if err != nil {
			return out, fmt.Errorf("%s: %w", f.Name, err)
		}
		for _, c := range certs {
			s1, s256 := sha1.Sum(c.Raw), sha256.Sum256(c.Raw)
			out = append(out, Signer{
				File: path.Base(f.Name), Subject: c.Subject.String(), Issuer: c.Issuer.String(),
				SHA1: Fingerprint(s1[:]), SHA256: Fingerprint(s256[:]),
				NotBefore: c.NotBefore.UTC().Format(time.RFC3339), NotAfter: c.NotAfter.UTC().Format(time.RFC3339),
				Expired: time.Now().After(c.NotAfter),
			})
		}
	}
	return out, nil
}

// pkcs7Certificates extracts the certificates of a PKCS#7 SignedData blob.
func pkcs7Certificates(der []byte) ([]*x509.Certificate, error) {
	var ci struct {
		Type    asn1.ObjectIdentifier
		Content asn1.RawValue `asn1:"explicit,tag:0"`
	}
	if _, err := asn1.Unmarshal(der, &ci); err != nil {
		return nil, fmt.Errorf("not a PKCS#7 signature block: %w", err)
	}
	var sd struct {
		Version  int
		Digests  asn1.RawValue
		Content  asn1.RawValue
		Certs    asn1.RawValue `asn1:"optional,tag:0"`
		CRLs     asn1.RawValue `asn1:"optional,tag:1"`
		Signers  asn1.RawValue `asn1:"optional"`
		TrailRaw asn1.RawValue `asn1:"optional"`
	}
	if _, err := asn1.Unmarshal(ci.Content.Bytes, &sd); err != nil {
		return nil, fmt.Errorf("malformed SignedData: %w", err)
	}
	rest := sd.Certs.Bytes
	var certs []*x509.Certificate
	for len(rest) > 0 {
		var raw asn1.RawValue
		var err error
		rest, err = asn1.Unmarshal(rest, &raw)
		if err != nil {
			return certs, fmt.Errorf("malformed certificate set: %w", err)
		}
		c, err := x509.ParseCertificate(raw.FullBytes)
		if err != nil {
			continue
		}
		certs = append(certs, c)
	}
	if len(certs) == 0 {
		return nil, fmt.Errorf("no certificate in the signature block")
	}
	return certs, nil
}
