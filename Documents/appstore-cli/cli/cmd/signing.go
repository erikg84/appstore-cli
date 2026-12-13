package cmd

import (
	"fmt"
	"regexp"
	"sort"
	"strings"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/envelope"
	"github.com/spf13/cobra"
)

// distributionCertLimit is Apple's per-team limit of Distribution certificates.
const distributionCertLimit = 3

type signingLink struct {
	ID     string `json:"id"`
	Name   string `json:"name,omitempty"`
	Type   string `json:"type,omitempty"`
	State  string `json:"state,omitempty"`
	Active *bool  `json:"active,omitempty"`
}

type clutterHint struct {
	Clutter bool     `json:"clutter"`
	Reasons []string `json:"reasons"`
	KeepID  string   `json:"keep_id,omitempty"`
}

type signingCert struct {
	ID           string        `json:"id"`
	Type         string        `json:"type"`
	DisplayName  string        `json:"display_name"`
	Name         string        `json:"name,omitempty"`
	Platform     string        `json:"platform,omitempty"`
	SerialNumber string        `json:"serial_number,omitempty"`
	ExpiresAt    string        `json:"expires_at,omitempty"`
	DaysLeft     *int          `json:"days_left,omitempty"`
	Expired      bool          `json:"expired"`
	Active       bool          `json:"active"`
	Distribution bool          `json:"distribution"`
	Profiles     []signingLink `json:"profiles"`
	Clutter      clutterHint   `json:"clutter"`
}

type signingCertsSummary struct {
	Total                int      `json:"total"`
	DistributionTotal    int      `json:"distribution_total"`
	DistributionActive   int      `json:"distribution_active"`
	DistributionLimit    int      `json:"distribution_limit"`
	ExpiringWithin60Days []string `json:"expiring_within_60_days"`
	ClutterCount         int      `json:"clutter_count"`
}

type signingCertsResult struct {
	Certificates []signingCert       `json:"certificates"`
	Summary      signingCertsSummary `json:"summary"`
}

type signingProfile struct {
	ID           string        `json:"id"`
	Name         string        `json:"name"`
	State        string        `json:"state"`
	Type         string        `json:"type"`
	Platform     string        `json:"platform,omitempty"`
	UUID         string        `json:"uuid,omitempty"`
	BundleID     string        `json:"bundle_id,omitempty"`
	App          string        `json:"app,omitempty"` // registry alias when the bundle id maps to one
	ExpiresAt    string        `json:"expires_at,omitempty"`
	DaysLeft     *int          `json:"days_left,omitempty"`
	Expired      bool          `json:"expired"`
	Certificates []signingLink `json:"certificates"`
	Clutter      clutterHint   `json:"clutter"`
}

type signingProfilesSummary struct {
	Total        int `json:"total"`
	Active       int `json:"active"`
	Invalid      int `json:"invalid"`
	ClutterCount int `json:"clutter_count"`
}

type signingProfilesResult struct {
	App      string                 `json:"app,omitempty"`
	BundleID string                 `json:"bundle_id,omitempty"`
	Profiles []signingProfile       `json:"profiles"`
	Summary  signingProfilesSummary `json:"summary"`
}

type signingGuard struct {
	Name   string `json:"name"`
	Passed bool   `json:"passed"`
	Detail string `json:"detail"`
}

// signingActionResult is the result of `signing profiles delete` / `signing certs revoke`.
type signingActionResult struct {
	Action  string         `json:"action"` // profiles delete | certs revoke
	Mode    string         `json:"mode"`   // dry-run | applied | refused
	Target  map[string]any `json:"target"`
	Guards  []signingGuard `json:"guards"`
	Applied bool           `json:"applied"`
	Summary string         `json:"summary"`
}

func newSigningCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "signing", Short: "Inspect and clean up signing certificates and provisioning profiles (App Store Connect)"}
	certs := &cobra.Command{Use: "certs", Short: "Signing certificates"}
	profiles := &cobra.Command{Use: "profiles", Short: "Provisioning profiles"}
	certs.AddCommand(newSigningCertsList(), newSigningCertsRevoke())
	profiles.AddCommand(newSigningProfilesList(), newSigningProfilesDelete())
	cmd.AddCommand(certs, profiles)
	return cmd
}

