package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const (
	webRedirect = "https://home.example.org" + callbackPath
	platState   = "platform-issued-state-0123456789abcdef"
)

// webStart starts a web login with the given platform state; extra fields are added to the payload.
func webStart(t *testing.T, h *handler, state string, extra map[string]any) (session, authURL string, err error) {
	t.Helper()
	p := map[string]any{"client_id": testClientID, "client_secret": testClientSecret, "flow": "web",
		"redirect_uri": webRedirect, "state": state}
	for k, v := range extra {
		p[k] = v
	}
	res, err := h.Action(context.Background(), "start", mustJSON(p))
	if err != nil {
		return "", "", err
	}
	var st struct {
		Session     string `json:"session"`
		AuthURL     string `json:"auth_url"`
		Flow        string `json:"flow"`
		RedirectURI string `json:"redirect_uri"`
	}
	if err := json.Unmarshal(res, &st); err != nil {
		t.Fatal(err)
	}
	if st.Flow != "web" || st.RedirectURI != webRedirect {
		t.Fatalf("start answered %s", res)
	}
	return st.Session, st.AuthURL, nil
}

type callbackAnswer struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
	Page  string `json:"page"`
}

func callback(t *testing.T, h *handler, in map[string]string) callbackAnswer {
	t.Helper()
	res, err := h.Action(context.Background(), "oauth_callback", mustJSON(in))
	if err != nil {
		t.Fatalf("oauth_callback returned an error instead of an answer: %v", err)
	}
	var a callbackAnswer
	if err := json.Unmarshal(res, &a); err != nil {
		t.Fatal(err)
	}
	if a.Page != landingPage {
		t.Errorf("page = %q", a.Page)
	}
	return a
}

func loginStatus(t *testing.T, h *handler, session string) map[string]any {
	t.Helper()
	res, err := h.Action(context.Background(), "login_status", mustJSON(map[string]string{"session": session}))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	_ = json.Unmarshal(res, &m)
	return m
}

func storedFor(t *testing.T, dir, email string) storedAccount {
	t.Helper()
	d, err := store{dir: dir}.load()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range d.Accounts {
		if a.Email == email {
			return a
		}
	}
	t.Fatalf("no stored account %s", email)
	return storedAccount{}
}

