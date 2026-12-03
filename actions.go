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
	resultTTL    = 3 * time.Minute // how long the page can ask for the result of a login
	maxSessions  = 4
	maxAccounts  = 10
	loginTimeout = 45 * time.Second
	landingPage  = "googlecalendar" // page the platform sends the browser to after the callback
)

var (
	clientIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{10,200}$`)
	// stateRe is the form of the state the platform issues (URL-safe base64).
	stateRe = regexp.MustCompile(`^[A-Za-z0-9_-]{16,128}$`)
)

// authSession is a started login: the PKCE verifier and the client stay in
// memory; the page only gets the opaque session ID and the consent URL.
type authSession struct {
	expires  time.Time
	state    string
	verifier string
	client   oauthClient
	flow     string // flowWeb or flowLoopback
	redirect string // the redirect URI of the consent URL (and of the code exchange)
	readOnly bool   // only the read-only scope was asked for
	upgrade  string // email of the account that gets the write scope ("": a new account)

	done   bool         // the code was used (or Google reported an error); no second try
	result *loginResult // outcome, for login_status
}

// loginResult is the outcome of a login as the page may see it: no token, no secret.
type loginResult struct {
	OK        bool   `json:"ok"`
	Email     string `json:"email,omitempty"`
	Calendars int    `json:"calendars,omitempty"`
	Writable  bool   `json:"writable"`
	Replaced  bool   `json:"replaced,omitempty"`
	Error     string `json:"error,omitempty"`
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
	case "oauth_callback":
		return h.actionCallback(ctx, payload)
	case "login_status":
		return h.actionLoginStatus(payload)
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
	saved := map[string]bool{}
	for _, a := range data.Accounts {
		saved[a.Flow] = true
	}
	return json.Marshal(map[string]any{"accounts": items, "configured": len(items) > 0,
		"client_saved": len(data.Accounts) > 0, "client_saved_web": saved[flowWeb], "client_saved_loopback": saved[flowLoopback],
		"has_storage": h.st.dir != ""})
}

// actionStart starts a login: a new account, or (email) the re-consent of an
// account that only holds the read-only scope.
//
// flow "web" needs redirect_uri (the platform's callback, from the platform's
// action oauth_redirect_uri) and state (issued by the platform in the same
// answer: the platform only lets a callback with that state through); flow
// "loopback" (the default) uses the fixed loopback address.
func (h *handler) actionStart(payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		ClientID     string `json:"client_id"`
		ClientSecret string `json:"client_secret"`
		Flow         string `json:"flow"`
		RedirectURI  string `json:"redirect_uri"`
		State        string `json:"state"`
		ReadOnly     bool   `json:"read_only"`
		Email        string `json:"email"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, pluginsdk.Errorf("invalid_args", "payload is not valid")
	}
	if h.st.dir == "" {
		return nil, pluginsdk.Errorf("storage", "the plugin has no data directory")
	}
	data, err := h.st.load()
	if err != nil {
		return nil, pluginsdk.Errorf("storage", "%v", err)
	}
	s := &authSession{expires: h.clock().Add(sessionTTL), verifier: randomString(48), flow: flowLoopback, readOnly: in.ReadOnly}
	if in.Flow == flowWeb {
		s.flow = flowWeb
	} else if in.Flow != "" && in.Flow != flowLoopback {
		return nil, pluginsdk.Errorf("invalid_args", "unknown flow")
	}
	var c oauthClient
	if email := strings.ToLower(strings.TrimSpace(in.Email)); email != "" {
		// Re-consent: the account's own client, the way it logged in.
		var found *storedAccount
		for i := range data.Accounts {
			if data.Accounts[i].Email == email {
				found = &data.Accounts[i]
			}
		}
		if found == nil {
			return nil, pluginsdk.Errorf("not_found", "unknown account")
		}
		c, s.flow, s.upgrade, s.readOnly = found.client(), found.Flow, email, false
	} else {
		c = oauthClient{ID: strings.TrimSpace(in.ClientID), Secret: strings.TrimSpace(in.ClientSecret)}
		if c.ID == "" && c.Secret == "" {
			// Default: the client of the first account (by email) that logged in
			// the same way (a Desktop client does not work with the web flow and
			// the other way round). It is only used for this login; every
			// account keeps the client it was added with.
			for _, a := range data.Accounts {
				if a.Flow == s.flow {
					c = a.client()
					break
				}
			}
			if c.ID == "" {
				return nil, pluginsdk.Errorf("client_missing", "client ID and secret are needed")
			}
		}
	}
	if c.ID == "" || c.Secret == "" {
		return nil, pluginsdk.Errorf("client_missing", "client ID and secret are needed")
	}
	if !clientIDRe.MatchString(c.ID) || strings.ContainsAny(c.Secret, " \t\r\n") || len(c.Secret) > 200 {
		return nil, pluginsdk.Errorf("bad_client", "client ID or secret has an invalid form")
	}
	s.client = c
	if s.flow == flowWeb {
		if !validRedirect(in.RedirectURI) {
			return nil, pluginsdk.Errorf("bad_redirect_uri", "the redirect address is not the platform's callback")
		}
		if !stateRe.MatchString(in.State) {
			return nil, pluginsdk.Errorf("invalid_args", "the state of the platform is missing")
		}
		s.redirect, s.state = in.RedirectURI, in.State
	} else {
		s.redirect, s.state = redirectURI, randomString(24)
	}
	id := randomString(18)
	h.mu.Lock()
	h.purgeSessionsLocked()
	if len(h.sessions) >= maxSessions {
		h.mu.Unlock()
		return nil, pluginsdk.Errorf("busy", "too many logins in progress")
	}
	for _, o := range h.sessions {
		if o.state == s.state {
			h.mu.Unlock()
			return nil, pluginsdk.Errorf("invalid_args", "the state was used before")
		}
	}
	h.sessions[id] = s
	ep := h.ep
	h.mu.Unlock()
	return json.Marshal(map[string]any{"session": id, "flow": s.flow, "redirect_uri": s.redirect,
		"auth_url": authURL(ep, c.ID, s.redirect, scopesFor(s.readOnly), s.state, s.verifier, s.upgrade)})
}

