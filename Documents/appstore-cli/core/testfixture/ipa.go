package testfixture

import (
	"archive/zip"
	"encoding/base64"
	"fmt"
	"os"
	"strings"
	"time"
)

// IPAOptions describes a throwaway .ipa.
type IPAOptions struct {
	BundleID, Version, Build string
	// Profile (optional): when Name is empty no embedded.mobileprovision is written.
	ProfileName    string
	ProfileType    string // app-store (default) | ad-hoc | development
	ProfileExpires time.Time
	TeamID         string
	Certs          []Cert
}

// WriteIPA writes an .ipa with an XML Info.plist and an (unsigned, CMS-less)
// embedded.mobileprovision whose payload is a plist, which is all appctl reads.
func WriteIPA(path string, o IPAOptions) error {
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	zw := zip.NewWriter(f)
	w, _ := zw.Create("Payload/App.app/Info.plist")
	fmt.Fprintf(w, `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>CFBundleIdentifier</key><string>%s</string><key>CFBundleShortVersionString</key><string>%s</string><key>CFBundleVersion</key><string>%s</string></dict></plist>`, o.BundleID, o.Version, o.Build)
	if o.ProfileName != "" {
		team := o.TeamID
		if team == "" {
			team = "TEAM123456"
		}
		var certs strings.Builder
		for _, c := range o.Certs {
			certs.WriteString("<data>" + base64.StdEncoding.EncodeToString(c.DER) + "</data>")
		}
		extra, taskAllow := "", "false"
		switch o.ProfileType {
		case "ad-hoc":
			extra = "<key>ProvisionedDevices</key><array><string>d1</string></array>"
		case "development":
			extra, taskAllow = "<key>ProvisionedDevices</key><array><string>d1</string></array>", "true"
		}
		pw, _ := zw.Create("Payload/App.app/embedded.mobileprovision")
		pw.Write([]byte("\x30\x82binary-cms-prefix"))
		fmt.Fprintf(pw, `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict><key>Name</key><string>%s</string><key>UUID</key><string>00000000-0000-0000-0000-000000000001</string><key>TeamName</key><string>Test Team</string><key>TeamIdentifier</key><array><string>%s</string></array><key>CreationDate</key><date>2026-01-01T00:00:00Z</date><key>ExpirationDate</key><date>%s</date><key>DeveloperCertificates</key><array>%s</array>%s<key>Entitlements</key><dict><key>application-identifier</key><string>%s.%s</string><key>get-task-allow</key><%s/></dict></dict></plist>`,
			o.ProfileName, team, o.ProfileExpires.UTC().Format(time.RFC3339), certs.String(), extra, team, o.BundleID, taskAllow)
		pw.Write([]byte("\x00trailing-cms-signature"))
	}
	return zw.Close()
}
