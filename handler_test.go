package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

func aliceFake(t *testing.T) (*fakeGoogle, *fakeAccount) {
	a := &fakeAccount{email: "alice@example.com", code: "code-alice", refresh: "refresh-alice-secret",
		calendars: []map[string]any{cal("alice@example.com", "Alice", true), cal("fam#x@group.calendar.google.com", "Familie", false)},
		events: map[string][]map[string]any{"alice@example.com": {
			timed("e1", "Zahnarzt", "2026-12-03T10:00:00+01:00", "2026-12-03T11:00:00+01:00"),
			timed("e2", "Kino", "2026-12-04T20:00:00+01:00", "2026-12-04T22:00:00+01:00"),
			{"id": "e3", "status": "confirmed", "summary": "Urlaub", "start": map[string]any{"date": "2026-12-24"}, "end": map[string]any{"date": "2026-12-27"}},
			{"id": "e4", "status": "cancelled", "summary": "Weg", "start": map[string]any{"date": "2026-12-24"}, "end": map[string]any{"date": "2026-12-25"}},
			{"id": "e5_20261210T080000Z", "recurringEventId": "e5", "status": "confirmed", "start": map[string]any{"dateTime": "2026-12-10T08:00:00Z"}, "end": map[string]any{"dateTime": "2026-12-10T08:30:00Z"}},
		}}}
	return newFake(t, a), a
}

func TestLoginFlowAndPersistence(t *testing.T) {
	f, _ := aliceFake(t)
	dir := t.TempDir()
	h, out := newHandler(t, f, dir)
	res, err := login(t, h, "code-alice")
	if err != nil {
		t.Fatal(err)
	}
	var done struct {
		Email     string `json:"email"`
		Calendars int    `json:"calendars"`
	}
	_ = json.Unmarshal(res, &done)
	if done.Email != "alice@example.com" || done.Calendars != 2 {
		t.Errorf("result = %s", res)
	}
	assertNoSecrets(t, string(res), out.allLogs())
	fi, err := os.Stat(filepath.Join(dir, accountsFile))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("accounts file: %v %v", fi, err)
	}
	if _, ok := out.devices["account-alice@example.com"]; !ok {
		t.Error("device not reported")
	}
	d := out.devices["account-alice@example.com"]
	if len(d.Capabilities) != 1 || d.Capabilities[0].Type != pluginsdk.TypeBinarySensor || d.Capabilities[0].DisplayHint != "connectivity" {
		t.Errorf("device = %+v", d)
	}
	if out.changes == 0 {
		t.Error("core not told about new calendars")
	}
	if f.lastVerifier == "" {
		t.Error("PKCE verifier not sent")
	}

	// A restart loads the account from disk and works without a new login.
	h2, out2 := newHandler(t, f, dir)
	if _, ok := out2.devices["account-alice@example.com"]; !ok {
		t.Fatal("device not reported after restart")
	}
	cals, err := h2.Calendars(context.Background())
	if err != nil || len(cals) != 2 {
		t.Fatalf("calendars = %v %v", cals, err)
	}
	list, _ := h2.Action(context.Background(), "list", nil)
	if !strings.Contains(string(list), `"client_saved":true`) || strings.Contains(string(list), "secret") && strings.Contains(string(list), testClientSecret) {
		t.Errorf("list = %s", list)
	}
	assertNoSecrets(t, string(list), out2.allLogs())
}

func assertNoSecrets(t *testing.T, parts ...string) {
	t.Helper()
	for _, p := range parts {
		for _, s := range []string{testClientSecret, "refresh-alice-secret", "refresh-bob-secret", "access-", "code-alice", "code_verifier"} {
			if strings.Contains(p, s) {
				t.Errorf("secret %q leaked in %q", s, p)
			}
		}
	}
}

