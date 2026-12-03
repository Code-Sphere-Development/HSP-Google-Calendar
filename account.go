package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	failuresBeforeUnavailable = 2
	roundTimeout              = 90 * time.Second
	tokenSlack                = time.Minute
)

// account is a signed-in Google account with its access token and the
// connection state. The refresh and access tokens never leave this struct.
type account struct {
	email  string
	client oauthClient
	flow   string // flowWeb or flowLoopback

	mu      sync.Mutex
	scope   string // granted scope; writes need canWrite(scope)
	refresh string
	access  string
	expiry  time.Time
	cals    []calListEntry // last calendar list
	haveCal bool
	hash    string // of cals
	known   bool   // a poll has finished
	ok      bool   // the last poll worked
	code    string // error code of the last failed poll
	fails   int
	warned  bool
	stop    context.CancelFunc
	poke    chan struct{}
}

func (a *account) deviceID() string { return "account-" + a.email }
func (a *account) capID() string    { return a.deviceID() + "/connected" }

func (a *account) device(locale string) pluginsdk.Device {
	return pluginsdk.Device{ExternalID: a.deviceID(), Name: text(locale, "device") + " (" + a.email + ")", Manufacturer: "Google",
		Identifiers: []pluginsdk.Identifier{{Kind: "name", Value: a.deviceID()}},
		Capabilities: []pluginsdk.Capability{{ExternalID: a.capID(), Key: "connected", Name: text(locale, "connected"),
			Type: pluginsdk.TypeBinarySensor, DisplayHint: "connectivity"}}}
}

// codeOf classifies an error into the code the core and the page know.
func codeOf(err error) string {
	var se *statusError
	var pe *pluginsdk.Error
	switch {
	case err == nil:
		return ""
	case errors.As(err, &pe):
		return pe.Code
	case errors.Is(err, context.DeadlineExceeded):
		return "timeout"
	case errors.Is(err, context.Canceled):
		return "canceled"
	case errors.Is(err, errAuth):
		return "auth_failed"
	case errors.Is(err, errInvalidReply), errors.Is(err, errTooLarge):
		return "invalid_reply"
	case errors.As(err, &se):
		switch {
		case se.reason == "accessNotConfigured" || se.reason == "SERVICE_DISABLED":
			return "api_disabled"
		case se.code == 429 || se.reason == "rateLimitExceeded" || se.reason == "userRateLimitExceeded" || se.reason == "quotaExceeded":
			return "rate_limited"
		case se.code == 404:
			return "not_found"
		case se.code >= 500:
			return "unavailable"
		}
		return "rejected"
	}
	return "unavailable"
}

// providerError gives the core a code for a failed call; texts hold no token.
func providerError(err error) error {
	var pe *pluginsdk.Error
	if err == nil || errors.As(err, &pe) {
		return err
	}
	return pluginsdk.Errorf(codeOf(err), "%v", err)
}

// addAccount registers a stored account, reports its device and starts polling.
func (h *handler) addAccount(s storedAccount) *account {
	a := &account{email: s.Email, client: s.client(), flow: s.Flow, scope: s.Scope, refresh: s.RefreshToken, poke: make(chan struct{}, 1)}
	h.mu.Lock()
	if old := h.accounts[a.email]; old != nil && old.stop != nil {
		old.stop()
		old.stop = nil
	}
	h.accounts[a.email] = a
	out, locale := h.out, h.locale
	h.mu.Unlock()
	if err := out.UpsertDevice(a.device(locale)); err != nil {
		out.Logf("warn", "reporting the device failed: %v", err)
	}
	h.launch(a)
	return a
}

// launch (re)starts the polling loop of an account.
func (h *handler) launch(a *account) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if a.stop != nil {
		a.stop()
		a.stop = nil
	}
	if h.manual || h.ctx == nil {
		return
	}
	every := h.pollEvery
	if every == 0 {
		every = h.cfg.pollEvery()
	}
	ctx, cancel := context.WithCancel(h.ctx)
	a.stop = cancel
	go h.loop(ctx, a, every)
}

