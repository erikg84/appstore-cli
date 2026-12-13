package altool

import (
	"archive/zip"
	"bytes"
	"crypto/sha1"
	"crypto/x509"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// ProfileCert is one certificate embedded in a provisioning profile.
type ProfileCert struct {
	Subject  string `json:"subject"`
	SHA1     string `json:"sha1"`
	NotAfter string `json:"not_after,omitempty"`
	Expired  bool   `json:"expired,omitempty"`
}

// Provision is what an embedded.mobileprovision declares (no secrets).
type Provision struct {
	Name         string        `json:"name"`
	UUID         string        `json:"uuid,omitempty"`
	Type         string        `json:"type"` // app-store | ad-hoc | development | enterprise | unknown
	TeamID       string        `json:"team_id,omitempty"`
	TeamName     string        `json:"team_name,omitempty"`
	AppID        string        `json:"application_identifier,omitempty"`
	CreatedAt    string        `json:"created_at,omitempty"`
	ExpiresAt    string        `json:"expires_at,omitempty"`
	Expired      bool          `json:"expired"`
	DaysLeft     int           `json:"days_left"`
	DeviceCount  int           `json:"device_count,omitempty"`
	GetTaskAllow bool          `json:"get_task_allow,omitempty"`
	Certificates []ProfileCert `json:"certificates"`
}

// IPADetail is IPAInfo plus the embedded provisioning profile.
type IPADetail struct {
	IPAInfo
	Profile    *Provision
	ProfileErr string
}

// ReadIPADetail reads Info.plist values and the embedded provisioning
// profile of an .ipa without any external tool.
func ReadIPADetail(path string, now time.Time) (IPADetail, error) {
	d := IPADetail{}
	info, err := ReadIPAInfo(path)
	if err != nil {
		return d, err
	}
	d.IPAInfo = info
	zr, err := zip.OpenReader(path)
	if err != nil {
		return d, err
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !strings.HasPrefix(f.Name, "Payload/") || !strings.HasSuffix(f.Name, ".app/embedded.mobileprovision") || strings.Count(f.Name, "/") != 2 {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			d.ProfileErr = err.Error()
			return d, nil
		}
		data, err := io.ReadAll(io.LimitReader(rc, 4<<20))
		rc.Close()
		if err != nil {
			d.ProfileErr = err.Error()
			return d, nil
		}
		p, err := ParseProvision(data, now)
		if err != nil {
			d.ProfileErr = err.Error()
			return d, nil
		}
		d.Profile = p
		return d, nil
	}
	d.ProfileErr = "no embedded.mobileprovision in the archive (not signed for distribution?)"
	return d, nil
}

// ParseProvision decodes the plist payload inside a CMS-wrapped
// .mobileprovision (or a bare XML plist).
func ParseProvision(raw []byte, now time.Time) (*Provision, error) {
	start := bytes.Index(raw, []byte("<?xml"))
	end := bytes.LastIndex(raw, []byte("</plist>"))
	if start < 0 || end < 0 || end < start {
		return nil, fmt.Errorf("no plist payload in the provisioning profile")
	}
	v, err := parsePlist(raw[start : end+len("</plist>")])
	if err != nil {
		return nil, err
	}
	dict, ok := v.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("provisioning profile payload is not a dictionary")
	}
	p := &Provision{Certificates: []ProfileCert{}}
	p.Name, _ = dict["Name"].(string)
	p.UUID, _ = dict["UUID"].(string)
	p.TeamName, _ = dict["TeamName"].(string)
	if teams, ok := dict["TeamIdentifier"].([]any); ok && len(teams) > 0 {
		p.TeamID, _ = teams[0].(string)
	}
	if t, ok := dict["CreationDate"].(time.Time); ok {
		p.CreatedAt = t.UTC().Format(time.RFC3339)
	}
	if t, ok := dict["ExpirationDate"].(time.Time); ok {
		p.ExpiresAt = t.UTC().Format(time.RFC3339)
		p.Expired = now.After(t)
		p.DaysLeft = int(t.Sub(now).Hours() / 24)
	}
	if ents, ok := dict["Entitlements"].(map[string]any); ok {
		p.AppID, _ = ents["application-identifier"].(string)
		p.GetTaskAllow, _ = ents["get-task-allow"].(bool)
	}
	devices, hasDevices := dict["ProvisionedDevices"].([]any)
	p.DeviceCount = len(devices)
	all, _ := dict["ProvisionsAllDevices"].(bool)
	switch {
	case all:
		p.Type = "enterprise"
	case hasDevices && p.GetTaskAllow:
		p.Type = "development"
	case hasDevices:
		p.Type = "ad-hoc"
	case !p.GetTaskAllow:
		p.Type = "app-store"
	default:
		p.Type = "development"
	}
	if certs, ok := dict["DeveloperCertificates"].([]any); ok {
		for _, c := range certs {
			der, ok := c.([]byte)
			if !ok {
				continue
			}
			cert, err := x509.ParseCertificate(der)
			if err != nil {
				continue
			}
			sum := sha1.Sum(cert.Raw)
			p.Certificates = append(p.Certificates, ProfileCert{
				Subject: cert.Subject.CommonName, SHA1: colonHex(sum[:]),
				NotAfter: cert.NotAfter.UTC().Format(time.RFC3339), Expired: now.After(cert.NotAfter),
			})
		}
	}
	return p, nil
}