func TestLoginErrors(t *testing.T) {
	f, a := aliceFake(t)
	h, out := newHandler(t, f, t.TempDir())
	ctx := context.Background()
	start := func() (session, state string) {
		res, err := h.Action(ctx, "start", mustJSON(map[string]string{"client_id": testClientID, "client_secret": testClientSecret}))
		if err != nil {
			t.Fatal(err)
		}
		var st struct {
			Session string `json:"session"`
			AuthURL string `json:"auth_url"`
		}
		_ = json.Unmarshal(res, &st)
		return st.Session, stateOf(t, st.AuthURL)
	}
	finish := func(session, redirected string) string {
		_, err := h.Action(ctx, "finish", mustJSON(map[string]string{"session": session, "redirected": redirected}))
		var pe *pluginsdk.Error
		if !errors.As(err, &pe) {
			t.Fatalf("want a plugin error, got %v", err)
		}
		return pe.Code
	}
	s, st := start()
	if c := finish(s, "hello world"); c != "bad_redirect" {
		t.Errorf("garbage: %s", c)
	}
	if c := finish(s, redirectURI+"/?state=other&code=code-alice"); c != "state_mismatch" {
		t.Errorf("state: %s", c)
	}
	// The state is required: a bare code, a query without state and an error
	// answer with a foreign or missing state are all rejected.
	for _, in := range []string{"code-alice", "4/0AbCdEf-xyz", redirectURI + "/?code=code-alice", "code=code-alice",
		redirectURI + "/?state=&code=code-alice", redirectURI + "/?error=access_denied", redirectURI + "/?state=other&error=access_denied"} {
		if c := finish(s, in); c != "state_mismatch" {
			t.Errorf("%q: %s, want state_mismatch", in, c)
		}
	}
	if f.lastVerifier != "" {
		t.Error("code was exchanged without a valid state")
	}
	if c := finish(s, redirectURI+"/?state="+st+"&error=access_denied"); c != "access_denied" {
		t.Errorf("denied: %s", c)
	}
	s, st = start()
	if c := finish(s, redirectURI+"/?state="+st+"&code=wrong"); c != "invalid_grant" {
		t.Errorf("wrong code: %s", c)
	}
	if c := finish(s, redirectURI+"/?state="+st+"&code=code-alice"); c != "session_expired" {
		t.Errorf("session is single use: %s", c)
	}
	// Session TTL.
	s, st = start()
	h.now = func() time.Time { return time.Date(2026, 12, 2, 13, 0, 0, 0, time.UTC) }
	if c := finish(s, redirectURI+"/?state="+st+"&code=code-alice"); c != "session_expired" {
		t.Errorf("ttl: %s", c)
	}
	h.now = nil
	// No refresh token.
	a.refresh = ""
	s, st = start()
	if c := finish(s, redirectURI+"/?state="+st+"&code=code-alice"); c != "no_refresh_token" {
		t.Errorf("no refresh: %s", c)
	}
	// Wrong client.
	res, err := h.Action(ctx, "start", mustJSON(map[string]string{"client_id": testClientID, "client_secret": "wrongsecret"}))
	if err != nil {
		t.Fatal(err)
	}
	var st2 struct {
		Session string `json:"session"`
		AuthURL string `json:"auth_url"`
	}
	_ = json.Unmarshal(res, &st2)
	a.code = "c2"
	if c := finish(st2.Session, redirectURI+"/?state="+stateOf(t, st2.AuthURL)+"&code=c2"); c != "invalid_client" {
		t.Errorf("client: %s", c)
	}
	// Input validation.
	for _, p := range []map[string]string{{}, {"client_id": testClientID}, {"client_id": "x", "client_secret": "y"}} {
		_, err := h.Action(ctx, "start", mustJSON(p))
		if err == nil {
			t.Errorf("start %v accepted", p)
		}
	}
	if _, err := h.Action(ctx, "nope", nil); err == nil {
		t.Error("unknown action accepted")
	}
	if _, err := os.Stat(filepath.Join(h.st.dir, accountsFile)); err == nil {
		t.Error("an account was saved after failed logins")
	}
	assertNoSecrets(t, out.allLogs())
}

func TestAuthURL(t *testing.T) {
	u := authURL(defaultEndpoints(), testClientID, redirectURI, scopesFor(false), "st", "verifier", "")
	p, err := url.Parse(u)
	if err != nil {
		t.Fatal(err)
	}
	q := p.Query()
	if p.Host != "accounts.google.com" || q.Get("scope") != scopeEvents+" "+scopeCalendarList || q.Get("code_challenge_method") != "S256" ||
		q.Get("access_type") != "offline" || q.Get("prompt") != "consent" || q.Get("response_type") != "code" ||
		q.Get("redirect_uri") != redirectURI || q.Get("code_challenge") != challengeOf("verifier") || q.Get("state") != "st" ||
		q.Get("client_id") != testClientID || q.Has("login_hint") {
		t.Errorf("url = %s", u)
	}
	// Read only, web redirect address and an account to upgrade.
	web := "https://home.example.org" + callbackPath
	q2 := mustQuery(t, authURL(defaultEndpoints(), testClientID, web, scopesFor(true), "st2", "v", "a@example.com"))
	if q2.Get("scope") != scopeCalendarRO || q2.Get("redirect_uri") != web || q2.Get("login_hint") != "a@example.com" || q2.Get("state") != "st2" {
		t.Errorf("web/read-only url = %v", q2)
	}
	// RFC 7636 appendix B.
	if got := challengeOf("dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk"); got != "E9Melhoa2OwvFrEMTJguCHaoeK1t8URWbuGJSstw-cM" {
		t.Errorf("challenge = %s", got)
	}
	if strings.Contains(u, "client_secret") {
		t.Error("secret in consent URL")
	}
}

