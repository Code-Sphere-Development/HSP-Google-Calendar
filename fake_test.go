package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// recSink records what the handler reports.
type recSink struct {
	mu      sync.Mutex
	devices map[string]pluginsdk.Device
	removed []string
	states  []string // "capID avail reason"
	changes int
	logs    []string
}

func newSink() *recSink { return &recSink{devices: map[string]pluginsdk.Device{}} }

func (s *recSink) UpsertDevice(d pluginsdk.Device) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.devices[d.ExternalID] = d
	return nil
}
func (s *recSink) RemoveDevice(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.devices, id)
	s.removed = append(s.removed, id)
	return nil
}
func (s *recSink) StateWithReason(id string, a pluginsdk.Availability, reason string, _ any) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.states = append(s.states, fmt.Sprintf("%s %s %s", id, a, reason))
	return nil
}
func (s *recSink) ProviderChanged(string, ...string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.changes++
	return nil
}
func (s *recSink) Logf(level, format string, args ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.logs = append(s.logs, level+": "+fmt.Sprintf(format, args...))
}
func (s *recSink) allLogs() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.Join(s.logs, "\n")
}
func (s *recSink) lastState() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.states) == 0 {
		return ""
	}
	return s.states[len(s.states)-1]
}
func (s *recSink) warns() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, l := range s.logs {
		if strings.HasPrefix(l, "warn") {
			n++
		}
	}
	return n
}

const (
	testClientID     = "1234567890-abc.apps.googleusercontent.com"
	testClientSecret = "GOCSPX-supersecretclientvalue"
)

// fakeAccount is what the fake Google knows about one account.
type fakeAccount struct {
	email        string
	code         string // valid authorization code
	refresh      string
	calendars    []map[string]any
	events       map[string][]map[string]any // by calendar ID
	cid, csecret string                      // the OAuth client of this account; empty: the test client
	scope        string                      // scope the token endpoint reports; empty: read and write
}

// grantedScope is what the fake token endpoint reports.
func (a *fakeAccount) grantedScope() string {
	if a.scope != "" {
		return a.scope
	}
	return scopeEvents + " " + scopeCalendarList
}

func (a *fakeAccount) clientOK(id, secret string) bool {
	cid, cs := a.cid, a.csecret
	if cid == "" {
		cid, cs = testClientID, testClientSecret
	}
	return id == cid && secret == cs
}

// fakeGoogle serves the token endpoint, revoke and the Calendar API.
type fakeGoogle struct {
	t   *testing.T
	srv *httptest.Server
	mu  sync.Mutex

	accounts     []*fakeAccount
	accessSeq    int
	valid        map[string]string // access token -> email
	revoked      []string
	failList     int    // answer this many calendarList requests with 500
	refreshFail  string // refresh requests answer this OAuth error
	apiDisabled  bool
	eventPages   int // number of events pages seen
	lastVerifier string
	reject401    bool // reject the next API call with 401 once
	eventQueries []map[string]string
	redirects    map[string]bool // redirect URIs the token endpoint accepts besides the loopback one
	writes       []fakeWrite     // what the Calendar API was asked to write
	etagSeq      int
	bumpOnGet    bool // a GET of one event answers its etag and then changes it (a concurrent edit)
	seenScope    string
}

// fakeWrite records one write request.
type fakeWrite struct {
	method, path, ifMatch, query string
	body                         map[string]any
}

