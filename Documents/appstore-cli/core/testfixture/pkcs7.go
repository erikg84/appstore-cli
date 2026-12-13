// Package testfixture builds throwaway signed bundles, provisioning profiles
// and archives for tests. Nothing here is secret: keys are generated on the
// fly and certificates are self-signed.
package testfixture

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha1"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/asn1"
	"math/big"
	"time"
)

// Cert is a generated self-signed certificate.
type Cert struct {
	DER  []byte
	SHA1 string // upper-case, colon separated
}

func fingerprint(sum []byte) string {
	const hexd = "0123456789ABCDEF"
	out := make([]byte, 0, len(sum)*3)
	for i, c := range sum {
		if i > 0 {
			out = append(out, ':')
		}
		out = append(out, hexd[c>>4], hexd[c&15])
	}
	return string(out)
}

// NewCert generates a self-signed certificate with the given common name.
func NewCert(cn string, notAfter time.Time) Cert {
	key, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	serial, _ := rand.Int(rand.Reader, big.NewInt(1<<40))
	tpl := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: cn}, NotBefore: time.Now().Add(-time.Hour), NotAfter: notAfter}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		panic(err)
	}
	sum := sha1.Sum(der)
	return Cert{DER: der, SHA1: fingerprint(sum[:])}
}

// PKCS7 wraps the certificate in a minimal PKCS#7 SignedData block (the
// shape of META-INF/*.RSA in a jar-signed bundle).
func PKCS7(c Cert) []byte {
	oidSigned := asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 2}
	oidData := asn1.ObjectIdentifier{1, 2, 840, 113549, 1, 7, 1}
	inner, _ := asn1.Marshal(struct{ Type asn1.ObjectIdentifier }{oidData})
	signedData, err := asn1.Marshal(struct {
		Version int
		Digests asn1.RawValue
		Content asn1.RawValue
		Certs   asn1.RawValue `asn1:"tag:0"`
		Signers asn1.RawValue
	}{
		Version: 1,
		Digests: asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true},
		Content: asn1.RawValue{FullBytes: inner},
		Certs:   asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: c.DER},
		Signers: asn1.RawValue{Class: asn1.ClassUniversal, Tag: asn1.TagSet, IsCompound: true},
	})
	if err != nil {
		panic(err)
	}
	der, err := asn1.Marshal(struct {
		Type    asn1.ObjectIdentifier
		Content asn1.RawValue
	}{oidSigned, asn1.RawValue{Class: asn1.ClassContextSpecific, Tag: 0, IsCompound: true, Bytes: signedData}})
	if err != nil {
		panic(err)
	}
	return der
}