func TestParseRedirect(t *testing.T) {
	cases := []struct {
		in, code, state string
		err             bool
	}{
		{"http://127.0.0.1:38519/?state=s&code=4%2Fabc&scope=x", "4/abc", "s", false},
		{"127.0.0.1:38519/?code=abc&state=s", "abc", "s", false},
		{"  ?code=abc&state=s#frag ", "abc", "s", false},
		{"code=abc&state=s", "abc", "s", false},
		{"4/0AbCdEf-xyz", "4/0AbCdEf-xyz", "", false},
		{"http://127.0.0.1:38519/?error=access_denied&state=s", "", "s", true},
		{"http://127.0.0.1:38519/?state=s", "", "s", true},
		{"", "", "", true},
		{"two words", "", "", true},
	}
	for _, c := range cases {
		code, state, err := parseRedirect(c.in)
		if (err != nil) != c.err || code != c.code || state != c.state {
			t.Errorf("%q = %q %q %v", c.in, code, state, err)
		}
	}
}

func TestMultipleAccountsAndRemove(t *testing.T) {
	f, _ := aliceFake(t)
	bob := &fakeAccount{email: "bob@example.com", code: "code-bob", refresh: "refresh-bob-secret",
		calendars: []map[string]any{cal("bob@example.com", "Bob", true)}}
	f.accounts = append(f.accounts, bob)
	dir := t.TempDir()
	h, out := newHandler(t, f, dir)
	for _, c := range []string{"code-bob", "code-alice"} {
		if _, err := login(t, h, c); err != nil {
			t.Fatal(err)
		}
	}
	cals, err := h.Calendars(context.Background())
	if err != nil || len(cals) != 3 {
		t.Fatalf("%v %v", cals, err)
	}
	if cals[0].Name != "Alice (alice@example.com)" || cals[0].Color != "#9fe1e7" || cals[0].ID != "alice@example.com|alice@example.com" || !cals[0].Writable {
		t.Errorf("cal = %+v", cals[0])
	}
	if cals[2].Name != "Bob (bob@example.com)" {
		t.Errorf("cal = %+v", cals[2])
	}
	list, _ := h.Action(context.Background(), "list", nil)
	var l struct {
		Accounts []struct{ Email string } `json:"accounts"`
	}
	_ = json.Unmarshal(list, &l)
	if len(l.Accounts) != 2 || l.Accounts[0].Email != "alice@example.com" {
		t.Errorf("list = %s", list)
	}
	// Remove one: token revoked, device gone, client stays.
	if _, err := h.Action(context.Background(), "remove", mustJSON(map[string]string{"email": "ALICE@example.com"})); err != nil {
		t.Fatal(err)
	}
	if len(f.revoked) != 1 || f.revoked[0] != "refresh-alice-secret" {
		t.Errorf("revoked = %v", f.revoked)
	}
	if _, ok := out.devices["account-alice@example.com"]; ok {
		t.Error("device still there")
	}
	data, _ := store{dir: dir}.load()
	if len(data.Accounts) != 1 || data.Accounts[0].Email != "bob@example.com" || data.Accounts[0].ClientID != testClientID {
		t.Errorf("store = %+v", data)
	}
	if _, err := h.Action(context.Background(), "remove", mustJSON(map[string]string{"email": "alice@example.com"})); err == nil {
		t.Error("second remove worked")
	}
	// The last one takes its client secret with it (it is stored with the account).
	if _, err := h.Action(context.Background(), "remove", mustJSON(map[string]string{"email": "bob@example.com"})); err != nil {
		t.Fatal(err)
	}
	data, _ = store{dir: dir}.load()
	if len(data.Accounts) != 0 {
		t.Errorf("store = %+v", data)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, accountsFile)); strings.Contains(string(raw), testClientSecret) {
		t.Error("client secret left in the file")
	}
	cals, err = h.Calendars(context.Background())
	if err != nil || len(cals) != 0 {
		t.Errorf("%v %v", cals, err)
	}
	assertNoSecrets(t, out.allLogs())
}

