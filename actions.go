package main

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"regexp"
	"strings"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	sessionTTL   = 10 * time.Minute
	maxSessions  = 4
	maxAccounts  = 10
	loginTimeout = 45 * time.Second
)

var clientIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{10,200}$`)

// authSession is a started login: the PKCE verifier and the client stay in
// memory; the page only gets the opaque session ID and the consent URL.
type authSession struct {
	expires  time.Time
	state    string
	verifier string
	client   oauthClient
}

// Action serves the admin actions of plugin.yaml. No result contains a
// token, a client secret or a password.
func (h *handler) Action(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	switch action {
	case "status", "list":
		return h.actionList()
	case "refresh":
		for _, a := range h.sortedAccounts() {
			select {
			case a.poke <- struct{}{}:
			default:
			}
		}
		return json.RawMessage(`{}`), nil
	case "start":
		return h.actionStart(payload)
	case "finish":
		return h.actionFinish(ctx, payload)
	case "remove":
		return h.actionRemove(ctx, payload)
	}
	return nil, pluginsdk.Errorf("unknown_action", "unknown action %q", action)
}

func (h *handler) actionList() (json.RawMessage, error) {
	data, err := h.st.load()
	if err != nil {
		return nil, pluginsdk.Errorf("storage", "%v", err)
	}
	items := []map[string]any{}
	for _, a := range h.sortedAccounts() {
		items = append(items, a.status())
	}
	return json.Marshal(map[string]any{"accounts": items, "configured": len(items) > 0,
		"client_saved": len(data.Accounts) > 0, "has_storage": h.st.dir != ""})
}

func (h *handler) actionStart(payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, pluginsdk.Errorf("invalid_args", "payload is not valid")
	}
	if h.st.dir == "" {
		return nil, pluginsdk.Errorf("storage", "the plugin has no data directory")
	}
	c := oauthClient{ID: strings.TrimSpace(in.ClientID), Secret: strings.TrimSpace(in.ClientSecret)}
	if c.ID == "" && c.Secret == "" {
		data, err := h.st.load()
		if err != nil {
			return nil, pluginsdk.Errorf("storage", "%v", err)
		}
		// Default: the client of the first account (by email). It is only used
		// for this login; every account keeps the client it was added with.
		if len(data.Accounts) == 0 {
			return nil, pluginsdk.Errorf("client_missing", "client ID and secret are needed")
		}
		c = data.Accounts[0].client()
	}
	if c.ID == "" || c.Secret == "" {
		return nil, pluginsdk.Errorf("client_missing", "client ID and secret are needed")
	}
	if !clientIDRe.MatchString(c.ID) || strings.ContainsAny(c.Secret, " \t\r\n") || len(c.Secret) > 200 {
		return nil, pluginsdk.Errorf("bad_client", "client ID or secret has an invalid form")
	}
	s := &authSession{expires: h.clock().Add(sessionTTL), state: randomString(24), verifier: randomString(48), client: c}
	id := randomString(18)
	h.mu.Lock()
	for k, v := range h.sessions {
		if h.clock().After(v.expires) {
			delete(h.sessions, k)
		}
	}
	if len(h.sessions) >= maxSessions {
		h.mu.Unlock()
		return nil, pluginsdk.Errorf("busy", "too many logins in progress")
	}
	h.sessions[id] = s
	ep := h.ep
	h.mu.Unlock()
	return json.Marshal(map[string]any{"session": id, "auth_url": authURL(ep, c.ID, s.state, s.verifier), "redirect_uri": redirectURI})
}

func (h *handler) actionFinish(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Session    string `json:"session"`
		Redirected string `json:"redirected"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, pluginsdk.Errorf("invalid_args", "payload is not valid")
	}
	h.mu.Lock()
	s := h.sessions[in.Session]
	if s != nil && h.clock().After(s.expires) {
		delete(h.sessions, in.Session)
		s = nil
	}
	h.mu.Unlock()
	if s == nil {
		return nil, pluginsdk.Errorf("session_expired", "the login expired, start again")
	}
	code, state, err := parseRedirect(in.Redirected)
	// The state is required: only the full redirected address of this very
	// login is accepted (a bare code or another login's address is not).
	if subtle.ConstantTimeCompare([]byte(state), []byte(s.state)) != 1 {
		if err != nil && state == "" && !strings.Contains(in.Redirected, "=") {
			return nil, pluginsdk.Errorf("bad_redirect", "the pasted text holds no code")
		}
		return nil, pluginsdk.Errorf("state_mismatch", "the address belongs to another login")
	}
	if err != nil {
		var oe *oauthError
		if errors.As(err, &oe) {
			h.dropSession(in.Session)
			if oe.Code == "access_denied" {
				return nil, pluginsdk.Errorf("access_denied", "access was denied")
			}
			return nil, pluginsdk.Errorf("auth_failed", "Google reported an error")
		}
		return nil, pluginsdk.Errorf("bad_redirect", "the pasted text holds no code")
	}
	h.dropSession(in.Session) // the code is single use
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	tr, err := exchangeCode(ctx, h.hc, h.ep, s.client, code, s.verifier, redirectURI)
	if err != nil {
		return nil, loginError(err)
	}
	if tr.RefreshToken == "" {
		return nil, pluginsdk.Errorf("no_refresh_token", "Google sent no refresh token")
	}
	entries, err := h.api.calendars(ctx, tr.AccessToken)
	if err != nil {
		return nil, loginError(err)
	}
	email := ""
	for _, e := range entries {
		if e.Primary {
			email = strings.ToLower(e.ID)
		}
	}
	if email == "" || strings.Contains(email, "|") {
		return nil, pluginsdk.Errorf("no_primary", "the account has no primary calendar")
	}
	h.mu.Lock()
	_, exists := h.accounts[email]
	n := len(h.accounts)
	h.mu.Unlock()
	if !exists && n >= maxAccounts {
		return nil, pluginsdk.Errorf("limit", "at most %d accounts", maxAccounts)
	}
	data, err := h.st.load()
	if err != nil {
		return nil, pluginsdk.Errorf("storage", "%v", err)
	}
	acc := storedAccount{Email: email, RefreshToken: tr.RefreshToken, ClientID: s.client.ID, ClientSecret: s.client.Secret}
	replaced := false
	for i := range data.Accounts {
		if data.Accounts[i].Email == email {
			data.Accounts[i], replaced = acc, true
		}
	}
	if !replaced {
		data.Accounts = append(data.Accounts, acc)
	}
	if err := h.st.save(data); err != nil {
		return nil, pluginsdk.Errorf("storage", "saving failed")
	}
	h.addAccount(acc)
	_ = h.out.ProviderChanged(pluginsdk.ProvideCalendar)
	return json.Marshal(map[string]any{"email": email, "calendars": len(calendarInfos(email, entries, false)), "replaced": replaced})
}