func isActiveCert(c asc.Certificate) bool {
	if c.ExpirationDate == "" {
		return true
	}
	if _, ok := daysLeft(c.ExpirationDate, nowFn()); !ok {
		return true
	}
	return parseTS(c.ExpirationDate).After(nowFn())
}

func isDistribution(c asc.Certificate) bool { return strings.Contains(c.Type, "DISTRIBUTION") }

func boolPtr(b bool) *bool { return &b }

func dayPtr(ts string) (*int, bool) {
	dl, ok := daysLeft(ts, nowFn())
	if !ok {
		return nil, false
	}
	return &dl, dl < 0
}

var stemRules = []*regexp.Regexp{
	regexp.MustCompile(`\s*\(\d+\)$`),
	regexp.MustCompile(`[\s_-]*\d{4}[-_]?\d{2}[-_]?\d{2}$`),
	regexp.MustCompile(`[\s_-]*(copy|old|new|backup)$`),
	regexp.MustCompile(`[\s_-]+\d+$`),
}

// nameStem strips the suffixes that make duplicates ("x", "x (1)", "x 2026-11-02").
func nameStem(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	for changed := true; changed; {
		changed = false
		for _, r := range stemRules {
			if n := r.ReplaceAllString(s, ""); n != s && n != "" {
				s, changed = n, true
			}
		}
	}
	return s
}

// analyseProfiles marks clutter: invalid/expired profiles, profiles that
// reference no active certificate, and duplicates by (bundle, type, name stem).
func analyseProfiles(profs []asc.Profile, certs []asc.Certificate) map[string]clutterHint {
	certByID := map[string]asc.Certificate{}
	for _, c := range certs {
		certByID[c.ID] = c
	}
	out := map[string]clutterHint{}
	groups := map[string][]asc.Profile{}
	for _, p := range profs {
		groups[p.BundleID+"|"+p.Type+"|"+nameStem(p.Name)] = append(groups[p.BundleID+"|"+p.Type+"|"+nameStem(p.Name)], p)
	}
	for _, p := range profs {
		h := clutterHint{Reasons: []string{}}
		if p.State == "INVALID" {
			h.Reasons = append(h.Reasons, "state INVALID")
		}
		if dl, ok := daysLeft(p.ExpirationDate, nowFn()); ok && dl < 0 {
			h.Reasons = append(h.Reasons, "expired")
		}
		active := 0
		for _, id := range p.CertificateIDs {
			if c, ok := certByID[id]; ok && isActiveCert(c) {
				active++
			}
		}
		if active == 0 {
			h.Reasons = append(h.Reasons, "references no active certificate")
		}
		g := groups[p.BundleID+"|"+p.Type+"|"+nameStem(p.Name)]
		if len(g) > 1 {
			keep := g[0]
			for _, o := range g[1:] {
				if o.ExpirationDate > keep.ExpirationDate || (o.ExpirationDate == keep.ExpirationDate && o.ID > keep.ID) {
					keep = o
				}
			}
			if keep.ID != p.ID {
				h.Reasons = append(h.Reasons, "duplicate by name stem; keep "+keep.ID)
				h.KeepID = keep.ID
			}
		}
		h.Clutter = len(h.Reasons) > 0
		out[p.ID] = h
	}
	return out
}

// bundleAliases maps ASC bundle ids to registry aliases (best effort).
func bundleAliases(client *asc.Client) map[string]string {
	out := map[string]string{}
	apps, err := client.ListApps()
	if err != nil {
		return out
	}
	byID := map[string]string{}
	for alias, a := range config.Apps {
		if a.ASCAppID != "" {
			byID[a.ASCAppID] = alias
		}
	}
	for _, a := range apps {
		if alias, ok := byID[a.ASCID]; ok && a.PlayPackage != "" {
			out[a.PlayPackage] = alias
		}
	}
	return out
}