func TestWebLoginThroughThePlatformCallback(t *testing.T) {
	f, _ := aliceFake(t)
	f.redirects = map[string]bool{webRedirect: true}
	dir := t.TempDir()
	h, out := newHandler(t, f, dir)

	session, authURL, err := webStart(t, h, platState, nil)
	if err != nil {
		t.Fatal(err)
	}
	q := mustQuery(t, authURL)
	if q.Get("redirect_uri") != webRedirect || q.Get("state") != platState || q.Get("scope") != scopeEvents+" "+scopeCalendarList ||
		q.Get("code_challenge_method") != "S256" || q.Get("prompt") != "consent" || q.Get("access_type") != "offline" || q.Has("login_hint") {
		t.Fatalf("auth url %s", authURL)
	}
	if st := loginStatus(t, h, session); st["state"] != "pending" {
		t.Fatalf("status before the callback: %v", st)
	}

	ans := callback(t, h, map[string]string{"code": "code-alice", "state": platState, "redirect_uri": webRedirect})
	if !ans.OK || ans.Error != "" {
		t.Fatalf("callback: %+v", ans)
	}
	if f.lastVerifier == "" {
		t.Error("PKCE verifier not sent")
	}
	acc := storedFor(t, dir, "alice@example.com")
	if acc.Flow != flowWeb || !acc.writable() || acc.ClientID != testClientID || acc.RefreshToken != "refresh-alice-secret" {
		t.Fatalf("stored account %+v", acc)
	}
	fi, err := os.Stat(filepath.Join(dir, accountsFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("accounts file: %v %v", fi, err)
	}
	st := loginStatus(t, h, session)
	if st["state"] != "ok" || st["email"] != "alice@example.com" || st["writable"] != true || st["calendars"] != float64(2) {
		t.Fatalf("status after the callback: %v", st)
	}
	if _, ok := out.devices["account-alice@example.com"]; !ok || out.changes == 0 {
		t.Error("device or provider change not reported")
	}
	cals, err := h.Calendars(context.Background())
	if err != nil || len(cals) != 2 || !cals[0].Writable {
		t.Fatalf("calendars %+v %v", cals, err)
	}
	// The code is single use: the same callback again is refused and changes nothing.
	if again := callback(t, h, map[string]string{"code": "code-alice", "state": platState}); again.OK || again.Error != "state_mismatch" {
		t.Fatalf("second callback: %+v", again)
	}
	assertNoSecrets(t, out.allLogs(), string(mustJSON(st)))
	for _, secret := range []string{platState, "code-alice"} {
		if strings.Contains(out.allLogs(), secret) {
			t.Errorf("%q in the log", secret)
		}
	}
}

func TestWebLoginReadOnlyChoice(t *testing.T) {
	f, a := aliceFake(t)
	a.scope = scopeCalendarRO // what Google grants for the read-only request
	f.redirects = map[string]bool{webRedirect: true}
	dir := t.TempDir()
	h, _ := newHandler(t, f, dir)
	_, authURL, err := webStart(t, h, platState, map[string]any{"read_only": true})
	if err != nil {
		t.Fatal(err)
	}
	if got := mustQuery(t, authURL).Get("scope"); got != scopeCalendarRO {
		t.Fatalf("scope %q", got)
	}
	if ans := callback(t, h, map[string]string{"code": "code-alice", "state": platState}); !ans.OK {
		t.Fatalf("%+v", ans)
	}
	if storedFor(t, dir, "alice@example.com").writable() {
		t.Error("read-only login stored as writable")
	}
	cals, _ := h.Calendars(context.Background())
	for _, c := range cals {
		if c.Writable {
			t.Errorf("%s writable without the write scope", c.Name)
		}
	}
}

func TestWebLoginUserUnticksWriteScope(t *testing.T) {
	f, a := aliceFake(t)
	a.scope = scopeCalendarList // Google's granular consent: only part of the request granted
	f.redirects = map[string]bool{webRedirect: true}
	dir := t.TempDir()
	h, _ := newHandler(t, f, dir)
	if _, _, err := webStart(t, h, platState, nil); err != nil {
		t.Fatal(err)
	}
	callback(t, h, map[string]string{"code": "code-alice", "state": platState})
	if storedFor(t, dir, "alice@example.com").writable() {
		t.Error("the plugin must store what Google granted, not what it asked for")
	}
}

func TestWebStartValidation(t *testing.T) {
	f, _ := aliceFake(t)
	h, _ := newHandler(t, f, t.TempDir())
	code := func(err error) string {
		var pe *pluginsdk.Error
		if !errors.As(err, &pe) {
			t.Fatalf("want a plugin error, got %v", err)
		}
		return pe.Code
	}
	for name, c := range map[string]struct {
		extra map[string]any
		state string
		want  string
	}{
		"http public host":     {map[string]any{"redirect_uri": "http://home.example.org" + callbackPath}, platState, "bad_redirect_uri"},
		"other plugin's path":  {map[string]any{"redirect_uri": "https://home.example.org/api/v1/plugins/other/oauth/callback"}, platState, "bad_redirect_uri"},
		"query":                {map[string]any{"redirect_uri": webRedirect + "?x=1"}, platState, "bad_redirect_uri"},
		"credentials":          {map[string]any{"redirect_uri": "https://u:p@home.example.org" + callbackPath}, platState, "bad_redirect_uri"},
		"javascript":           {map[string]any{"redirect_uri": "javascript:alert(1)"}, platState, "bad_redirect_uri"},
		"missing":              {map[string]any{"redirect_uri": ""}, platState, "bad_redirect_uri"},
		"no state":             {nil, "", "invalid_args"},
		"short state":          {nil, "abc", "invalid_args"},
		"state with a space":   {nil, "platform issued state 0123456789", "invalid_args"},
		"unknown flow":         {map[string]any{"flow": "magic"}, platState, "invalid_args"},
		"unknown upgrade mail": {map[string]any{"email": "nobody@example.com"}, platState, "not_found"},
	} {
		_, _, err := webStart(t, h, c.state, c.extra)
		if err == nil || code(err) != c.want {
			t.Errorf("%s: %v, want %s", name, err, c.want)
		}
	}
	// Loopback addresses are fine over http (Google allows them).
	for _, ok := range []string{"http://localhost:8080" + callbackPath, "http://127.0.0.1:8080" + callbackPath, "https://home.example.org:8443" + callbackPath} {
		if !validRedirect(ok) {
			t.Errorf("%s refused", ok)
		}
	}
	// A state is used for one login only.
	if _, _, err := webStart(t, h, platState, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := webStart(t, h, platState, nil); err == nil || code(err) != "invalid_args" {
		t.Errorf("state reused: %v", err)
	}
}

func TestCallbackErrors(t *testing.T) {
	f, _ := aliceFake(t)
	f.redirects = map[string]bool{webRedirect: true}
	dir := t.TempDir()
	h, out := newHandler(t, f, dir)

	// A state no login started.
	if ans := callback(t, h, map[string]string{"code": "code-alice", "state": "nobody-started-this-0123456789"}); ans.OK || ans.Error != "state_mismatch" {
		t.Fatalf("unknown state: %+v", ans)
	}
	session, _, err := webStart(t, h, platState, nil)
	if err != nil {
		t.Fatal(err)
	}
	// An error answer with a foreign state must not cancel the real login.
	if ans := callback(t, h, map[string]string{"error": "access_denied", "state": "foreign-state-0123456789abcdef"}); ans.OK || ans.Error != "state_mismatch" {
		t.Fatalf("foreign error: %+v", ans)
	}
	if st := loginStatus(t, h, session); st["state"] != "pending" {
		t.Fatalf("a foreign callback changed the login: %v", st)
	}
	// The user says no at Google.
	if ans := callback(t, h, map[string]string{"error": "access_denied", "error_description": "The user denied", "state": platState}); ans.OK || ans.Error != "access_denied" {
		t.Fatalf("denied: %+v", ans)
	}
	if st := loginStatus(t, h, session); st["state"] != "error" || st["error"] != "access_denied" {
		t.Fatalf("status after denial: %v", st)
	}
	// Another Google error, a missing code, a wrong code, a wrong client.
	for name, c := range map[string]struct {
		in   map[string]string
		want string
	}{
		"server_error": {map[string]string{"error": "server_error"}, "auth_failed"},
		"no code":      {map[string]string{}, "auth_failed"},
		"wrong code":   {map[string]string{"code": "wrong"}, "invalid_grant"},
	} {
		st := "state-for-" + strings.ReplaceAll(name, " ", "-") + "-0123456789"
		sess, _, err := webStart(t, h, st, nil)
		if err != nil {
			t.Fatal(err)
		}
		c.in["state"] = st
		if ans := callback(t, h, c.in); ans.OK || ans.Error != c.want {
			t.Errorf("%s: %+v, want %s", name, ans, c.want)
		}
		h.dropSession(sess)
	}
	_, _, err = webStart(t, h, "state-wrong-client-0123456789ab", map[string]any{"client_secret": "wrongsecret"})
	if err != nil {
		t.Fatal(err)
	}
	f.accounts[0].code = "code-alice"
	if ans := callback(t, h, map[string]string{"code": "code-alice", "state": "state-wrong-client-0123456789ab"}); ans.OK || ans.Error != "invalid_client" {
		t.Errorf("wrong client: %+v", ans)
	}
	// Nothing was stored by all of this, and nothing leaked.
	if _, err := os.Stat(filepath.Join(dir, accountsFile)); err == nil {
		t.Error("an account was saved after failed logins")
	}
	assertNoSecrets(t, out.allLogs())
}

func TestCallbackAfterSessionExpired(t *testing.T) {
	f, _ := aliceFake(t)
	f.redirects = map[string]bool{webRedirect: true}
	dir := t.TempDir()
	h, _ := newHandler(t, f, dir)
	session, _, err := webStart(t, h, platState, nil)
	if err != nil {
		t.Fatal(err)
	}
	h.now = func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC).Add(sessionTTL + time.Minute) }
	if ans := callback(t, h, map[string]string{"code": "code-alice", "state": platState}); ans.OK || (ans.Error != "state_mismatch" && ans.Error != "session_expired") {
		t.Fatalf("expired: %+v", ans)
	}
	if st := loginStatus(t, h, session); st["state"] != "unknown" {
		t.Errorf("status of an expired login: %v", st)
	}
	if _, err := os.Stat(filepath.Join(dir, accountsFile)); err == nil {
		t.Error("an account was saved from an expired login")
	}
	if f.lastVerifier != "" {
		t.Error("the code was exchanged for an expired login")
	}
}

