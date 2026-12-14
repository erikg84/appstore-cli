package cmd

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/dallaslabs/appctl/core/apperr"
	"github.com/dallaslabs/appctl/core/asc"
	"github.com/dallaslabs/appctl/core/config"
	"github.com/dallaslabs/appctl/core/play"
	"github.com/dallaslabs/appctl/core/store"
)

type apiError struct {
	Error string `json:"error"`
}

func ascClient() *asc.Client {
	if cur.store == "" {
		setStore("apple")
	}
	creds := config.Load()
	return asc.NewClient(creds.ASCKeyID, creds.ASCIssuerID, creds.ASCKeyFile)
}

func ascAnalyticsClient() *asc.Client {
	if cur.store == "" {
		setStore("apple")
	}
	creds := config.Load()
	return asc.NewClient(creds.ASCAnalyticsKeyID, creds.ASCAnalyticsIssuerID, creds.ASCAnalyticsKeyFile)
}

func playClient() (*play.Client, error) {
	if cur.store == "" {
		setStore("google")
	}
	creds := config.Load()
	return play.NewClient(creds.PlayKeyFile)
}

func die(err error) error {
	return err
}

func appByAlias(alias string) (config.App, error) {
	app, ok := config.Apps[alias]
	if !ok {
		return config.App{}, apperr.Newf(apperr.CodeUnknownApp, "unknown app %q (run `appctl apps` for the aliases)", alias)
	}
	setApp(alias)
	return app, nil
}

func appSummaries() []store.AppSummary {
	aliases := make([]string, 0, len(config.Apps))
	for alias := range config.Apps {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)

	apps := make([]store.AppSummary, 0, len(aliases))
	for _, alias := range aliases {
		app := config.Apps[alias]
		sum := store.AppSummary{
			Alias:       alias,
			Name:        app.Name,
			ASCID:       app.ASCAppID,
			PlayPackage: app.PlayPackage,
			Retired:     app.Retired,
			RetiredNote: app.RetiredNote,
		}
		t := resolveFirebaseFor(alias, app)
		sum.FirebaseProject, sum.GA4Property = t.Project, t.Property
		apps = append(apps, sum)
	}
	return apps
}

// normalizeStore maps any accepted spelling to ios, android or both (the vocabulary of the data commands).
func normalizeStore(value string) (string, error) {
	c, err := parseStore(value)
	if err != nil {
		return "", err
	}
	switch c {
	case "apple":
		return "ios", nil
	case "google":
		return "android", nil
	}
	return "both", nil
}

func wantsIOS(storeName string) bool {
	return storeName == "ios" || storeName == "both"
}

func wantsAndroid(storeName string) bool {
	return storeName == "android" || storeName == "both"
}

// render stores the command's result for the central handler (which wraps it
// in the v2 envelope for -o json) and, in table mode, prints the table.
func render(value any, table func()) error {
	cur.result, cur.hasResult = value, true
	if outputFormat == "json" {
		return nil
	}
	table()
	return nil
}

// serverClient is the HTTP client used for --server proxy calls.
var serverClient = &http.Client{Timeout: 60 * time.Second}

func fetchServerJSON(path string, query url.Values, target any) error {
	base := strings.TrimRight(serverAddr, "/")
	endpoint := base + path
	if len(query) > 0 {
		endpoint += "?" + query.Encode()
	}

	resp, err := serverClient.Get(endpoint)
	if err != nil {
		return apperr.Wrap(apperr.CodeServerUnreachable, fmt.Errorf("appctl-server unreachable at %s: %w", base, err))
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 300 {
		var apiErr apiError
		msg := fmt.Sprintf("appctl-server returned %s", resp.Status)
		if err := json.NewDecoder(resp.Body).Decode(&apiErr); err == nil && apiErr.Error != "" {
			msg += ": " + apiErr.Error
		}
		return apperr.New(apperr.CodeServerError, msg).WithUpstream(&apperr.Upstream{Store: "server", HTTPStatus: resp.StatusCode, Detail: apiErr.Error})
	}
	return json.NewDecoder(resp.Body).Decode(target)
}

func trim(value string, n int) string {
	value = strings.TrimSpace(value)
	if len(value) <= n {
		return value
	}
	if n <= 3 {
		return value[:n]
	}
	return value[:n-3] + "..."
}

func listPlayUsers() ([]store.AppUser, error) {
	if strings.TrimSpace(os.Getenv("PLAY_DEVELOPER_ACCOUNT")) == "" {
		return nil, nil
	}
	client, err := playClient()
	if err != nil {
		return nil, err
	}
	return client.ListUsers("")
}

// requireASCID fails clearly for apps that have no App Store Connect id
// (for example Android-only apps) instead of calling the API with an empty id.
func requireASCID(app config.App, alias string) error {
	if app.ASCAppID == "" {
		return apperr.Newf(apperr.CodeNoASCID, "app %q has no App Store Connect ID (Android-only?); this command needs an iOS app", alias)
	}
	return nil
}

// activeAliases is the alias list of every --all style command: retired apps are skipped with a warning naming them.
func activeAliases() []string {
	active, retired := config.ActiveAliases()
	if len(retired) > 0 {
		warn("APPS_RETIRED_SKIPPED", "skipped retired apps ("+strings.Join(retired, ", ")+"): their store ids are dead; pass the alias explicitly to include one")
	}
	return active
}
