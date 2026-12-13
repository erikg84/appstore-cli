package altool

import (
	"archive/zip"
	"encoding/binary"
	"io"
	"regexp"
	"strings"
)

// IPAInfo is what an .ipa's app Info.plist declares.
type IPAInfo struct {
	BundleID string // CFBundleIdentifier
	Version  string // CFBundleShortVersionString (marketing version)
	Build    string // CFBundleVersion
}

var xmlKey = func(key string) *regexp.Regexp {
	return regexp.MustCompile(`<key>` + key + `</key>\s*<string>([^<]*)</string>`)
}

// ReadIPAInfo reads bundle id, version and build from the app's Info.plist
// (XML or binary plist) without any external tool.
func ReadIPAInfo(path string) (IPAInfo, error) {
	var info IPAInfo
	zr, err := zip.OpenReader(path)
	if err != nil {
		return info, err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "Payload/") || !strings.HasSuffix(f.Name, ".app/Info.plist") || strings.Count(f.Name, "/") != 2 {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return info, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 4<<20))
		rc.Close()
		if err != nil {
			return info, err
		}
		info = ParseInfoPlist(data)
		return info, nil
	}
	return info, nil
}

// parseBplist decodes the top-level dictionary of a binary plist, keeping
// only string values (all appctl needs).
func parseBplist(b []byte) (out map[string]string, ok bool) {
	defer func() {
		if recover() != nil {
			out, ok = nil, false
		}
	}()
	if len(b) < 40 {
		return nil, false
	}
	tr := b[len(b)-32:]
	offSize, refSize := int(tr[6]), int(tr[7])
	numObjs := int(binary.BigEndian.Uint64(tr[8:16]))
	top := int(binary.BigEndian.Uint64(tr[16:24]))
	tableOff := int(binary.BigEndian.Uint64(tr[24:32]))
	readInt := func(p, n int) int {
		v := 0
		for i := 0; i < n; i++ {
			v = v<<8 | int(b[p+i])
		}
		return v
	}
	offset := func(i int) int { return readInt(tableOff+i*offSize, offSize) }
	if numObjs <= 0 || top >= numObjs {
		return nil, false
	}
	// lenAt decodes the length nibble (and the extended int object when 0xF).
	lenAt := func(p int) (n, next int) {
		n = int(b[p] & 0x0F)
		next = p + 1
		if n == 0x0F {
			sz := 1 << (b[next] & 0x0F)
			n = readInt(next+1, sz)
			next = next + 1 + sz
		}
		return
	}
	var str func(i int) (string, bool)
	str = func(i int) (string, bool) {
		p := offset(i)
		switch b[p] >> 4 {
		case 0x5:
			n, s := lenAt(p)
			return string(b[s : s+n]), true
		case 0x6:
			n, s := lenAt(p)
			u := make([]rune, 0, n)
			for k := 0; k < n; k++ {
				u = append(u, rune(binary.BigEndian.Uint16(b[s+2*k:])))
			}
			return string(u), true
		case 0x1:
			sz := 1 << (b[p] & 0x0F)
			return itoa(readInt(p+1, sz)), true
		}
		return "", false
	}
	p := offset(top)
	if b[p]>>4 != 0xD {
		return nil, false
	}
	n, s := lenAt(p)
	out = map[string]string{}
	for k := 0; k < n; k++ {
		key, kok := str(readInt(s+k*refSize, refSize))
		val, vok := str(readInt(s+(n+k)*refSize, refSize))
		if kok && vok {
			out[key] = val
		}
	}
	return out, true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

// ParseInfoPlist reads bundle id, version and build from an Info.plist (XML or binary).
func ParseInfoPlist(data []byte) IPAInfo {
	var info IPAInfo
	if strings.HasPrefix(string(data), "bplist00") {
		if dict, ok := parseBplist(data); ok {
			info.BundleID, info.Version, info.Build = dict["CFBundleIdentifier"], dict["CFBundleShortVersionString"], dict["CFBundleVersion"]
		}
		return info
	}
	get := func(key string) string {
		if m := xmlKey(key).FindSubmatch(data); m != nil {
			return string(m[1])
		}
		return ""
	}
	info.BundleID, info.Version, info.Build = get("CFBundleIdentifier"), get("CFBundleShortVersionString"), get("CFBundleVersion")
	return info
}