// Accounts of version 0.1.x: read-only scope, loopback flow.
func legacyAccount(t *testing.T, dir string) {
	t.Helper()
	d := storeData{Accounts: []storedAccount{{Email: "alice@example.com", RefreshToken: "refresh-alice-secret",
		ClientID: testClientID, ClientSecret: testClientSecret, Scope: scopeCalendarRO}}}
	if err := (store{dir: dir}).save(d); err != nil {
		t.Fatal(err)
	}
}

func TestScopeUpgradeOfALegacyAccount(t *testing.T) {
	f, a := aliceFake(t)
	dir := t.TempDir()
	legacyAccount(t, dir)
	h, out := newHandler(t, f, dir)

	list, _ := h.Action(context.Background(), "list", nil)
	var l struct {
		Accounts []struct {
			Email    string `json:"email"`
			Writable bool   `json:"writable"`
			Flow     string `json:"flow"`
		} `json:"accounts"`
	}
	_ = json.Unmarshal(list, &l)
	if len(l.Accounts) != 1 || l.Accounts[0].Writable || l.Accounts[0].Flow != flowLoopback {
		t.Fatalf("legacy account in the list: %s", list)
	}
	// Read-only account: calendars are not writable and writes are refused without asking Google.
	cals, _ := h.Calendars(context.Background())
	for _, c := range cals {
		if c.Writable {
			t.Errorf("%s writable on a read-only account", c.Name)
		}
	}
	if _, err := h.CreateEvent(context.Background(), pluginsdk.CreateEventRequest{CalendarID: aliceCal, Title: "x",
		Start: "2026-12-05T10:00:00Z", End: "2026-12-05T11:00:00Z"}); pluginCode(err) != pluginsdk.CodeEventReadOnly {
		t.Fatalf("write on a read-only account: %v", err)
	}
	if len(f.writes) != 0 {
		t.Fatal("Google was asked to write for a read-only account")
	}

	// Re-consent through the account's own client and way (loopback: it is a Desktop client).
	res, err := h.Action(context.Background(), "start", mustJSON(map[string]any{"email": "alice@example.com"}))
	if err != nil {
		t.Fatal(err)
	}
	var st struct {
		Session string `json:"session"`
		AuthURL string `json:"auth_url"`
		Flow    string `json:"flow"`
	}
	_ = json.Unmarshal(res, &st)
	q := mustQuery(t, st.AuthURL)
	if st.Flow != flowLoopback || q.Get("scope") != scopeEvents+" "+scopeCalendarList || q.Get("login_hint") != "alice@example.com" ||
		q.Get("client_id") != testClientID || q.Get("redirect_uri") != redirectURI {
		t.Fatalf("upgrade start: %s", res)
	}
	a.code = "code-alice"
	done, err := h.Action(context.Background(), "finish", mustJSON(map[string]string{"session": st.Session,
		"redirected": redirectURI + "/?state=" + q.Get("state") + "&code=code-alice"}))
	if err != nil {
		t.Fatal(err)
	}
	var r loginResult
	_ = json.Unmarshal(done, &r)
	if !r.OK || !r.Writable || !r.Replaced || r.Email != "alice@example.com" {
		t.Fatalf("upgrade result %s", done)
	}
	acc := storedFor(t, dir, "alice@example.com")
	if !acc.writable() || acc.Flow != flowLoopback {
		t.Fatalf("stored after the upgrade: %+v", acc)
	}
	cals, _ = h.Calendars(context.Background())
	if !cals[0].Writable {
		t.Errorf("calendars after the upgrade: %+v", cals)
	}
	if out.warns() != 0 {
		t.Errorf("warnings: %s", out.allLogs())
	}
	assertNoSecrets(t, out.allLogs())
}