func (h *handler) loop(ctx context.Context, a *account, every time.Duration) {
	h.poll(ctx, a)
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.poke:
		}
		h.poll(ctx, a)
	}
}

// token returns a valid access token, refreshing it when needed or forced.
func (h *handler) token(ctx context.Context, a *account, force bool) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !force && a.access != "" && h.clock().Add(tokenSlack).Before(a.expiry) {
		return a.access, nil
	}
	tr, err := refreshToken(ctx, h.hc, h.ep, a.client, a.refresh)
	if err != nil {
		a.access = ""
		return "", err
	}
	a.access = tr.AccessToken
	exp := tr.ExpiresIn
	if exp <= 0 {
		exp = 300
	}
	a.expiry = h.clock().Add(time.Duration(exp) * time.Second)
	return a.access, nil
}

// call runs fn with an access token; a rejected token is refreshed once.
func (h *handler) call(ctx context.Context, a *account, fn func(token string) error) error {
	tok, err := h.token(ctx, a, false)
	if err != nil {
		return err
	}
	err = fn(tok)
	var se *statusError
	if errors.As(err, &se) && se.code == http.StatusUnauthorized {
		if tok, err = h.token(ctx, a, true); err != nil {
			return err
		}
		return fn(tok)
	}
	return err
}

// lists fetches the calendar list of an account and caches it. changed is
// true if it differs from the cached one.
func (h *handler) lists(ctx context.Context, a *account) (entries []calListEntry, changed bool, err error) {
	err = h.call(ctx, a, func(tok string) error {
		var e error
		entries, e = h.api.calendars(ctx, tok)
		return e
	})
	if err != nil {
		return nil, false, err
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].ID < entries[j].ID })
	b, _ := json.Marshal(entries)
	sum := sha256.Sum256(b)
	a.mu.Lock()
	changed = a.haveCal && a.hash != string(sum[:])
	a.cals, a.haveCal, a.hash = entries, true, string(sum[:])
	a.mu.Unlock()
	return entries, changed, nil
}

// poll checks the account once: the calendar list proves token and API work.
// It reports the connection state and tells the core about changes.
func (h *handler) poll(ctx context.Context, a *account) {
	ctx, cancel := context.WithTimeout(ctx, roundTimeout)
	defer cancel()
	_, changed, err := h.lists(ctx, a)
	if ctx.Err() != nil && errors.Is(err, context.Canceled) {
		return // shutting down
	}
	h.mu.Lock()
	out := h.out
	h.mu.Unlock()
	a.mu.Lock()
	wasDown := a.known && !a.ok
	if err == nil {
		a.fails, a.ok, a.known, a.code, a.warned = 0, true, true, "", false
		a.mu.Unlock()
		_ = out.StateWithReason(a.capID(), pluginsdk.Available, "", map[string]any{"on": true})
		if wasDown {
			out.Logf("info", "Google account %s is reachable again", a.email)
		}
		if changed || wasDown {
			_ = out.ProviderChanged(pluginsdk.ProvideCalendar)
		}
		return
	}
	a.fails++
	code := codeOf(err)
	auth := code == "auth_failed"
	down := auth || a.fails >= failuresBeforeUnavailable
	warn := !a.warned && down
	if down {
		a.ok, a.known, a.code, a.warned = false, true, code, true
	}
	a.mu.Unlock()
	if warn {
		out.Logf("warn", "Google account %s: %v", a.email, err)
	}
	if down {
		reason := pluginsdk.ReasonNoResponse
		if auth {
			reason = "auth_failed"
		}
		_ = out.StateWithReason(a.capID(), pluginsdk.Unavailable, reason, nil)
	}
}

// status is the account as the page shows it.
func (a *account) status() map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	st := map[string]any{"email": a.email, "connected": nil, "error": a.code, "calendars": len(a.cals),
		"writable": canWrite(a.scope), "flow": a.flow}
	if a.known {
		st["connected"] = a.ok
	}
	return st
}