func TestOccurrencesPagingAndMapping(t *testing.T) {
	f, _ := aliceFake(t)
	h, _ := newHandler(t, f, t.TempDir())
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 11, 2, 0, 0, 0, 0, time.FixedZone("x", 3600))
	end := start.AddDate(1, 0, 0)
	occ, err := h.Occurrences(context.Background(), "alice@example.com|alice@example.com", start, end)
	if err != nil {
		t.Fatal(err)
	}
	if f.eventPages != 3 {
		t.Errorf("pages = %d, want 3", f.eventPages)
	}
	q := f.eventQueries[0]
	if q["singleEvents"] != "true" || q["timeMin"] != "2026-11-01T23:00:00Z" || q["timeMax"] != "2027-11-01T23:00:00Z" || q["id"] != "alice@example.com" {
		t.Errorf("query = %v", q)
	}
	if len(occ) != 4 {
		t.Fatalf("occurrences = %+v", occ)
	}
	byKey := map[string]pluginsdk.Occurrence{}
	for _, o := range occ {
		byKey[o.Key] = o
	}
	if o := byKey["e1"]; o.Title != "Zahnarzt" || o.Start != "2026-12-03T10:00:00+01:00" || o.AllDay || o.UID != "e1" {
		t.Errorf("e1 = %+v", o)
	}
	if o := byKey["e3"]; !o.AllDay || o.Start != "2026-12-24" || o.End != "2026-12-27" {
		t.Errorf("e3 = %+v", o)
	}
	if o := byKey["e5_20261210T080000Z"]; !o.Recurring || o.Title != "(Ohne Titel)" || o.UID != o.Key {
		t.Errorf("e5 = %+v", o)
	}
	if _, ok := byKey["e4"]; ok {
		t.Error("cancelled event reported")
	}
	// A calendar ID with special characters is escaped.
	if _, err := h.Occurrences(context.Background(), "alice@example.com|fam#x@group.calendar.google.com", start, end); err != nil {
		t.Fatal(err)
	}
	if f.eventQueries[len(f.eventQueries)-1]["id"] != "fam#x@group.calendar.google.com" {
		t.Errorf("id = %v", f.eventQueries[len(f.eventQueries)-1])
	}
	for _, bad := range []string{"nokey", "ghost@example.com|x"} {
		_, err := h.Occurrences(context.Background(), bad, start, end)
		var pe *pluginsdk.Error
		if !errors.As(err, &pe) || pe.Code != "not_found" {
			t.Errorf("%s: %v", bad, err)
		}
	}
}

