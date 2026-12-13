package play

import (
	"archive/zip"
	"fmt"
	"io"
	"strconv"
	"strings"

	"google.golang.org/protobuf/encoding/protowire"
)

// BundleInfo is what an Android App Bundle declares in its base manifest.
type BundleInfo struct {
	Package     string
	VersionName string
	VersionCode int64
}

const aabManifestPath = "base/manifest/AndroidManifest.xml"

// ReadBundleInfo reads package, versionName and versionCode from the
// protobuf-encoded base manifest of an .aab without any external tool.
func ReadBundleInfo(path string) (BundleInfo, error) {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return BundleInfo{}, fmt.Errorf("%s is not a valid .aab (zip): %w", path, err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if f.Name != aabManifestPath {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return BundleInfo{}, err
		}
		data, err := io.ReadAll(io.LimitReader(rc, 16<<20))
		rc.Close()
		if err != nil {
			return BundleInfo{}, err
		}
		return parseManifestProto(data)
	}
	return BundleInfo{}, fmt.Errorf("%s has no %s (not an Android App Bundle?)", path, aabManifestPath)
}

// fields returns every length-delimited value with the given field number.
func fields(b []byte, num protowire.Number) [][]byte {
	var out [][]byte
	for len(b) > 0 {
		n, typ, l := protowire.ConsumeTag(b)
		if l < 0 {
			return out
		}
		b = b[l:]
		if typ == protowire.BytesType {
			v, l := protowire.ConsumeBytes(b)
			if l < 0 {
				return out
			}
			if n == num {
				out = append(out, v)
			}
			b = b[l:]
			continue
		}
		l = protowire.ConsumeFieldValue(n, typ, b)
		if l < 0 {
			return out
		}
		b = b[l:]
	}
	return out
}

func varintField(b []byte, num protowire.Number) (uint64, bool) {
	for len(b) > 0 {
		n, typ, l := protowire.ConsumeTag(b)
		if l < 0 {
			return 0, false
		}
		b = b[l:]
		if typ == protowire.VarintType {
			v, l := protowire.ConsumeVarint(b)
			if l < 0 {
				return 0, false
			}
			if n == num {
				return v, true
			}
			b = b[l:]
			continue
		}
		l = protowire.ConsumeFieldValue(n, typ, b)
		if l < 0 {
			return 0, false
		}
		b = b[l:]
	}
	return 0, false
}

// parseManifestProto decodes aapt2's XmlNode: node.element(1) -> element
// {name(3), attribute(4) -> {namespace_uri(1), name(2), value(3), compiled_item(6)}}.
func parseManifestProto(data []byte) (BundleInfo, error) {
	var info BundleInfo
	elements := fields(data, 1)
	if len(elements) == 0 {
		return info, fmt.Errorf("manifest has no root element")
	}
	root := elements[0]
	if names := fields(root, 3); len(names) == 0 || string(names[0]) != "manifest" {
		return info, fmt.Errorf("manifest root element is not <manifest>")
	}
	for _, attr := range fields(root, 4) {
		var name string
		if n := fields(attr, 2); len(n) > 0 {
			name = string(n[0])
		}
		value := attributeValue(attr)
		switch name {
		case "package":
			info.Package = value
		case "versionName":
			if !strings.HasPrefix(value, "@") {
				info.VersionName = value
			}
		case "versionCode":
			if code, err := strconv.ParseInt(value, 10, 64); err == nil {
				info.VersionCode = code
			}
		}
	}
	if info.Package == "" {
		return info, fmt.Errorf("manifest declares no package")
	}
	return info, nil
}

// attributeValue returns the raw text value, or the compiled primitive/string
// when aapt2 dropped the raw text.
func attributeValue(attr []byte) string {
	if v := fields(attr, 3); len(v) > 0 && len(v[0]) > 0 {
		return string(v[0])
	}
	for _, item := range fields(attr, 6) {
		if str := fields(item, 2); len(str) > 0 { // Item.str { value(1) }
			if v := fields(str[0], 1); len(v) > 0 {
				return string(v[0])
			}
		}
		for _, prim := range fields(item, 6) { // Item.prim
			if v, ok := varintField(prim, 6); ok { // int_decimal_value
				return strconv.FormatInt(int64(int32(v)), 10)
			}
			if v, ok := varintField(prim, 7); ok { // int_hexadecimal_value
				return strconv.FormatInt(int64(v), 10)
			}
		}
	}
	return ""
}