// loginError maps a failure while logging in to a code the page translates.
func loginError(err error) error {
	var oe *oauthError
	if errors.As(err, &oe) {
		switch oe.Code {
		case "invalid_grant", "invalid_client", "access_denied":
			return pluginsdk.Errorf(oe.Code, "Google rejected the login")
		}
		return pluginsdk.Errorf("auth_failed", "Google rejected the login")
	}
	return providerError(err)
}

func (h *handler) dropSession(id string) {
	h.mu.Lock()
	delete(h.sessions, id)
	h.mu.Unlock()
}

func (h *handler) actionRemove(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Email string `json:"email"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, pluginsdk.Errorf("invalid_args", "payload is not valid")
	}
	email := strings.ToLower(strings.TrimSpace(in.Email))
	h.mu.Lock()
	a := h.accounts[email]
	h.mu.Unlock()
	if a == nil {
		return nil, pluginsdk.Errorf("not_found", "unknown account")
	}
	data, err := h.st.load()
	if err != nil {
		return nil, pluginsdk.Errorf("storage", "%v", err)
	}
	kept := data.Accounts[:0]
	for _, s := range data.Accounts {
		if s.Email != email {
			kept = append(kept, s)
		}
	}
	data.Accounts = kept
	if err := h.st.save(data); err != nil {
		return nil, pluginsdk.Errorf("storage", "saving failed")
	}
	h.mu.Lock()
	if a.stop != nil {
		a.stop()
		a.stop = nil
	}
	delete(h.accounts, email)
	out := h.out
	h.mu.Unlock()
	a.mu.Lock()
	refresh := a.refresh
	a.mu.Unlock()
	rctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := revoke(rctx, h.hc, h.ep, refresh); err != nil { // best effort
		out.Logf("info", "revoking the token of %s did not work (remove the access in the Google account if wanted)", email)
	}
	if err := out.RemoveDevice(a.deviceID()); err != nil {
		out.Logf("warn", "removing the device failed: %v", err)
	}
	_ = out.ProviderChanged(pluginsdk.ProvideCalendar)
	return json.RawMessage(`{}`), nil
}