func colonHex(b []byte) string {
	var sb strings.Builder
	for i, c := range b {
		if i > 0 {
			sb.WriteByte(':')
		}
		fmt.Fprintf(&sb, "%02X", c)
	}
	return sb.String()
}

// parsePlist decodes an XML property list into map/slice/string/bool/int/time/[]byte.
func parsePlist(data []byte) (any, error) {
	dec := xml.NewDecoder(bytes.NewReader(data))
	dec.Strict = false
	dec.Entity = xml.HTMLEntity
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("plist: %w", err)
		}
		if se, ok := tok.(xml.StartElement); ok && se.Name.Local == "plist" {
			return plistValue(dec)
		}
	}
}

func plistValue(dec *xml.Decoder) (any, error) {
	for {
		tok, err := dec.Token()
		if err != nil {
			return nil, err
		}
		se, ok := tok.(xml.StartElement)
		if !ok {
			if _, end := tok.(xml.EndElement); end {
				return nil, nil
			}
			continue
		}
		return plistElement(dec, se)
	}
}

func plistElement(dec *xml.Decoder, se xml.StartElement) (any, error) {
	switch se.Name.Local {
	case "dict":
		out := map[string]any{}
		key := ""
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return out, nil
			case xml.StartElement:
				if t.Name.Local == "key" {
					var k string
					if err := dec.DecodeElement(&k, &t); err != nil {
						return nil, err
					}
					key = k
					continue
				}
				v, err := plistElement(dec, t)
				if err != nil {
					return nil, err
				}
				out[key] = v
			}
		}
	case "array":
		out := []any{}
		for {
			tok, err := dec.Token()
			if err != nil {
				return nil, err
			}
			switch t := tok.(type) {
			case xml.EndElement:
				return out, nil
			case xml.StartElement:
				v, err := plistElement(dec, t)
				if err != nil {
					return nil, err
				}
				out = append(out, v)
			}
		}
	case "true", "false":
		if err := dec.Skip(); err != nil {
			return nil, err
		}
		return se.Name.Local == "true", nil
	}
	var text string
	if err := dec.DecodeElement(&text, &se); err != nil {
		return nil, err
	}
	text = strings.TrimSpace(text)
	switch se.Name.Local {
	case "date":
		t, err := time.Parse(time.RFC3339, text)
		if err != nil {
			return text, nil
		}
		return t, nil
	case "data":
		b, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(text), ""))
		if err != nil {
			return []byte(nil), nil
		}
		return b, nil
	case "integer":
		n, _ := strconv.Atoi(text)
		return n, nil
	}
	return text, nil
}