func TestScopeUpgradeOfAWebAccountUsesTheWebFlow(t *testing.T) {
	f, a := aliceFake(t)
	f.redirects = map[string]bool{webRedirect: true}
	dir := t.TempDir()
	if err := (store{dir: dir}).save(storeData{Accounts: []storedAccount{{Email: "alice@example.com", RefreshToken: "refresh-alice-secret",
		ClientID: testClientID, ClientSecret: testClientSecret, Scope: scopeCalendarRO, Flow: flowWeb}}}); err != nil {
		t.Fatal(err)
	}
	h, _ := newHandler(t, f, dir)
	// The page asks for the web flow or not: the account's own way decides.
	session, authURL, err := webStart(t, h, platState, map[string]any{"email": "alice@example.com", "client_id": "", "client_secret": ""})
	if err != nil {
		t.Fatal(err)
	}
	q := mustQuery(t, authURL)
	if q.Get("redirect_uri") != webRedirect || q.Get("login_hint") != "alice@example.com" || !strings.Contains(q.Get("scope"), "calendar.events") {
		t.Fatalf("upgrade url %s", authURL)
	}
	a.code = "code-alice"
	if ans := callback(t, h, map[string]string{"code": "code-alice", "state": platState}); !ans.OK {
		t.Fatalf("%+v", ans)
	}
	if st := loginStatus(t, h, session); st["writable"] != true || st["replaced"] != true {
		t.Fatalf("status %v", st)
	}
	if !storedFor(t, dir, "alice@example.com").writable() {
		t.Error("not upgraded")
	}
}

