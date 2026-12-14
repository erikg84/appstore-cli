package play

import (
	"context"
	"fmt"
	"time"

	androidpublisher "google.golang.org/api/androidpublisher/v3"
)

// ListingText is the store listing text of one language.
type ListingText struct {
	Language         string `json:"language"`
	Title            string `json:"title"`
	ShortDescription string `json:"short_description"`
	FullDescription  string `json:"full_description"`
	Video            string `json:"video,omitempty"`
}

// ListingImages counts the images of one language and type (icon, featureGraphic, phoneScreenshots, ...).
type ListingImages struct {
	Language string   `json:"language"`
	Type     string   `json:"type"`
	Count    int      `json:"count"`
	URLs     []string `json:"urls,omitempty"`
}

// ListingInfo is everything the Publishing API exposes about the store listing (read-only).
type ListingInfo struct {
	Package         string          `json:"package"`
	DefaultLanguage string          `json:"default_language,omitempty"`
	ContactWebsite  string          `json:"contact_website,omitempty"`
	ContactEmail    string          `json:"contact_email,omitempty"`
	Listings        []ListingText   `json:"listings"`
	Images          []ListingImages `json:"images"`
}

// ImageTypes are the Publishing API image types.
var ImageTypes = []string{"icon", "featureGraphic", "phoneScreenshots", "sevenInchScreenshots", "tenInchScreenshots", "tvBanner", "tvScreenshots", "wearScreenshots"}

// ReadListing opens a short-lived edit, reads the listings, app details and image counts, then DELETES the edit.
// language ("" = all) limits the listings and images to one language.
func (c *Client) ReadListing(ctx context.Context, pkg, language string) (*ListingInfo, error) {
	edit, err := c.service.Edits.Insert(pkg, &androidpublisher.AppEdit{}).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("edits.insert: %w", err)
	}
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		_ = c.service.Edits.Delete(pkg, edit.Id).Context(cleanup).Do()
	}()
	info := &ListingInfo{Package: pkg, Listings: []ListingText{}, Images: []ListingImages{}}
	if d, err := c.service.Edits.Details.Get(pkg, edit.Id).Context(ctx).Do(); err == nil && d != nil {
		info.DefaultLanguage, info.ContactWebsite, info.ContactEmail = d.DefaultLanguage, d.ContactWebsite, d.ContactEmail
	}
	ls, err := c.service.Edits.Listings.List(pkg, edit.Id).Context(ctx).Do()
	if err != nil {
		return nil, fmt.Errorf("listings.list: %w", err)
	}
	for _, l := range ls.Listings {
		if language != "" && l.Language != language {
			continue
		}
		info.Listings = append(info.Listings, ListingText{Language: l.Language, Title: l.Title, ShortDescription: l.ShortDescription, FullDescription: l.FullDescription, Video: l.Video})
		for _, t := range ImageTypes {
			imgs, err := c.service.Edits.Images.List(pkg, edit.Id, l.Language, t).Context(ctx).Do()
			if err != nil {
				return nil, fmt.Errorf("images.list %s/%s: %w", l.Language, t, err)
			}
			if len(imgs.Images) == 0 {
				continue
			}
			li := ListingImages{Language: l.Language, Type: t, Count: len(imgs.Images)}
			for _, im := range imgs.Images {
				li.URLs = append(li.URLs, im.Url)
			}
			info.Images = append(info.Images, li)
		}
	}
	return info, nil
}