func newSigningCertsList() *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "Certificates with expiry, the profiles that use them and the Distribution count vs the limit of 3",
		Long: `Lists the team's signing certificates (App Store Connect API, read-only; needs an Admin key).
Each entry: id, type, display name, expiry, days left, active (not expired), distribution,
the profiles that reference it (so you can see what a revoke would break) and a clutter
hint (expired certificate, or a Distribution certificate nothing uses). summary shows
Distribution certificates against Apple's limit of 3 and the ones expiring within 60 days.`,
		Example: `  appctl signing certs list
  appctl signing certs list -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("signing certs list"); err != nil {
				return die(err)
			}
			setStore("apple")
			client := newASCClient()
			certs, err := client.ListCertificates()
			if err != nil {
				return die(err)
			}
			profs, err := client.ListProfiles()
			if err != nil {
				return die(err)
			}
			res := signingCertsResult{Certificates: []signingCert{}, Summary: signingCertsSummary{DistributionLimit: distributionCertLimit, ExpiringWithin60Days: []string{}}}
			for _, c := range certs {
				dl, expired := dayPtr(c.ExpirationDate)
				sc := signingCert{ID: c.ID, Type: c.Type, DisplayName: c.DisplayName, Name: c.Name, Platform: c.Platform, SerialNumber: c.SerialNumber,
					ExpiresAt: c.ExpirationDate, DaysLeft: dl, Expired: expired, Active: isActiveCert(c), Distribution: isDistribution(c), Profiles: []signingLink{}, Clutter: clutterHint{Reasons: []string{}}}
				for _, p := range profs {
					for _, id := range p.CertificateIDs {
						if id == c.ID {
							sc.Profiles = append(sc.Profiles, signingLink{ID: p.ID, Name: p.Name, Type: p.Type, State: p.State})
						}
					}
				}
				if expired {
					sc.Clutter.Reasons = append(sc.Clutter.Reasons, "expired")
				}
				if sc.Distribution && len(sc.Profiles) == 0 {
					sc.Clutter.Reasons = append(sc.Clutter.Reasons, "no profile references this certificate")
				}
				sc.Clutter.Clutter = len(sc.Clutter.Reasons) > 0
				if sc.Clutter.Clutter {
					res.Summary.ClutterCount++
				}
				if sc.Distribution {
					res.Summary.DistributionTotal++
					if sc.Active {
						res.Summary.DistributionActive++
					}
				}
				if dl != nil && *dl >= 0 && *dl <= 60 {
					res.Summary.ExpiringWithin60Days = append(res.Summary.ExpiringWithin60Days, fmt.Sprintf("%s (%d days)", c.ID, *dl))
				}
				res.Certificates = append(res.Certificates, sc)
			}
			res.Summary.Total = len(res.Certificates)
			if res.Summary.DistributionTotal >= distributionCertLimit {
				warn("SIGNING_DISTRIBUTION_AT_LIMIT", fmt.Sprintf("%d Distribution certificates: at Apple's limit of %d; creating another fails", res.Summary.DistributionTotal, distributionCertLimit))
			}
			if len(res.Summary.ExpiringWithin60Days) > 0 {
				warn("SIGNING_CERT_EXPIRING", "certificate(s) expire within 60 days: "+strings.Join(res.Summary.ExpiringWithin60Days, ", "))
			}
			return render(res, func() {
				if !noHeader {
					fmt.Printf("%-12s %-20s %-34s %-11s %-9s %-8s %s\n", "ID", "TYPE", "NAME", "EXPIRES", "DAYS", "PROFILES", "CLUTTER")
				}
				for _, c := range res.Certificates {
					days := "-"
					if c.DaysLeft != nil {
						days = fmt.Sprint(*c.DaysLeft)
					}
					fmt.Printf("%-12s %-20s %-34s %-11s %-9s %-8d %s\n", trim(c.ID, 12), trim(c.Type, 20), trim(c.DisplayName, 34), datePart(c.ExpiresAt), days, len(c.Profiles), strings.Join(c.Clutter.Reasons, "; "))
				}
				fmt.Printf("\n%d certificates; Distribution %d active of %d (limit %d)\n", res.Summary.Total, res.Summary.DistributionActive, res.Summary.DistributionTotal, distributionCertLimit)
			})
		},
	}
}

func newSigningProfilesList() *cobra.Command {
	var appRef string
	cmd := &cobra.Command{
		Use:   "list",
		Short: "Provisioning profiles with bundle id, state, type, expiry, certificates and clutter hints",
		Long: `Lists provisioning profiles (App Store Connect API, read-only). --app narrows to the
