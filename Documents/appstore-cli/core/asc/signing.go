package asc

import (
	"fmt"
	"net/url"
	"sort"
)

// Certificate is a signing certificate record (never its private key or content).
type Certificate struct {
	ID             string `json:"id"`
	Type           string `json:"type"`
	DisplayName    string `json:"display_name"`
	Name           string `json:"name,omitempty"`
	Platform       string `json:"platform,omitempty"`
	SerialNumber   string `json:"serial_number,omitempty"`
	ExpirationDate string `json:"expiration_date,omitempty"`
}

// ListCertificates lists the team's certificates.
func (c *Client) ListCertificates() ([]Certificate, error) {
	q := url.Values{}
	q.Set("limit", "200")
	var payload map[string]any
	if err := c.getJSON("/v1/certificates", q, &payload); err != nil {
		return nil, err
	}
	out := []Certificate{}
	for _, item := range dataItems(payload) {
		a := attrs(item)
		out = append(out, Certificate{
			ID: str(item, "id"), Type: str(a, "certificateType"), DisplayName: str(a, "displayName"), Name: str(a, "name"),
			Platform: str(a, "platform"), SerialNumber: str(a, "serialNumber"), ExpirationDate: str(a, "expirationDate"),
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// Profile is a provisioning profile record with the ids it is linked to.
type Profile struct {
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	State          string   `json:"state"`
	Type           string   `json:"type"`
	Platform       string   `json:"platform,omitempty"`
	UUID           string   `json:"uuid,omitempty"`
	ExpirationDate string   `json:"expiration_date,omitempty"`
	BundleIDRef    string   `json:"bundle_id_ref,omitempty"` // ASC bundleIds resource id
	BundleID       string   `json:"bundle_id,omitempty"`     // identifier, e.g. com.example.app
	CertificateIDs []string `json:"certificate_ids"`
}

func profilesFrom(payload map[string]any) []Profile {
	bundles := map[string]string{}
	if included, ok := payload["included"].([]any); ok {
		for _, raw := range included {
			if m, ok := raw.(map[string]any); ok && str(m, "type") == "bundleIds" {
				bundles[str(m, "id")] = str(attrs(m), "identifier")
			}
		}
	}
	out := []Profile{}
	for _, item := range dataItems(payload) {
		a := attrs(item)
		p := Profile{
			ID: str(item, "id"), Name: str(a, "name"), State: str(a, "profileState"), Type: str(a, "profileType"),
			Platform: str(a, "platform"), UUID: str(a, "uuid"), ExpirationDate: str(a, "expirationDate"), CertificateIDs: []string{},
		}
		if rel, ok := item["relationships"].(map[string]any); ok {
			if b, ok := rel["bundleId"].(map[string]any); ok {
				if d, ok := b["data"].(map[string]any); ok {
					p.BundleIDRef = str(d, "id")
					p.BundleID = bundles[p.BundleIDRef]
				}
			}
			if cs, ok := rel["certificates"].(map[string]any); ok {
				if list, ok := cs["data"].([]any); ok {
					for _, e := range list {
						if m, ok := e.(map[string]any); ok {
							p.CertificateIDs = append(p.CertificateIDs, str(m, "id"))
						}
					}
				}
			}
		}
		out = append(out, p)
	}
	return out
}

// ListProfiles lists provisioning profiles with their bundle id and the ids
// of the certificates they embed.
func (c *Client) ListProfiles() ([]Profile, error) {
	q := url.Values{}
	q.Set("limit", "200")
	q.Set("include", "bundleId,certificates")
	var payload map[string]any
	if err := c.getJSON("/v1/profiles", q, &payload); err != nil {
		return nil, err
	}
	out := profilesFrom(payload)
	sort.SliceStable(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

// GetProfile reads one profile fresh (used right before a delete).
func (c *Client) GetProfile(id string) (*Profile, error) {
	q := url.Values{}
	q.Set("include", "bundleId,certificates")
	var payload map[string]any
	if err := c.getJSON("/v1/profiles/"+url.PathEscape(id), q, &payload); err != nil {
		return nil, err
	}
	ps := profilesFrom(payload)
	if len(ps) == 0 {
		return nil, fmt.Errorf("profile %s: empty answer", id)
	}
	return &ps[0], nil
}

// DeleteProfile deletes a provisioning profile. Irreversible; callers verify first.
func (c *Client) DeleteProfile(id string) error {
	if id == "" {
		return fmt.Errorf("empty profile id")
	}
	return c.do("DELETE", "/v1/profiles/"+url.PathEscape(id), nil, nil, nil)
}

// RevokeCertificate revokes (deletes) a signing certificate. Irreversible;
// callers verify first.
func (c *Client) RevokeCertificate(id string) error {
	if id == "" {
		return fmt.Errorf("empty certificate id")
	}
	return c.do("DELETE", "/v1/certificates/"+url.PathEscape(id), nil, nil, nil)
}
