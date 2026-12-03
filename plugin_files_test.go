package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// The core validates the manifest itself (make check runs market pack).
// These tests check what market pack does not: the declared values, the
// configuration schema, the texts and the sandbox rules of the page.

func readTexts(t *testing.T) map[string]map[string]string {
	t.Helper()
	texts := map[string]map[string]string{}
	for _, lang := range []string{"de", "en"} {
		b, err := os.ReadFile(filepath.Join("plugin", "i18n", lang+".json"))
		if err != nil {
			t.Fatal(err)
		}
		tx := map[string]string{}
		if err := json.Unmarshal(b, &tx); err != nil {
			t.Fatal(err)
		}
		texts[lang] = tx
	}
	return texts
}

func TestManifest(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("plugin", "plugin.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, line := range strings.Split(string(raw), "\n") {
		line, _, _ = strings.Cut(line, "#")
		k, v, ok := strings.Cut(line, ":")
		if ok && !strings.HasPrefix(k, " ") {
			got[strings.TrimSpace(k)] = strings.TrimSpace(v)
		}
	}
	want := map[string]string{"id": "googlecalendar", "name": "{de: Google Kalender, en: Google Calendar}", "protocol": "1",
		"executable": "plugin-googlecalendar", "config_schema": "schema.json", "translations": "i18n", "provides": "[calendar]"}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if !regexp.MustCompile(`^\d+\.\d+\.\d+$`).MatchString(got["version"]) {
		t.Errorf("version %q", got["version"])
	}
	m := string(raw)
	for _, want := range []string{"id: googlecalendar", "element: gcal-page", "id: add", "element: gcal-add-page", "script: ui/gcal-page.js", "add_device:", "page: add"} {
		if !strings.Contains(m, want) {
			t.Errorf("manifest lacks %q", want)
		}
	}
	if n := strings.Count(m, "min: admin"); n != 10 { // 2 pages + 8 actions
		t.Errorf("%d admin-only entries, want 10", n)
	}
	for _, bad := range []string{"min: control", "min: view"} {
		if strings.Contains(m, bad) {
			t.Errorf("manifest has %q", bad)
		}
	}
	for _, a := range []string{"status", "list", "refresh", "start", "finish", "oauth_callback", "login_status", "remove"} {
		if !strings.Contains(m, "{id: "+a+", min: admin}") {
			t.Errorf("action %s missing or not admin-only", a)
		}
	}
}

func TestSchema(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("plugin", "schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	var s struct {
		Type       string   `json:"type"`
		Required   []string `json:"required"`
		Properties map[string]struct {
			Type    string  `json:"type"`
			Title   string  `json:"title"`
			Default float64 `json:"default"`
			Min     *int    `json:"minimum"`
			Max     *int    `json:"maximum"`
			Format  string  `json:"format"`
		} `json:"properties"`
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		t.Fatal(err)
	}
	if s.Type != "object" || len(s.Required) != 0 || len(s.Properties) != 1 {
		t.Errorf("schema = %+v", s)
	}
	p := s.Properties["poll_minutes"]
	if p.Type != "integer" || p.Min == nil || *p.Min != minPollMinutes || p.Max == nil || *p.Max != maxPollMinutes || p.Default != defaultPollMinutes {
		t.Errorf("poll_minutes = %+v", p)
	}
	for lang, tx := range readTexts(t) {
		for name, pr := range s.Properties {
			if pr.Title == "" || tx[pr.Title] == "" {
				t.Errorf("%s: no %s text for %q", name, lang, pr.Title)
			}
		}
	}
}

const pageKeyRe = `'(googlecalendar\.(?:ui|add|val|err)\.[a-z_.]+)'`