func (h *handler) purgeSessionsLocked() {
	for k, v := range h.sessions {
		if h.clock().After(v.expires) {
			delete(h.sessions, k)
		}
	}
}

// actionFinish completes a loopback login with the address the user pasted.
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
	if s != nil && (h.clock().After(s.expires) || s.flow != flowLoopback || s.done) {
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
	res, err := h.finishLogin(ctx, s, code)
	if err != nil {
		return nil, err
	}
	return json.Marshal(res)
}

// actionCallback is the platform's OAuth callback (web flow): code and state
// of Google's redirect. The platform has already checked that the state was
// issued to this admin session; the plugin matches it to the login it
// started. Business outcomes are answered as {"ok": false, "error": code},
// which the platform shows on the page; the page also reads them with
// login_status.
func (h *handler) actionCallback(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Code             string `json:"code"`
		State            string `json:"state"`
		Error            string `json:"error"`
		ErrorDescription string `json:"error_description"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, pluginsdk.Errorf("invalid_args", "payload is not valid")
	}
	answer := func(res loginResult) (json.RawMessage, error) {
		return json.Marshal(map[string]any{"ok": res.OK, "error": res.Error, "page": landingPage})
	}
	h.mu.Lock()
	h.purgeSessionsLocked()
	var s *authSession
	for _, o := range h.sessions {
		if o.flow == flowWeb && subtle.ConstantTimeCompare([]byte(o.state), []byte(in.State)) == 1 {
			s = o
		}
	}
	if s != nil && s.done { // a second callback for the same login
		s = nil
	}
	if s != nil {
		s.done = true // one try: the code is single use
	}
	h.mu.Unlock()
	if s == nil {
		return answer(loginResult{Error: "state_mismatch"})
	}
	fail := func(code string) (json.RawMessage, error) {
		res := loginResult{Error: code}
		h.setResult(s, res)
		return answer(res)
	}
	if in.Error != "" {
		if in.Error == "access_denied" {
			return fail("access_denied")
		}
		return fail("auth_failed")
	}
	if in.Code == "" {
		return fail("auth_failed")
	}
	res, err := h.finishLogin(ctx, s, in.Code)
	if err != nil {
		code := codeOf(err)
		if oe := (*oauthError)(nil); errors.As(err, &oe) {
			code = oe.Code
		}
		return fail(code)
	}
	h.setResult(s, *res)
	return answer(*res)
}

// setResult stores the outcome of a login for login_status and keeps the
// session for a while so the page can fetch it.
func (h *handler) setResult(s *authSession, res loginResult) {
	h.mu.Lock()
	s.result = &res
	s.verifier = ""
	s.expires = h.clock().Add(resultTTL)
	h.mu.Unlock()
}

// actionLoginStatus tells the page how a started login is going.
func (h *handler) actionLoginStatus(payload json.RawMessage) (json.RawMessage, error) {
	var in struct {
		Session string `json:"session"`
	}
	if err := json.Unmarshal(payload, &in); err != nil {
		return nil, pluginsdk.Errorf("invalid_args", "payload is not valid")
	}
	h.mu.Lock()
	h.purgeSessionsLocked()
	s := h.sessions[in.Session]
	var res *loginResult
	if s != nil {
		res = s.result
	}
	h.mu.Unlock()
	switch {
	case s == nil:
		return json.RawMessage(`{"state":"unknown"}`), nil
	case res == nil:
		return json.RawMessage(`{"state":"pending"}`), nil
	}
	state := "ok"
	if !res.OK {
		state = "error"
	}
	return json.Marshal(map[string]any{"state": state, "email": res.Email, "calendars": res.Calendars, "writable": res.Writable,
		"replaced": res.Replaced, "error": res.Error})
}

// finishLogin trades the code for tokens, finds the account, stores it and
// starts polling it.
func (h *handler) finishLogin(ctx context.Context, s *authSession, code string) (*loginResult, error) {
	ctx, cancel := context.WithTimeout(ctx, loginTimeout)
	defer cancel()
	tr, err := exchangeCode(ctx, h.hc, h.ep, s.client, code, s.verifier, s.redirect)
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
	if s.upgrade != "" && email != s.upgrade {
		// Another Google account was chosen at the consent screen: do not
		// replace the stored one with it.
		return nil, pluginsdk.Errorf("wrong_account", "another account was signed in")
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
	scope := tr.Scope // what Google really granted (the user may untick scopes)
	if scope == "" {
		scope = scopesFor(s.readOnly)
	}
	acc := storedAccount{Email: email, RefreshToken: tr.RefreshToken, ClientID: s.client.ID, ClientSecret: s.client.Secret,
		Scope: scope, Flow: s.flow}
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
	return &loginResult{OK: true, Email: email, Calendars: len(calendarInfos(email, entries, false, false)), Writable: canWrite(scope), Replaced: replaced}, nil
}

// loginError maps a failure while logging in to a code the page translates.
func loginError(err error) error {
	var oe *oauthError
	if errors.As(err, &oe) {
		switch oe.Code {
		case "invalid_grant", "invalid_client", "access_denied", "redirect_uri_mismatch":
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