bundle id of that app. Each entry: id, name, state (ACTIVE|INVALID), type (IOS_APP_STORE...),
bundle id (and the registry alias when known), expiry, days left, the certificates it
embeds and a clutter hint: state INVALID, expired, references no active certificate, or a
duplicate by name stem (the newest of a group is the one to keep).`,
		Example: `  appctl signing profiles list
  appctl signing profiles list --app weekend-playbook -o json`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("signing profiles list"); err != nil {
				return die(err)
			}
			setStore("apple")
			client := newASCClient()
			res := signingProfilesResult{Profiles: []signingProfile{}}
			if appRef != "" {
				alias, app, err := resolveAppRef(appRef)
				if err != nil {
					return die(err)
				}
				if err := requireASCID(app, alias); err != nil {
					return die(err)
				}
				info, err := client.GetApp(app.ASCAppID)
				if err != nil {
					return die(err)
				}
				res.App, res.BundleID = alias, info.BundleID
			}
			certs, err := client.ListCertificates()
			if err != nil {
				return die(err)
			}
			profs, err := client.ListProfiles()
			if err != nil {
				return die(err)
			}
			clutter := analyseProfiles(profs, certs)
			aliases := bundleAliases(client)
			certByID := map[string]asc.Certificate{}
			for _, c := range certs {
				certByID[c.ID] = c
			}
			for _, p := range profs {
				if res.BundleID != "" && p.BundleID != res.BundleID {
					continue
				}
				res.Profiles = append(res.Profiles, toSigningProfile(p, certByID, clutter[p.ID], aliases))
			}
			res.Summary.Total = len(res.Profiles)
			for _, p := range res.Profiles {
				if p.State == "ACTIVE" {
					res.Summary.Active++
				}
				if p.State == "INVALID" {
					res.Summary.Invalid++
				}
				if p.Clutter.Clutter {
					res.Summary.ClutterCount++
				}
			}
			if res.Summary.ClutterCount > 0 {
				warn("SIGNING_PROFILE_CLUTTER", fmt.Sprintf("%d profile(s) look like clutter (see each profile's clutter.reasons); delete with `appctl signing profiles delete <id> --yes`", res.Summary.ClutterCount))
			}
			return render(res, func() {
				if !noHeader {
					fmt.Printf("%-12s %-30s %-8s %-18s %-30s %-11s %s\n", "ID", "NAME", "STATE", "TYPE", "BUNDLE", "EXPIRES", "CLUTTER")
				}
				for _, p := range res.Profiles {
					fmt.Printf("%-12s %-30s %-8s %-18s %-30s %-11s %s\n", trim(p.ID, 12), trim(p.Name, 30), p.State, trim(p.Type, 18), trim(p.BundleID, 30), datePart(p.ExpiresAt), strings.Join(p.Clutter.Reasons, "; "))
				}
				fmt.Printf("\n%d profiles (%d active, %d invalid, %d clutter)\n", res.Summary.Total, res.Summary.Active, res.Summary.Invalid, res.Summary.ClutterCount)
			})
		},
	}
	cmd.Flags().StringVar(&appRef, "app", "", "Only profiles of this app's bundle id")
	return cmd
}

func toSigningProfile(p asc.Profile, certByID map[string]asc.Certificate, h clutterHint, aliases map[string]string) signingProfile {
	dl, expired := dayPtr(p.ExpirationDate)
	sp := signingProfile{ID: p.ID, Name: p.Name, State: p.State, Type: p.Type, Platform: p.Platform, UUID: p.UUID, BundleID: p.BundleID, App: aliases[p.BundleID],
		ExpiresAt: p.ExpirationDate, DaysLeft: dl, Expired: expired, Certificates: []signingLink{}, Clutter: h}
	for _, id := range p.CertificateIDs {
		l := signingLink{ID: id}
		if c, ok := certByID[id]; ok {
			l.Name, l.Type, l.Active = orDefault(c.DisplayName, c.Name), c.Type, boolPtr(isActiveCert(c))
		}
		sp.Certificates = append(sp.Certificates, l)
	}
	if sp.Clutter.Reasons == nil {
		sp.Clutter.Reasons = []string{}
	}
	return sp
}

// resolveSigningTarget finds exactly one item by id or exact name.
func resolveSigningTarget[T any](kind, ref string, items []T, id, name func(T) string) (T, error) {
	var zero T
	for _, it := range items {
		if id(it) == ref {
			return it, nil
		}
	}
	var hits []T
	for _, it := range items {
		if name(it) == ref {
			hits = append(hits, it)
		}
	}
	switch len(hits) {
	case 0:
		return zero, apperr.Newf(apperr.CodeSigningTargetNotFound, "no %s matches %q (use an id or exact name from `appctl signing %ss list`)", kind, ref, kind)
	case 1:
		return hits[0], nil
	}
	ids := make([]string, len(hits))
	for i, h := range hits {
		ids[i] = id(h)
	}
	return zero, apperr.Newf(apperr.CodeSigningTargetAmbiguous, "%q matches %d %ss (%s); use the id", ref, len(hits), kind, strings.Join(ids, ", "))
}

func newSigningProfilesDelete() *cobra.Command {
	var yes, dryRun, allowActive bool
	var wantState, wantType string
	cmd := &cobra.Command{
		Use:   "delete <id|name>",
		Short: "Delete one provisioning profile (dry run unless --yes)",
		Long: `Deletes ONE provisioning profile by id (or exact name). A dry run unless --yes.

