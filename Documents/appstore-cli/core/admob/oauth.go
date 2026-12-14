// Package admob reads AdMob data (read-only). The AdMob API v1 does not accept service accounts, so it needs an OAuth
// user grant with the admob.readonly scope: appctl admob login runs the installed-app flow (loopback redirect + PKCE)
// and stores only a refresh token in the file named by ADMOB_TOKEN_FILE.
package admob

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/oauth2"
)

// Scope is the only scope appctl ever requests.
const Scope = "https://www.googleapis.com/auth/admob.readonly"

// Errors the commands turn into HUMAN_ACTION_REQUIRED with the exact step.
var (
	ErrNoClient = errors.New("no OAuth client configured: set ADMOB_CLIENT_FILE (Google Cloud OAuth client of type Desktop app, JSON) or ADMOB_CLIENT_ID and ADMOB_CLIENT_SECRET")
	ErrNoToken  = errors.New("no AdMob authorization: run appctl admob login")
)

// ClientConfig is the OAuth client (not a secret of the user, but never printed).
type ClientConfig struct {
	ClientID     string
	ClientSecret string
	AuthURL      string
	TokenURL     string
}

// LoadClientConfig reads the OAuth client from ADMOB_CLIENT_FILE (the JSON Google lets you download, "installed" or "web")
// or from ADMOB_CLIENT_ID / ADMOB_CLIENT_SECRET.
func LoadClientConfig() (ClientConfig, error) {
	cfg := ClientConfig{AuthURL: "https://accounts.google.com/o/oauth2/v2/auth", TokenURL: "https://oauth2.googleapis.com/token"}
	if f := strings.TrimSpace(os.Getenv("ADMOB_CLIENT_FILE")); f != "" {
		data, err := os.ReadFile(f)
		if err != nil {
			return cfg, fmt.Errorf("%w (ADMOB_CLIENT_FILE is not readable)", ErrNoClient)
		}
		var doc struct {
			Installed, Web struct {
				ClientID     string `json:"client_id"`
				ClientSecret string `json:"client_secret"`
			}
		}
		if err := json.Unmarshal(data, &doc); err != nil {
			return cfg, fmt.Errorf("ADMOB_CLIENT_FILE is not the OAuth client JSON: %w", ErrNoClient)
		}
		c := doc.Installed
		if c.ClientID == "" {
			c = doc.Web
		}
		cfg.ClientID, cfg.ClientSecret = c.ClientID, c.ClientSecret
	} else {
		cfg.ClientID, cfg.ClientSecret = os.Getenv("ADMOB_CLIENT_ID"), os.Getenv("ADMOB_CLIENT_SECRET")
	}
	if cfg.ClientID == "" {
		return cfg, ErrNoClient
	}
	return cfg, nil
}

// TokenFile is where the refresh token lives (ADMOB_TOKEN_FILE, default ~/.config/appctl/keys/admob-token.json).
func TokenFile() string {
	if f := strings.TrimSpace(os.Getenv("ADMOB_TOKEN_FILE")); f != "" {
		return f
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, ".config", "appctl", "keys", "admob-token.json")
}

type tokenDoc struct {
	RefreshToken string `json:"refresh_token"`
	Scope        string `json:"scope"`
	Created      string `json:"created"`
}

type pendingDoc struct {
	Verifier string `json:"verifier"`
	State    string `json:"state"`
	Port     int    `json:"port"`
}

func writePrivate(path string, v any) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, _ := json.MarshalIndent(v, "", "  ")
	return os.WriteFile(path, data, 0o600)
}

// HasToken reports whether a refresh token is stored (never its value).
func HasToken() bool {
	var d tokenDoc
	data, err := os.ReadFile(TokenFile())
	return err == nil && json.Unmarshal(data, &d) == nil && d.RefreshToken != ""
}