func newFake(t *testing.T, accs ...*fakeAccount) *fakeGoogle {
	f := &fakeGoogle{t: t, accounts: accs, valid: map[string]string{}}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", f.token)
	mux.HandleFunc("/revoke", f.revokeH)
	mux.HandleFunc("/calendar/users/me/calendarList", f.calList)
	mux.HandleFunc("/calendar/calendars/", f.events)
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGoogle) endpoints() endpoints {
	return endpoints{Auth: f.srv.URL + "/auth", Token: f.srv.URL + "/token", Revoke: f.srv.URL + "/revoke", API: f.srv.URL + "/calendar"}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func (f *fakeGoogle) token(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	_ = r.ParseForm()
	known := false
	for _, a := range f.accounts {
		known = known || a.clientOK(r.Form.Get("client_id"), r.Form.Get("client_secret"))
	}
	if !known {
		writeJSON(w, 401, map[string]any{"error": "invalid_client"})
		return
	}
	switch r.Form.Get("grant_type") {
	case "authorization_code":
		for _, a := range f.accounts {
			if a.code != "" && a.code == r.Form.Get("code") {
				a.code = "" // single use
				if !a.clientOK(r.Form.Get("client_id"), r.Form.Get("client_secret")) {
					writeJSON(w, 401, map[string]any{"error": "invalid_client"})
					return
				}
				if ru := r.Form.Get("redirect_uri"); r.Form.Get("code_verifier") == "" || (ru != redirectURI && !f.redirects[ru]) {
					writeJSON(w, 400, map[string]any{"error": "invalid_grant"})
					return
				}
				f.lastVerifier = r.Form.Get("code_verifier")
				resp := map[string]any{"access_token": f.newAccess(a), "expires_in": 3600, "token_type": "Bearer", "scope": a.grantedScope()}
				if a.refresh != "" {
					resp["refresh_token"] = a.refresh
				}
				writeJSON(w, 200, resp)
				return
			}
		}
		writeJSON(w, 400, map[string]any{"error": "invalid_grant", "error_description": "Bad Request"})
	case "refresh_token":
		if f.refreshFail != "" {
			writeJSON(w, 400, map[string]any{"error": f.refreshFail})
			return
		}
		for _, a := range f.accounts {
			if a.refresh != "" && a.refresh == r.Form.Get("refresh_token") {
				if !a.clientOK(r.Form.Get("client_id"), r.Form.Get("client_secret")) {
					writeJSON(w, 401, map[string]any{"error": "invalid_client"})
					return
				}
				writeJSON(w, 200, map[string]any{"access_token": f.newAccess(a), "expires_in": 3600})
				return
			}
		}
		writeJSON(w, 400, map[string]any{"error": "invalid_grant"})
	default:
		writeJSON(w, 400, map[string]any{"error": "unsupported_grant_type"})
	}
}

func (f *fakeGoogle) newAccess(a *fakeAccount) string {
	f.accessSeq++
	tok := fmt.Sprintf("access-%d-%s", f.accessSeq, a.email)
	f.valid[tok] = a.email
	return tok
}

func (f *fakeGoogle) revokeH(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	f.mu.Lock()
	f.revoked = append(f.revoked, r.Form.Get("token"))
	f.mu.Unlock()
	writeJSON(w, 200, map[string]any{})
}

// auth checks the bearer token and returns the account.
func (f *fakeGoogle) auth(w http.ResponseWriter, r *http.Request) *fakeAccount {
	if f.reject401 {
		f.reject401 = false
		writeJSON(w, 401, map[string]any{"error": map[string]any{"code": 401}})
		return nil
	}
	email, ok := f.valid[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	if !ok {
		writeJSON(w, 401, map[string]any{"error": map[string]any{"code": 401}})
		return nil
	}
	if f.apiDisabled {
		writeJSON(w, 403, map[string]any{"error": map[string]any{"code": 403, "errors": []any{map[string]any{"reason": "accessNotConfigured"}}}})
		return nil
	}
	for _, a := range f.accounts {
		if a.email == email {
			return a
		}
	}
	return nil
}

func (f *fakeGoogle) calList(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failList > 0 {
		f.failList--
		writeJSON(w, 500, map[string]any{"error": "boom"})
		return
	}
	a := f.auth(w, r)
	if a == nil {
		return
	}
	writeJSON(w, 200, map[string]any{"items": a.calendars})
}

func (f *fakeGoogle) events(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a := f.auth(w, r)
	if a == nil {
		return
	}
	if f.writeAPI(w, r, a) {
		return
	}
	id := strings.TrimSuffix(strings.TrimPrefix(r.URL.EscapedPath(), "/calendar/calendars/"), "/events")
	id = unescape(id)
	q := r.URL.Query()
	f.eventQueries = append(f.eventQueries, map[string]string{"id": id, "timeMin": q.Get("timeMin"), "timeMax": q.Get("timeMax"),
		"singleEvents": q.Get("singleEvents"), "pageToken": q.Get("pageToken")})
	all := a.events[id]
	// two per page
	start := 0
	if p := q.Get("pageToken"); p != "" {
		fmt.Sscanf(p, "p%d", &start)
	}
	end := start + 2
	resp := map[string]any{}
	if end < len(all) {
		resp["nextPageToken"] = fmt.Sprintf("p%d", end)
	} else {
		end = len(all)
	}
	f.eventPages++
	resp["items"] = all[start:end]
	writeJSON(w, 200, resp)
}

func unescape(s string) string {
	r := strings.NewReplacer("%40", "@", "%23", "#", "%2F", "/")
	return r.Replace(s)
}

func cal(id, name string, primary bool) map[string]any {
	return map[string]any{"id": id, "summary": name, "backgroundColor": "#9FE1E7", "accessRole": "owner", "primary": primary}
}

func timed(id, title, start, end string) map[string]any {
	return map[string]any{"id": id, "iCalUID": id + "@google.com", "status": "confirmed", "summary": title,
		"start": map[string]any{"dateTime": start}, "end": map[string]any{"dateTime": end}}
}

// newHandler starts a handler against the fake with a temp data dir.
func newHandler(t *testing.T, f *fakeGoogle, dir string) (*handler, *recSink) {
	t.Helper()
	out := newSink()
	h := &handler{manual: true, st: store{dir: dir}, ep: f.endpoints(), locale: "de",
		now: func() time.Time { return time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC) }}
	if err := h.start(context.Background(), out, nil); err != nil {
		t.Fatal(err)
	}
	return h, out
}

// login runs start+finish for the account with the code.
func login(t *testing.T, h *handler, code string) (json.RawMessage, error) {
	t.Helper()
	return loginWith(t, h, code, testClientID, testClientSecret)
}

func loginWith(t *testing.T, h *handler, code, cid, csecret string) (json.RawMessage, error) {
	t.Helper()
	res, err := h.Action(context.Background(), "start", mustJSON(map[string]string{"client_id": cid, "client_secret": csecret}))
	if err != nil {
		t.Fatalf("start: %v", err)
	}
	var st struct {
		Session string `json:"session"`
		AuthURL string `json:"auth_url"`
	}
	if err := json.Unmarshal(res, &st); err != nil {
		t.Fatal(err)
	}
	return h.Action(context.Background(), "finish", mustJSON(map[string]string{"session": st.Session,
		"redirected": redirectURI + "/?state=" + stateOf(t, st.AuthURL) + "&code=" + code + "&scope=x"}))
}

func mustJSON(v any) json.RawMessage {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

func stateOf(t *testing.T, authURL string) string {
	t.Helper()
	i := strings.Index(authURL, "state=")
	if i < 0 {
		t.Fatalf("no state in %s", authURL)
	}
	s := authURL[i+len("state="):]
	if j := strings.IndexByte(s, '&'); j >= 0 {
		s = s[:j]
	}
	return s
}

func httpRedirect(to string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, to, http.StatusTemporaryRedirect) })
}