Guards, in order (every one is reported in result.guards):
  resolve         the id/name matches exactly one profile (a name shared by several profiles
                  is refused and the ids are listed: SIGNING_TARGET_AMBIGUOUS)
  fresh_read      the profile is read again from App Store Connect right before the decision
  state_type      with --state / --type the fresh state/type must equal them, otherwise
                  SIGNING_PROFILE_MISMATCH (use it to say "only delete INVALID profiles")
  not_last_active an ACTIVE profile that is the only ACTIVE one of its type for the bundle id
                  is refused (SIGNING_PROFILE_IN_USE) unless --allow-active
The result names the bundle id and the app the profile belongs to. Journaled. Irreversible
(a profile can be regenerated, not restored).`,
		Example: `  appctl signing profiles delete 7ZQ2ABCD12
  appctl signing profiles delete "venus appstore (old)" --state INVALID --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("signing profiles delete"); err != nil {
				return die(err)
			}
			setStore("apple")
			setMode(attemptMode(yes, dryRun))
			client := newASCClient()
			profs, err := client.ListProfiles()
			if err != nil {
				return die(err)
			}
			target, err := resolveSigningTarget("profile", args[0], profs, func(p asc.Profile) string { return p.ID }, func(p asc.Profile) string { return p.Name })
			if err != nil {
				return die(err)
			}
			res := signingActionResult{Action: "profiles delete", Mode: "dry-run", Guards: []signingGuard{}}
			res.Guards = append(res.Guards, signingGuard{Name: "resolve", Passed: true, Detail: fmt.Sprintf("matched profile %s %q", target.ID, target.Name)})
			fresh, err := client.GetProfile(target.ID)
			if err != nil {
				return die(err)
			}
			aliases := bundleAliases(client)
			app := aliases[fresh.BundleID]
			if app != "" {
				setApp(app)
			}
			res.Target = map[string]any{"id": fresh.ID, "name": fresh.Name, "state": fresh.State, "type": fresh.Type, "bundle_id": fresh.BundleID, "app": app,
				"expires_at": fresh.ExpirationDate, "certificate_ids": fresh.CertificateIDs}
			res.Guards = append(res.Guards, signingGuard{Name: "fresh_read", Passed: true, Detail: fmt.Sprintf("read again: state %s, type %s, bundle %s", fresh.State, fresh.Type, orDash(fresh.BundleID))})
			refuse := func(guard, detail string, e *apperr.Error) error {
				res.Guards = append(res.Guards, signingGuard{Name: guard, Passed: false, Detail: detail})
				res.Mode, res.Summary = "refused", e.Message
				setMode(envelope.ModeDryRun)
				_ = render(res, func() { fmt.Println("REFUSED: " + e.Message) })
				return e
			}
			if wantState != "" || wantType != "" {
				okState := wantState == "" || strings.EqualFold(fresh.State, wantState)
				okType := wantType == "" || strings.EqualFold(fresh.Type, wantType)
				if !okState || !okType {
					want := strings.TrimSpace(ifThen(wantState != "", "state "+wantState+" ") + ifThen(wantType != "", "type "+wantType))
					return refuse("state_type", "profile has state "+fresh.State+" and type "+fresh.Type,
						apperr.Newf(apperr.CodeSigningProfileMismatch, "refused: profile %s has state %s and type %s, not the requested %s", fresh.ID, fresh.State, fresh.Type, want))
				}
				res.Guards = append(res.Guards, signingGuard{Name: "state_type", Passed: true, Detail: "state/type match the request"})
			}
			if fresh.State == "ACTIVE" && !allowActive {
				others := 0
				for _, p := range profs {
					if p.ID != fresh.ID && p.State == "ACTIVE" && p.BundleID == fresh.BundleID && p.Type == fresh.Type {
						others++
					}
				}
				if others == 0 {
					return refuse("not_last_active", "no other ACTIVE "+fresh.Type+" profile for "+fresh.BundleID,
						apperr.Newf(apperr.CodeSigningProfileInUse, "refused: profile %s is the only ACTIVE %s profile for %s; pass --allow-active to delete it anyway", fresh.ID, fresh.Type, orDash(fresh.BundleID)))
				}
				res.Guards = append(res.Guards, signingGuard{Name: "not_last_active", Passed: true, Detail: fmt.Sprintf("%d other ACTIVE profile(s) of this type remain", others)})
			} else {
				res.Guards = append(res.Guards, signingGuard{Name: "not_last_active", Passed: true, Detail: ifThen(allowActive, "skipped (--allow-active)") + ifThen(!allowActive, "profile is not ACTIVE")})
			}
			label := fmt.Sprintf("profile %s %q (%s, %s) of %s", fresh.ID, fresh.Name, fresh.State, fresh.Type, orDefault(app, orDash(fresh.BundleID)))
			if yes && !dryRun {
				if err := client.DeleteProfile(fresh.ID); err != nil {
					return die(err)
				}
				res.Mode, res.Applied = "applied", true
				res.Summary = "deleted " + label
				setMode(envelope.ModeApplied)
				note("deleted profile " + fresh.ID + " for " + orDash(fresh.BundleID))
			} else {
				markNeedsYes(yes, dryRun)
				res.Summary = "would delete " + label + "; add --yes to apply"
				setMode(envelope.ModeDryRun)
			}
			return render(res, func() { fmt.Println(strings.ToUpper(res.Mode) + ": " + res.Summary) })
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Really delete (default: dry run)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Only report what would be deleted")
	cmd.Flags().StringVar(&wantState, "state", "", "Only delete if the profile's current state equals this (ACTIVE|INVALID)")
	cmd.Flags().StringVar(&wantType, "type", "", "Only delete if the profile's current type equals this (e.g. IOS_APP_STORE)")
	cmd.Flags().BoolVar(&allowActive, "allow-active", false, "Allow deleting the only ACTIVE profile of its type for the bundle id")
	return cmd
}