func TestExpiredAccessTokenIsRefreshed(t *testing.T) {
	f, _ := aliceFake(t)
	h, _ := newHandler(t, f, t.TempDir())
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	// Nothing cached yet (login does not keep the access token): first call refreshes.
	f.reject401 = true // Google rejects the (fresh) token once: refresh and retry
	cals, err := h.Calendars(context.Background())
	if err != nil || len(cals) != 2 {
		t.Fatalf("%v %v", cals, err)
	}
	// Token past its expiry is refreshed before the call.
	h.now = func() time.Time { return time.Date(2026, 12, 2, 14, 0, 0, 0, time.UTC) }
	f.mu.Lock()
	before := f.accessSeq
	f.mu.Unlock()
	if _, err := h.Calendars(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.accessSeq != before+1 {
		t.Errorf("access tokens issued: %d -> %d", before, f.accessSeq)
	}
}

func TestRevokedRefreshTokenMakesAccountUnavailable(t *testing.T) {
	f, _ := aliceFake(t)
	h, out := newHandler(t, f, t.TempDir())
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	a := h.sortedAccounts()[0]
	ctx := context.Background()
	h.poll(ctx, a)
	if s := out.lastState(); !strings.HasSuffix(s, "available ") {
		t.Fatalf("state = %q", s)
	}
	f.refreshFail = "invalid_grant"
	h.now = func() time.Time { return time.Date(2026, 12, 2, 18, 0, 0, 0, time.UTC) } // access token expired
	h.poll(ctx, a)
	h.poll(ctx, a)
	h.poll(ctx, a)
	if s := out.lastState(); s != "account-alice@example.com/connected unavailable auth_failed" {
		t.Errorf("state = %q", s)
	}
	if out.warns() != 1 {
		t.Errorf("%d warnings, want 1 (one per state change)", out.warns())
	}
	if st := a.status(); st["connected"] != false || st["error"] != "auth_failed" {
		t.Errorf("status = %v", st)
	}
	// Calendars of the broken account stay (last known list), occurrences give a code.
	cals, err := h.Calendars(ctx)
	if err != nil || len(cals) != 2 {
		t.Errorf("calendars = %v %v", cals, err)
	}
	_, err = h.Occurrences(ctx, cals[0].ID, time.Now(), time.Now().Add(time.Hour))
	var pe *pluginsdk.Error
	if !errors.As(err, &pe) || pe.Code != "auth_failed" {
		t.Errorf("err = %v", err)
	}
	assertNoSecrets(t, out.allLogs(), err.Error())
	// Recovery: available again, core told once, no new warning.
	f.refreshFail = ""
	changes := out.changes
	h.poll(ctx, a)
	if s := out.lastState(); !strings.HasSuffix(s, "available ") || out.changes != changes+1 {
		t.Errorf("state = %q, changes %d -> %d", s, changes, out.changes)
	}
}

func TestTransientFailureNeedsTwoPolls(t *testing.T) {
	f, _ := aliceFake(t)
	h, out := newHandler(t, f, t.TempDir())
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	a := h.sortedAccounts()[0]
	h.poll(context.Background(), a)
	n := len(out.states)
	f.failList = 5
	h.poll(context.Background(), a)
	if len(out.states) != n {
		t.Error("first failure already changed the state")
	}
	h.poll(context.Background(), a)
	h.poll(context.Background(), a)
	if s := out.lastState(); s != "account-alice@example.com/connected unavailable no_response" {
		t.Errorf("state = %q", s)
	}
	if out.warns() != 1 {
		t.Errorf("warns = %d", out.warns())
	}
	f.failList = 0
	h.poll(context.Background(), a)
	if s := out.lastState(); !strings.HasSuffix(s, "available ") {
		t.Errorf("state = %q", s)
	}
}

func TestChangedCalendarListNotifiesCore(t *testing.T) {
	f, alice := aliceFake(t)
	h, out := newHandler(t, f, t.TempDir())
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	a := h.sortedAccounts()[0]
	h.poll(context.Background(), a)
	n := out.changes
	h.poll(context.Background(), a)
	if out.changes != n {
		t.Error("unchanged list notified the core")
	}
	f.mu.Lock()
	alice.calendars = append(alice.calendars, cal("new@group.calendar.google.com", "Neu", false))
	f.mu.Unlock()
	h.poll(context.Background(), a)
	if out.changes != n+1 {
		t.Errorf("changes %d -> %d", n, out.changes)
	}
}

func TestAPIDisabledCode(t *testing.T) {
	f, _ := aliceFake(t)
	h, _ := newHandler(t, f, t.TempDir())
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	f.apiDisabled = true
	_, err := h.Calendars(context.Background())
	var pe *pluginsdk.Error
	if !errors.As(err, &pe) || pe.Code != "api_disabled" {
		t.Errorf("err = %v", err)
	}
}

func TestNoRedirectCarriesCredentials(t *testing.T) {
	other := newFake(t)
	redirecting := httptest.NewServer(httpRedirect(other.srv.URL + "/token"))
	defer redirecting.Close()
	ep := other.endpoints()
	ep.Token = redirecting.URL + "/token"
	_, err := refreshToken(context.Background(), newHTTPClient(), ep, oauthClient{ID: testClientID, Secret: testClientSecret}, "r")
	if err == nil {
		t.Fatal("redirect was followed")
	}
	if strings.Contains(err.Error(), testClientSecret) {
		t.Error("secret in error")
	}
}

func TestConfigAndStoreErrors(t *testing.T) {
	if c, err := parseConfig(nil); err != nil || c.PollMinutes != 5 {
		t.Errorf("%v %v", c, err)
	}
	for _, bad := range []string{`{"poll_minutes":0}`, `{"poll_minutes":61}`, `[1]`} {
		if _, err := parseConfig(json.RawMessage(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, accountsFile), []byte(`{"accounts":[{"email":"A@x","refresh_token":"sekret"}]}`), 0o600)
	_, err := store{dir: dir}.load()
	if err == nil || strings.Contains(err.Error(), "sekret") {
		t.Errorf("err = %v", err)
	}
	if _, err := (store{}).load(); err != nil {
		t.Error(err)
	}
	if err := (store{}).save(storeData{}); err == nil {
		t.Error("save without dir")
	}
}

func TestNames(t *testing.T) {
	for in, want := range map[string]string{"": "de", "de": "de", "EN": "en", "en-US": "en", "fr": "de"} {
		if got := normalizeLocale(in); got != want {
			t.Errorf("%q = %q", in, got)
		}
	}
	for k := range textDE {
		if textDE[k] == "" || textEN[k] == "" {
			t.Errorf("key %s", k)
		}
	}
	for k := range textEN {
		if textDE[k] == "" {
			t.Errorf("key %s missing in de", k)
		}
	}
	a := &account{email: "a@b.c"}
	if d := a.device("en"); d.Name != "Google Calendar (a@b.c)" || d.Capabilities[0].Name != "Connection" {
		t.Errorf("%+v", d)
	}
	if d := a.device(""); d.Capabilities[0].Name != "Verbindung" {
		t.Errorf("%+v", d)
	}
}

func TestStartWithoutDataDir(t *testing.T) {
	f, _ := aliceFake(t)
	h, _ := newHandler(t, f, "")
	_, err := h.Action(context.Background(), "start", mustJSON(map[string]string{"client_id": testClientID, "client_secret": testClientSecret}))
	var pe *pluginsdk.Error
	if !errors.As(err, &pe) || pe.Code != "storage" {
		t.Errorf("err = %v", err)
	}
}

func TestClientIsKeptPerAccount(t *testing.T) {
	f, _ := aliceFake(t)
	bob := &fakeAccount{email: "bob@example.com", code: "code-bob", refresh: "refresh-bob-secret", cid: "9999999999-bob.apps.googleusercontent.com", csecret: "GOCSPX-bobs-own-client",
		calendars: []map[string]any{cal("bob@example.com", "Bob", true)}}
	f.accounts = append(f.accounts, bob)
	dir := t.TempDir()
	h, _ := newHandler(t, f, dir)
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	// A second account with another client does not replace the first one's.
	if _, err := loginWith(t, h, "code-bob", bob.cid, bob.csecret); err != nil {
		t.Fatal(err)
	}
	data, err := store{dir: dir}.load()
	if err != nil || len(data.Accounts) != 2 {
		t.Fatalf("%+v %v", data, err)
	}
	if a := data.Accounts[0]; a.Email != "alice@example.com" || a.ClientID != testClientID || a.ClientSecret != testClientSecret {
		t.Errorf("alice = %+v", a)
	}
	if b := data.Accounts[1]; b.ClientID != bob.cid || b.ClientSecret != bob.csecret {
		t.Errorf("bob = %+v", b)
	}
	// Both accounts keep working (each refreshes with its own client), also after a restart.
	h2, _ := newHandler(t, f, dir)
	if cals, err := h2.Calendars(context.Background()); err != nil || len(cals) != 3 {
		t.Fatalf("%v %v", cals, err)
	}
	// Removing one account removes only its client.
	if _, err := h2.Action(context.Background(), "remove", mustJSON(map[string]string{"email": "alice@example.com"})); err != nil {
		t.Fatal(err)
	}
	data, _ = store{dir: dir}.load()
	if len(data.Accounts) != 1 || data.Accounts[0].ClientID != bob.cid {
		t.Errorf("store = %+v", data)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, accountsFile)); strings.Contains(string(raw), testClientSecret) {
		t.Error("removed account's client secret left in the file")
	}
	// start without client data offers the client of an existing account.
	if _, err := h2.Action(context.Background(), "start", mustJSON(map[string]string{})); err != nil {
		t.Errorf("start with saved client: %v", err)
	}
}

func TestLegacyStoreIsMigrated(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"version":1,"client_id":"` + testClientID + `","client_secret":"` + testClientSecret + `","accounts":[{"email":"alice@example.com","refresh_token":"refresh-alice-secret"}]}`
	if err := os.WriteFile(filepath.Join(dir, accountsFile), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	d, err := store{dir: dir}.load()
	if err != nil || len(d.Accounts) != 1 || d.Accounts[0].ClientID != testClientID || d.ClientID != "" {
		t.Fatalf("%+v %v", d, err)
	}
	if err := (store{dir: dir}).save(d); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, accountsFile))
	var back map[string]any
	_ = json.Unmarshal(raw, &back)
	if _, ok := back["client_id"]; ok {
		t.Errorf("top-level client written: %s", raw)
	}
}

func mustQuery(t *testing.T, raw string) url.Values {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u.Query()
}
