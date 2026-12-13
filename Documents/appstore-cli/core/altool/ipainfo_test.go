package altool

import (
	"archive/zip"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func writeIPAWithPlist(t *testing.T, plist []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "a.ipa")
	f, _ := os.Create(path)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("Payload/My.app/Info.plist")
	w.Write(plist)
	zw.Close()
	f.Close()
	return path
}

func TestReadIPAInfoXML(t *testing.T) {
	xml := `<?xml version="1.0"?><plist><dict><key>CFBundleIdentifier</key><string>org.x.app</string><key>CFBundleShortVersionString</key><string>2.4.0</string><key>CFBundleVersion</key><string>17</string></dict></plist>`
	info, err := ReadIPAInfo(writeIPAWithPlist(t, []byte(xml)))
	if err != nil || info.BundleID != "org.x.app" || info.Version != "2.4.0" || info.Build != "17" {
		t.Fatalf("%+v %v", info, err)
	}
}

// bplist builds a binary plist whose top object is a dict of short ASCII strings.
func bplist(kv [][2]string) []byte {
	var objs [][]byte
	str := func(s string) int {
		head := []byte{0x50 | byte(len(s))}
		if len(s) >= 15 {
			head = []byte{0x5F, 0x10, byte(len(s))} // extended length: 1-byte int object
		}
		objs = append(objs, append(head, s...))
		return len(objs) - 1
	}
	var keys, vals []int
	for _, p := range kv {
		keys = append(keys, str(p[0]))
		vals = append(vals, str(p[1]))
	}
	dict := []byte{0xD0 | byte(len(kv))}
	for _, k := range keys {
		dict = append(dict, byte(k+1))
	}
	for _, v := range vals {
		dict = append(dict, byte(v+1))
	}
	// top dict is object 0: re-index by placing it first.
	all := [][]byte{nil}
	all = append(all, objs...)
	all[0] = dict
	out := []byte("bplist00")
	var offs []int
	for _, o := range all {
		offs = append(offs, len(out))
		out = append(out, o...)
	}
	tableOff := len(out)
	for _, o := range offs {
		out = append(out, byte(o))
	}
	trailer := make([]byte, 32)
	trailer[6], trailer[7] = 1, 1
	binary.BigEndian.PutUint64(trailer[8:], uint64(len(all)))
	binary.BigEndian.PutUint64(trailer[16:], 0)
	binary.BigEndian.PutUint64(trailer[24:], uint64(tableOff))
	return append(out, trailer...)
}

func TestReadIPAInfoBinaryPlist(t *testing.T) {
	bp := bplist([][2]string{{"CFBundleIdentifier", "org.y.app"}, {"CFBundleShortVersionString", "3.0"}, {"CFBundleVersion", "9"}})
	info, err := ReadIPAInfo(writeIPAWithPlist(t, bp))
	if err != nil || info.BundleID != "org.y.app" || info.Version != "3.0" || info.Build != "9" {
		t.Fatalf("%+v %v", info, err)
	}
}