func newSigningCertsRevoke() *cobra.Command {
	var yes, dryRun bool
	cmd := &cobra.Command{
		Use:   "revoke <id|name>",
		Short: "Revoke one signing certificate (dry run unless --yes; refuses while profiles use it)",
		Long: `Revokes ONE certificate by id (or exact display name). A dry run unless --yes.

Guards (every one is reported in result.guards):
  resolve           the id/name matches exactly one certificate
  no_profiles       REFUSES (SIGNING_CERT_IN_USE) while any provisioning profile still
                    references the certificate; the profiles are listed. Delete them first
                    with appctl signing profiles delete.
  not_last_active   REFUSES (SIGNING_LAST_DISTRIBUTION_CERT) when it is the only active
                    (non-expired) Distribution certificate of the team
Journaled. Irreversible: a revoked certificate cannot be restored and builds signed with it
stop validating.`,
		Example: `  appctl signing certs revoke ABC123DEF4
  appctl signing certs revoke ABC123DEF4 --yes`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := noServer("signing certs revoke"); err != nil {
				return die(err)
			}
			setStore("apple")
			setMode(attemptMode(yes, dryRun))
			client := newASCClient()
			certs, err := client.ListCertificates()
			if err != nil {
				return die(err)
			}
			target, err := resolveSigningTarget("certificate", args[0], certs, func(c asc.Certificate) string { return c.ID }, func(c asc.Certificate) string { return c.DisplayName })
			if err != nil {
				return die(err)
			}
			res := signingActionResult{Action: "certs revoke", Mode: "dry-run", Guards: []signingGuard{}}
			res.Target = map[string]any{"id": target.ID, "type": target.Type, "display_name": target.DisplayName, "expires_at": target.ExpirationDate, "active": isActiveCert(target), "distribution": isDistribution(target)}
			res.Guards = append(res.Guards, signingGuard{Name: "resolve", Passed: true, Detail: fmt.Sprintf("matched certificate %s %q", target.ID, target.DisplayName)})
			refuse := func(guard, detail string, e *apperr.Error) error {
				res.Guards = append(res.Guards, signingGuard{Name: guard, Passed: false, Detail: detail})
				res.Mode, res.Summary = "refused", e.Message
				setMode(envelope.ModeDryRun)
				_ = render(res, func() { fmt.Println("REFUSED: " + e.Message) })
				return e
			}
			profs, err := client.ListProfiles() // fresh relationships, read right before the decision
			if err != nil {
				return die(err)
			}
			var users []string
			var userRows []map[string]string
			for _, p := range profs {
				for _, id := range p.CertificateIDs {
					if id == target.ID {
						users = append(users, p.ID)
						userRows = append(userRows, map[string]string{"id": p.ID, "name": p.Name, "state": p.State, "bundle_id": p.BundleID})
					}
				}
			}
			res.Target["referenced_by_profiles"] = userRows
			if len(users) > 0 {
				sort.Strings(users)
				return refuse("no_profiles", fmt.Sprintf("%d profile(s) reference this certificate: %s", len(users), strings.Join(users, ", ")),
					apperr.Newf(apperr.CodeSigningCertInUse, "refused: certificate %s (%s) is still referenced by %d profile(s): %s; delete those profiles first", target.ID, orDefault(target.DisplayName, target.Type), len(users), strings.Join(users, ", ")))
			}
			res.Guards = append(res.Guards, signingGuard{Name: "no_profiles", Passed: true, Detail: "no profile references this certificate"})
			if isDistribution(target) && isActiveCert(target) {
				others := 0
				for _, c := range certs {
					if c.ID != target.ID && isDistribution(c) && isActiveCert(c) {
						others++
					}
				}
				if others == 0 {
					return refuse("not_last_active", "no other active Distribution certificate exists",
						apperr.Newf(apperr.CodeSigningLastDistCert, "refused: certificate %s is the only active distribution certificate; revoking it would leave the team unable to sign App Store builds", target.ID))
				}
				res.Guards = append(res.Guards, signingGuard{Name: "not_last_active", Passed: true, Detail: fmt.Sprintf("%d other active Distribution certificate(s) remain", others)})
			} else {
				res.Guards = append(res.Guards, signingGuard{Name: "not_last_active", Passed: true, Detail: "not an active Distribution certificate"})
			}
			label := fmt.Sprintf("certificate %s %q (%s)", target.ID, target.DisplayName, target.Type)
			if yes && !dryRun {
				if err := client.RevokeCertificate(target.ID); err != nil {
					return die(err)
				}
				res.Mode, res.Applied = "applied", true
				res.Summary = "revoked " + label
				setMode(envelope.ModeApplied)
				note("revoked certificate " + target.ID)
			} else {
				markNeedsYes(yes, dryRun)
				res.Summary = "would revoke " + label + "; add --yes to apply"
				setMode(envelope.ModeDryRun)
			}
			return render(res, func() { fmt.Println(strings.ToUpper(res.Mode) + ": " + res.Summary) })
		},
	}
	cmd.Flags().BoolVar(&yes, "yes", false, "Really revoke (default: dry run)")
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Only report what would be revoked")
	return cmd
}
