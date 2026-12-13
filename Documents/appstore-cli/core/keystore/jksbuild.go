package keystore

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/asn1"
	"encoding/binary"
)

// BuildJKS writes a JKS (version 2) with one key entry. It exists so tests in
// every module can create realistic fixture keystores without keytool; it is
// not used by the CLI itself.
func BuildJKS(alias string, certDER, pkcs8 []byte, storePW, keyPW string) []byte {
	var b []byte
	u32 := func(v uint32) { b = binary.BigEndian.AppendUint32(b, v) }
	utf := func(s string) { b = binary.BigEndian.AppendUint16(b, uint16(len(s))); b = append(b, s...) }
	b = append(b, jksMagic...)
	u32(2)
	u32(1)
	u32(1)
	utf(alias)
	b = binary.BigEndian.AppendUint64(b, 1700000000000)
	salt := make([]byte, 20)
	_, _ = rand.Read(salt)
	p := pwBytes(keyPW)
	enc := make([]byte, len(pkcs8))
	digest := salt
	for i := 0; i < len(pkcs8); i += 20 {
		h := sha1.New()
		h.Write(p)
		h.Write(digest)
		digest = h.Sum(nil)
		for k := 0; k < 20 && i+k < len(pkcs8); k++ {
			enc[i+k] = pkcs8[i+k] ^ digest[k]
		}
	}
	h := sha1.New()
	h.Write(p)
	h.Write(pkcs8)
	data := append(append(append([]byte{}, salt...), enc...), h.Sum(nil)...)
	epki, _ := asn1.Marshal(struct {
		Algo struct {
			OID    asn1.ObjectIdentifier
			Params asn1.RawValue
		}
		Data []byte
	}{Algo: struct {
		OID    asn1.ObjectIdentifier
		Params asn1.RawValue
	}{asn1.ObjectIdentifier{1, 3, 6, 1, 4, 1, 42, 2, 17, 1, 1}, asn1.NullRawValue}, Data: data})
	u32(uint32(len(epki)))
	b = append(b, epki...)
	u32(1)
	utf("X.509")
	u32(uint32(len(certDER)))
	b = append(b, certDER...)
	d := sha1.New()
	d.Write(pwBytes(storePW))
	d.Write([]byte("Mighty Aphrodite"))
	d.Write(b)
	return append(b, d.Sum(nil)...)
}
