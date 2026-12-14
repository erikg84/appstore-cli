package config

import (
	"os"
	"regexp"
	"strings"
)

var (
	firebaseProjectRe = regexp.MustCompile(`^[a-z][a-z0-9-]{4,28}[a-z0-9]$`)
	ga4PropertyRe     = regexp.MustCompile(`^[0-9]{5,15}$`)
)

// ValidFirebaseProject reports whether s looks like a Firebase/GCP project id (an id, never an API key).
func ValidFirebaseProject(s string) bool { return firebaseProjectRe.MatchString(s) }

// ValidGA4Property reports whether s is a numeric GA4 property id.
func ValidGA4Property(s string) bool { return ga4PropertyRe.MatchString(s) }

func aliasEnv(alias string) string {
	var b strings.Builder
	for _, r := range strings.ToUpper(alias) {
		if (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

// FirebaseTarget is the resolved Firebase project and GA4 property of one app with where each came from.
type FirebaseTarget struct {
	Project        string `json:"firebase_project,omitempty"`
	ProjectSource  string `json:"firebase_project_source,omitempty"` // env | profile | registry | env-global
	Property       string `json:"ga4_property,omitempty"`
	PropertySource string `json:"ga4_property_source,omitempty"` // env | profile | registry
}

// ResolveFirebase picks the project and property for an app: APPCTL_FIREBASE_PROJECT_<ALIAS> /
// APPCTL_GA4_PROPERTY_<ALIAS>, then the saved profile, then the registry, and for the project finally the
// process-wide FIREBASE_PROJECT_ID. prof may be nil.
func ResolveFirebase(alias string, app App, prof *Profile) FirebaseTarget {
	var t FirebaseTarget
	key := aliasEnv(alias)
	switch {
	case os.Getenv("APPCTL_FIREBASE_PROJECT_"+key) != "":
		t.Project, t.ProjectSource = os.Getenv("APPCTL_FIREBASE_PROJECT_"+key), "env"
	case prof != nil && prof.FirebaseProject != "":
		t.Project, t.ProjectSource = prof.FirebaseProject, "profile"
	case app.FirebaseProjectID != "":
		t.Project, t.ProjectSource = app.FirebaseProjectID, "registry"
	default:
		if e, ok := FirebaseApp(alias); ok && e.FirebaseProject != "" && ValidFirebaseProject(e.FirebaseProject) {
			t.Project, t.ProjectSource = e.FirebaseProject, "apps-file"
		} else if os.Getenv("FIREBASE_PROJECT_ID") != "" {
			t.Project, t.ProjectSource = os.Getenv("FIREBASE_PROJECT_ID"), "env-global"
		}
	}
	switch {
	case os.Getenv("APPCTL_GA4_PROPERTY_"+key) != "":
		t.Property, t.PropertySource = os.Getenv("APPCTL_GA4_PROPERTY_"+key), "env"
	case prof != nil && prof.GA4Property != "":
		t.Property, t.PropertySource = prof.GA4Property, "profile"
	case app.GA4PropertyID != "":
		t.Property, t.PropertySource = app.GA4PropertyID, "registry"
	}
	return t
}