func randString(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// LoginSession is a started installed-app flow: a loopback listener and the URL the owner opens.
type LoginSession struct {
	cfg      ClientConfig
	ln       net.Listener
	pending  pendingDoc
	URL      string
	Redirect string
}

// StartLogin listens on 127.0.0.1 (port 0 = any free port), saves the PKCE verifier next to the token file and returns the URL.
func StartLogin(cfg ClientConfig, port int) (*LoginSession, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	p := ln.Addr().(*net.TCPAddr).Port
	s := &LoginSession{cfg: cfg, ln: ln, pending: pendingDoc{Verifier: randString(48), State: randString(16), Port: p}}
	s.Redirect = fmt.Sprintf("http://127.0.0.1:%d", p)
	sum := sha256.Sum256([]byte(s.pending.Verifier))
	q := url.Values{
		"client_id": {cfg.ClientID}, "redirect_uri": {s.Redirect}, "response_type": {"code"}, "scope": {Scope},
		"access_type": {"offline"}, "prompt": {"consent"}, "state": {s.pending.State},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(sum[:])}, "code_challenge_method": {"S256"},
	}
	s.URL = cfg.AuthURL + "?" + q.Encode()
	if err := writePrivate(TokenFile()+".pending", s.pending); err != nil {
		ln.Close()
		return nil, err
	}
	return s, nil
}

// Wait serves the redirect and returns the authorization code (state is checked).
func (s *LoginSession) Wait(ctx context.Context) (string, error) {
	type res struct {
		code string
		err  error
	}
	ch := make(chan res, 1)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("code") == "" && q.Get("error") == "" {
			http.NotFound(w, r)
			return
		}
		switch {
		case q.Get("error") != "":
			fmt.Fprintln(w, "Authorization was refused. You can close this tab.")
			ch <- res{err: fmt.Errorf("authorization refused: %s", q.Get("error"))}
		case q.Get("state") != s.pending.State:
			fmt.Fprintln(w, "State mismatch. Start appctl admob login again.")
			ch <- res{err: errors.New("state mismatch in the redirect")}
		default:
			fmt.Fprintln(w, "appctl is authorized for read-only AdMob access. You can close this tab.")
			ch <- res{code: q.Get("code")}
		}
	})}
	go srv.Serve(s.ln)
	defer srv.Close()
	select {
	case r := <-ch:
		return r.code, r.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// Close stops listening (the pending PKCE file stays so --code can finish the flow later).
func (s *LoginSession) Close() { s.ln.Close() }

// ParseCode accepts a bare code or the whole redirect URL the browser ended on.
func ParseCode(v string) string {
	v = strings.TrimSpace(v)
	if strings.Contains(v, "code=") {
		if u, err := url.Parse(v); err == nil && u.Query().Get("code") != "" {
			return u.Query().Get("code")
		}
		if i := strings.Index(v, "code="); i >= 0 {
			c := v[i+5:]
			if j := strings.IndexAny(c, "&# "); j >= 0 {
				c = c[:j]
			}
			return c
		}
	}
	return v
}

// Exchange turns the code into a refresh token and stores it (mode 0600). verifier/redirect come from the pending file
// when empty (the --code path of a login that was started earlier).
func Exchange(ctx context.Context, cfg ClientConfig, code, redirect, verifier string) error {
	if redirect == "" || verifier == "" {
		var p pendingDoc
		data, err := os.ReadFile(TokenFile() + ".pending")
		if err != nil || json.Unmarshal(data, &p) != nil || p.Verifier == "" {
			return errors.New("no login in progress: run appctl admob login first (it saves the PKCE verifier next to the token file)")
		}
		redirect, verifier = fmt.Sprintf("http://127.0.0.1:%d", p.Port), p.Verifier
	}
	oc := &oauth2.Config{ClientID: cfg.ClientID, ClientSecret: cfg.ClientSecret, RedirectURL: redirect, Scopes: []string{Scope}, Endpoint: oauth2.Endpoint{AuthURL: cfg.AuthURL, TokenURL: cfg.TokenURL}}
	tok, err := oc.Exchange(ctx, ParseCode(code), oauth2.SetAuthURLParam("code_verifier", verifier))
	if err != nil {
		return fmt.Errorf("token exchange failed: %w", err)
	}
	if tok.RefreshToken == "" {
		return errors.New("Google returned no refresh token; revoke the app at myaccount.google.com/permissions and run appctl admob login again")
	}
	if err := writePrivate(TokenFile(), tokenDoc{RefreshToken: tok.RefreshToken, Scope: Scope, Created: time.Now().UTC().Format(time.RFC3339)}); err != nil {
		return err
	}
	_ = os.Remove(TokenFile() + ".pending")
	return nil
}
