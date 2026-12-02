package main

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
)

// Google does not allow calendar scopes in the device authorization flow
// (only openid/email/profile, Drive file scopes and YouTube), so the plugin
// uses the authorization code flow with PKCE and a loopback redirect: the
// user opens the consent URL on any machine, the browser ends on
// http://127.0.0.1:<port>/?code=… (nothing listens there) and the user pastes
// that address back.
const (
	scopeCalendarRO = "https://www.googleapis.com/auth/calendar.readonly"
	redirectURI     = "http://127.0.0.1:38519"
	maxBody         = 8 << 20
	requestTimeout  = 30 * time.Second
)

// endpoints are the Google URLs (replaced in tests).
type endpoints struct{ Auth, Token, Revoke, API string }

func defaultEndpoints() endpoints {
	return endpoints{
		Auth:   "https://accounts.google.com/o/oauth2/v2/auth",
		Token:  "https://oauth2.googleapis.com/token",
		Revoke: "https://oauth2.googleapis.com/revoke",
		API:    "https://www.googleapis.com/calendar/v3",
	}
}

// oauthClient is the "Desktop app" OAuth client of the user.
type oauthClient struct{ ID, Secret string }

var (
	errAuth         = errors.New("Google rejected the credentials")
	errTooLarge     = errors.New("response too large")
	errInvalidReply = errors.New("invalid reply")
	safeCode        = regexp.MustCompile(`^[a-z_]{1,40}$`)
)

// oauthError is an error answer of the token endpoint; Code is Google's
// "error" value (only letters and underscores, never a body).
type oauthError struct{ Code string }

func (e *oauthError) Error() string { return "Google OAuth error: " + e.Code }
func (e *oauthError) Is(t error) bool {
	return t == errAuth && (e.Code == "invalid_grant" || e.Code == "invalid_client" || e.Code == "unauthorized_client")
}

// newHTTPClient: deadline, no redirects (a redirect would carry the token).
func newHTTPClient() *http.Client {
	return &http.Client{Timeout: requestTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
}

// doJSON sends req and returns the (size limited) body and the status.
func doJSON(hc *http.Client, req *http.Request) ([]byte, int, error) {
	res, err := hc.Do(req)
	if err != nil {
		// url.Error would quote the URL (no secrets in it, but keep it short).
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, 0, err
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	if err != nil {
		return nil, res.StatusCode, err
	}
	if len(b) > maxBody {
		return nil, res.StatusCode, errTooLarge
	}
	return b, res.StatusCode, nil
}

type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Error        string `json:"error"`
}

// tokenRequest posts form to the token endpoint.
func tokenRequest(ctx context.Context, hc *http.Client, ep endpoints, form url.Values) (tokenResponse, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.Token, strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	body, code, err := doJSON(hc, req)
	if err != nil {
		return tokenResponse{}, err
	}
	var tr tokenResponse
	if err := json.Unmarshal(body, &tr); err != nil {
		if code >= 400 {
			return tokenResponse{}, &statusError{code: code}
		}
		return tokenResponse{}, errInvalidReply
	}
	if code != http.StatusOK || tr.Error != "" {
		if tr.Error != "" && safeCode.MatchString(tr.Error) {
			return tokenResponse{}, &oauthError{Code: tr.Error}
		}
		return tokenResponse{}, &statusError{code: code}
	}
	if tr.AccessToken == "" {
		return tokenResponse{}, errInvalidReply
	}
	return tr, nil
}

// exchangeCode trades the authorization code for tokens.
func exchangeCode(ctx context.Context, hc *http.Client, ep endpoints, c oauthClient, code, verifier, redirect string) (tokenResponse, error) {
	return tokenRequest(ctx, hc, ep, url.Values{
		"grant_type": {"authorization_code"}, "code": {code}, "code_verifier": {verifier},
		"redirect_uri": {redirect}, "client_id": {c.ID}, "client_secret": {c.Secret},
	})
}

// refreshToken gets a new access token.
func refreshToken(ctx context.Context, hc *http.Client, ep endpoints, c oauthClient, refresh string) (tokenResponse, error) {
	return tokenRequest(ctx, hc, ep, url.Values{
		"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {c.ID}, "client_secret": {c.Secret},
	})
}

// revoke tells Google to forget the token (best effort).
func revoke(ctx context.Context, hc *http.Client, ep endpoints, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, ep.Revoke, strings.NewReader(url.Values{"token": {token}}.Encode()))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	_, _, err = doJSON(hc, req)
	return err
}

func randomString(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		panic(err) // the system's random source is gone
	}
	return base64.RawURLEncoding.EncodeToString(b)
}

func challengeOf(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// authURL is the consent URL. prompt=consent makes Google return a refresh token.
func authURL(ep endpoints, clientID, state, verifier string) string {
	q := url.Values{
		"client_id": {clientID}, "redirect_uri": {redirectURI}, "response_type": {"code"},
		"scope": {scopeCalendarRO}, "access_type": {"offline"}, "prompt": {"consent"},
		"state": {state}, "code_challenge": {challengeOf(verifier)}, "code_challenge_method": {"S256"},
	}
	return ep.Auth + "?" + q.Encode()
}

// parseRedirect reads what the user pasted: the whole address the browser
// ended on, only its query, or the bare code. state is "" for a bare code
// (the caller rejects it: the state must match). state is also returned with
// an error answer, so the caller can check it first.
func parseRedirect(s string) (code, state string, err error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 4096 {
		return "", "", errors.New("empty")
	}
	if i := strings.IndexByte(s, '#'); i >= 0 {
		s = s[:i]
	}
	query := ""
	switch {
	case strings.Contains(s, "?"):
		query = s[strings.IndexByte(s, '?')+1:]
	case strings.Contains(s, "code=") || strings.Contains(s, "error="):
		query = s
	default:
		if strings.ContainsAny(s, " \t\r\n:&=") || len(s) > 512 {
			return "", "", errors.New("not a code")
		}
		return s, "", nil
	}
	q, err := url.ParseQuery(query)
	if err != nil {
		return "", "", err
	}
	if e := q.Get("error"); e != "" {
		return "", q.Get("state"), &oauthError{Code: sanitizeCode(e)}
	}
	if q.Get("code") == "" {
		return "", q.Get("state"), errors.New("no code")
	}
	return q.Get("code"), q.Get("state"), nil
}

func sanitizeCode(s string) string {
	if safeCode.MatchString(s) {
		return s
	}
	return "auth_failed"
}

// statusError is an HTTP error answer of the Calendar API (or token endpoint).
type statusError struct {
	code   int
	reason string // Google's error reason, sanitized
}

func (e *statusError) Error() string {
	if e.reason != "" {
		return fmt.Sprintf("Google answered %d (%s)", e.code, e.reason)
	}
	return fmt.Sprintf("Google answered %d", e.code)
}

// Is lets errors.Is(err, errAuth) match a rejected access token.
func (e *statusError) Is(t error) bool { return t == errAuth && e.code == http.StatusUnauthorized }