func TestUpgradeWithAnotherGoogleAccountIsRefused(t *testing.T) {
	f, _ := aliceFake(t)
	bob := &fakeAccount{email: "bob@example.com", code: "code-bob", refresh: "refresh-bob-secret",
		calendars: []map[string]any{cal("bob@example.com", "Bob", true)}}
	f.accounts = append(f.accounts, bob)
	f.redirects = map[string]bool{webRedirect: true}
	dir := t.TempDir()
	if err := (store{dir: dir}).save(storeData{Accounts: []storedAccount{{Email: "alice@example.com", RefreshToken: "refresh-alice-secret",
		ClientID: testClientID, ClientSecret: testClientSecret, Scope: scopeCalendarRO, Flow: flowWeb}}}); err != nil {
		t.Fatal(err)
	}
	h, _ := newHandler(t, f, dir)
	if _, _, err := webStart(t, h, platState, map[string]any{"email": "alice@example.com"}); err != nil {
		t.Fatal(err)
	}
	// At the consent screen the user picked bob instead.
	if ans := callback(t, h, map[string]string{"code": "code-bob", "state": platState}); ans.OK || ans.Error != "wrong_account" {
		t.Fatalf("%+v", ans)
	}
	d, _ := store{dir: dir}.load()
	if len(d.Accounts) != 1 || d.Accounts[0].Email != "alice@example.com" || d.Accounts[0].writable() || d.Accounts[0].RefreshToken != "refresh-alice-secret" {
		t.Fatalf("stored accounts changed: %+v", d.Accounts)
	}
}

func TestStoreKeepsScopeAndFlow(t *testing.T) {
	dir := t.TempDir()
	in := storeData{Accounts: []storedAccount{
		{Email: "a@example.com", RefreshToken: "r", ClientID: "cid", ClientSecret: "cs", Scope: scopeEvents, Flow: flowWeb},
		{Email: "b@example.com", RefreshToken: "r", ClientID: "cid", ClientSecret: "cs"},
	}}
	if err := (store{dir: dir}).save(in); err != nil {
		t.Fatal(err)
	}
	out, err := store{dir: dir}.load()
	if err != nil {
		t.Fatal(err)
	}
	if out.Accounts[0].Scope != scopeEvents || out.Accounts[0].Flow != flowWeb || out.Accounts[1].Flow != flowLoopback || out.Accounts[1].writable() {
		t.Fatalf("%+v", out.Accounts)
	}
}

func TestCanWrite(t *testing.T) {
	for scope, want := range map[string]bool{
		"": false, scopeCalendarRO: false, scopeCalendarList: false,
		scopeEvents:                                true,
		scopeEvents + " " + scopeCalendarList:      true,
		"https://www.googleapis.com/auth/calendar": true,
	} {
		if canWrite(scope) != want {
			t.Errorf("canWrite(%q) = %v", scope, !want)
		}
	}
}