func readPage(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("plugin", "ui", "gcal-page.js"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Every text the page uses exists in both languages, no stale keys remain,
// and the error codes the plugin can answer with all have a text.
func TestTextsBothWays(t *testing.T) {
	js := readPage(t)
	used := map[string]bool{}
	for _, m := range regexp.MustCompile(pageKeyRe).FindAllStringSubmatch(js, -1) {
		used[m[1]] = true
	}
	if len(used) < 25 {
		t.Fatalf("found only %d keys", len(used))
	}
	texts := readTexts(t)
	for lang, tx := range texts {
		for k := range used {
			if tx[k] == "" {
				t.Errorf("%s: no text for %s", lang, k)
			}
		}
		for k, v := range tx {
			dynamic := strings.HasPrefix(k, "googlecalendar.err.") || strings.HasPrefix(k, "googlecalendar.config.")
			if v == "" || texts["de"][k] == "" || texts["en"][k] == "" {
				t.Errorf("key %s incomplete", k)
			}
			if !used[k] && !dynamic {
				t.Errorf("%s: key %s is not used by the page", lang, k)
			}
		}
	}
	// Codes of pluginsdk.Errorf and of codeOf in the Go sources.
	var codes []string
	for _, f := range []string{"actions.go", "account.go", "provider.go", "write.go"} {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range regexp.MustCompile(`(?:Errorf\(|return )"([a-z_]+)"`).FindAllStringSubmatch(string(b), -1) {
			codes = append(codes, m[1])
		}
	}
	for _, code := range codes {
		for lang, tx := range texts {
			if tx["googlecalendar.err."+code] == "" && code != "canceled" {
				t.Errorf("%s: no error text for code %q", lang, code)
			}
		}
	}
}

// The page runs in a sandboxed iframe (allow-scripts only, opaque origin):
// no form submit, no window.top, no fetch except the guarded text fallback.
func TestPageWorksInSandbox(t *testing.T) {
	js := readPage(t)
	for _, bad := range []string{"createElement('form'", "el('form'", "addEventListener('submit'", "window.top", "window.parent", "parent.", "XMLHttpRequest", "localStorage", "document.cookie", "window.open", "target:"} {
		if strings.Contains(js, bad) {
			t.Errorf("page uses %q, which does not work in the sandbox", bad)
		}
	}
	if n := strings.Count(js, "fetch("); n != 1 || !strings.Contains(js, "window.origin === 'null'") {
		t.Errorf("%d fetch calls, the only one must be the text fallback guarded against the sandbox", n)
	}
	if !strings.Contains(js, "window.smarthome.t") || strings.Index(js, "window.smarthome.t") > strings.Index(js, "texts[key]") {
		t.Error("window.smarthome.t must be asked before the fallback texts")
	}
	if !strings.Contains(js, "type: 'button'") || !strings.Contains(js, "ev.key === 'Enter'") {
		t.Error("buttons must be type=button and Enter handled by hand")
	}
	if !strings.Contains(js, "window.smarthome.pluginAction(PLUGIN_ID") {
		t.Error("actions must go through window.smarthome.pluginAction")
	}
	for _, call := range regexp.MustCompile(`call\('(\w+)'`).FindAllStringSubmatch(js, -1) {
		switch call[1] {
		case "list", "start", "finish", "remove", "login_status", "oauth_redirect_uri":
		default:
			t.Errorf("page calls action %q", call[1])
		}
	}
	// The page never asks for or shows tokens.
	for _, bad := range []string{"refresh_token", "access_token"} {
		if strings.Contains(js, bad) {
			t.Errorf("page mentions %s", bad)
		}
	}
}

// The loop polls, and stops with the context.
func TestLoopStopsOnShutdown(t *testing.T) {
	f, _ := aliceFake(t)
	dir := t.TempDir()
	h, _ := newHandler(t, f, dir)
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	out := newSink()
	h2 := &handler{pollEvery: 20 * time.Millisecond, st: store{dir: dir}, ep: f.endpoints(), locale: "en"}
	if err := h2.start(ctx, out, nil); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for out.lastState() == "" && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasSuffix(out.lastState(), "available ") {
		t.Fatalf("state = %q", out.lastState())
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	n := len(out.states)
	time.Sleep(100 * time.Millisecond)
	if len(out.states) != n {
		t.Error("loop still reports after shutdown")
	}
	if out.warns() != 0 {
		t.Errorf("warnings: %s", out.allLogs())
	}
}
