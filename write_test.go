package main

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

const aliceCal = "alice@example.com|alice@example.com"

func pluginCode(err error) string {
	var pe *pluginsdk.Error
	if errors.As(err, &pe) {
		return pe.Code
	}
	if err != nil {
		return "other:" + err.Error()
	}
	return ""
}

// writableAlice: a logged-in account with the write scope and the calendars
// "alice@example.com" (owner) and a family calendar (the role is set per test).
func writableAlice(t *testing.T) (*fakeGoogle, *fakeAccount, *handler, *recSink) {
	t.Helper()
	f, a := aliceFake(t)
	a.events["alice@example.com"] = append(a.events["alice@example.com"],
		map[string]any{"id": "w1", "etag": "\"w1-0\"", "status": "confirmed", "summary": "Besprechung", "description": "alt", "location": "Raum 1",
			"start": map[string]any{"dateTime": "2026-12-08T09:00:00+01:00"}, "end": map[string]any{"dateTime": "2026-12-08T10:00:00+01:00"}},
		map[string]any{"id": "rec_20261209", "etag": "\"r-0\"", "status": "confirmed", "summary": "Serie", "recurringEventId": "rec",
			"start": map[string]any{"dateTime": "2026-12-09T09:00:00Z"}, "end": map[string]any{"dateTime": "2026-12-09T10:00:00Z"}},
		map[string]any{"id": "bday", "etag": "\"b-0\"", "status": "confirmed", "summary": "Geburtstag", "eventType": "birthday",
			"start": map[string]any{"date": "2026-12-10"}, "end": map[string]any{"date": "2026-12-11"}},
		map[string]any{"id": "gone", "etag": "\"g-0\"", "status": "cancelled", "start": map[string]any{"date": "2026-12-10"}, "end": map[string]any{"date": "2026-12-11"}},
	)
	h, out := newHandler(t, f, t.TempDir())
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	return f, a, h, out
}

func (f *fakeGoogle) find(a *fakeAccount, cal, id string) map[string]any {
	for _, e := range a.events[cal] {
		if e["id"] == id {
			return e
		}
	}
	return nil
}

func TestCreateEventTimedAndAllDay(t *testing.T) {
	f, a, h, out := writableAlice(t)
	ctx := context.Background()
	got, err := h.CreateEvent(ctx, pluginsdk.CreateEventRequest{CalendarID: aliceCal, Title: "  Zahnarzt ", Location: "Praxis", Description: "Kontrolle",
		Start: "2026-12-05T09:30:00+01:00", End: "2026-12-05T10:15:00+01:00"})
	if err != nil || got.UID == "" {
		t.Fatalf("create: %+v %v", got, err)
	}
	w := f.writes[len(f.writes)-1]
	if w.method != "POST" || w.ifMatch != "" || !strings.Contains(w.query, "sendUpdates=none") {
		t.Fatalf("request %+v", w)
	}
	s, _ := w.body["start"].(map[string]any)
	e, _ := w.body["end"].(map[string]any)
	if w.body["summary"] != "Zahnarzt" || w.body["location"] != "Praxis" || w.body["description"] != "Kontrolle" ||
		s["dateTime"] != "2026-12-05T09:30:00+01:00" || e["dateTime"] != "2026-12-05T10:15:00+01:00" || s["date"] != nil {
		t.Fatalf("body %v", w.body)
	}
	// Timed events keep their offset: the plugin reports them back unchanged.
	occ, err := h.Occurrences(ctx, aliceCal, mustTime("2026-12-01T00:00:00Z"), mustTime("2026-12-31T00:00:00Z"))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, o := range occ {
		if o.UID == got.UID {
			found = o.Title == "Zahnarzt" && o.Start == "2026-12-05T09:30:00+01:00" && !o.AllDay
		}
	}
	if !found {
		t.Fatalf("created event not reported: %+v", occ)
	}

	// All-day: dates, end exclusive, no dateTime and no empty optional fields.
	got, err = h.CreateEvent(ctx, pluginsdk.CreateEventRequest{CalendarID: aliceCal, Title: "Urlaub", AllDay: true, Start: "2026-12-24", End: "2026-12-27"})
	if err != nil {
		t.Fatal(err)
	}
	w = f.writes[len(f.writes)-1]
	s, _ = w.body["start"].(map[string]any)
	e, _ = w.body["end"].(map[string]any)
	if s["date"] != "2026-12-24" || e["date"] != "2026-12-27" || s["dateTime"] != nil || w.body["location"] != nil || w.body["description"] != nil {
		t.Fatalf("all-day body %v", w.body)
	}
	if ev := f.find(a, "alice@example.com", got.UID); ev == nil {
		t.Fatal("not stored at Google")
	}
	assertNoSecrets(t, out.allLogs())
}

func TestCreateEventRejectsBadInput(t *testing.T) {
	f, _, h, _ := writableAlice(t)
	ctx := context.Background()
	n := len(f.writes)
	for name, r := range map[string]pluginsdk.CreateEventRequest{
		"empty title":       {CalendarID: aliceCal, Title: "  ", Start: "2026-12-05T09:00:00Z", End: "2026-12-05T10:00:00Z"},
		"end before start":  {CalendarID: aliceCal, Title: "a", Start: "2026-12-05T10:00:00Z", End: "2026-12-05T09:00:00Z"},
		"not RFC 3339":      {CalendarID: aliceCal, Title: "a", Start: "2026-12-05 09:00", End: "2026-12-05 10:00"},
		"date for timed":    {CalendarID: aliceCal, Title: "a", Start: "2026-12-05", End: "2026-12-06"},
		"all-day one day":   {CalendarID: aliceCal, Title: "a", AllDay: true, Start: "2026-12-05", End: "2026-12-05"},
		"all-day with time": {CalendarID: aliceCal, Title: "a", AllDay: true, Start: "2026-12-05T00:00:00Z", End: "2026-12-06T00:00:00Z"},
	} {
		if _, err := h.CreateEvent(ctx, r); pluginCode(err) != "invalid_args" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.writes) != n {
		t.Fatal("invalid requests reached Google")
	}
	for name, id := range map[string]string{"unknown account": "nobody@example.com|x", "unknown calendar": "alice@example.com|nope", "malformed": "x"} {
		_, err := h.CreateEvent(ctx, pluginsdk.CreateEventRequest{CalendarID: id, Title: "a", Start: "2026-12-05T09:00:00Z", End: "2026-12-05T10:00:00Z"})
		if pluginCode(err) != pluginsdk.CodeEventNotFound {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestWritesNeedWriterOrOwnerRole(t *testing.T) {
	f, a := aliceFake(t)
	a.calendars = append(a.calendars,
		map[string]any{"id": "reader@group", "summary": "Nur lesen", "accessRole": "reader"},
		map[string]any{"id": "writer@group", "summary": "Schreiben", "accessRole": "writer"})
	a.events["writer@group"] = []map[string]any{}
	h, _ := newHandler(t, f, t.TempDir())
	if _, err := login(t, h, "code-alice"); err != nil {
		t.Fatal(err)
	}
	cals, err := h.Calendars(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	writable := map[string]bool{}
	for _, c := range cals {
		writable[c.ID] = c.Writable
	}
	if !writable[aliceCal] || !writable["alice@example.com|writer@group"] || writable["alice@example.com|reader@group"] {
		t.Fatalf("writable flags %v", writable)
	}
	ctx := context.Background()
	n := len(f.writes)
	if _, err := h.CreateEvent(ctx, pluginsdk.CreateEventRequest{CalendarID: "alice@example.com|reader@group", Title: "a",
		Start: "2026-12-05T09:00:00Z", End: "2026-12-05T10:00:00Z"}); pluginCode(err) != pluginsdk.CodeEventReadOnly {
		t.Fatalf("reader calendar: %v", err)
	}
	if err := h.DeleteEvent(ctx, pluginsdk.DeleteEventRequest{CalendarID: "alice@example.com|reader@group", UID: "x"}); pluginCode(err) != pluginsdk.CodeEventReadOnly {
		t.Fatalf("delete in a reader calendar: %v", err)
	}
	if len(f.writes) != n {
		t.Fatal("Google was asked to write into a read-only calendar")
	}
	if _, err := h.CreateEvent(ctx, pluginsdk.CreateEventRequest{CalendarID: "alice@example.com|writer@group", Title: "a",
		Start: "2026-12-05T09:00:00Z", End: "2026-12-05T10:00:00Z"}); err != nil {
		t.Fatalf("writer calendar: %v", err)
	}
}

func TestUpdateEvent(t *testing.T) {
	f, a, h, _ := writableAlice(t)
	ctx := context.Background()
	title, empty := "Besprechung neu", ""
	if err := h.UpdateEvent(ctx, pluginsdk.UpdateEventRequest{CalendarID: aliceCal, UID: "w1", Title: &title, Location: &empty}); err != nil {
		t.Fatal(err)
	}
	w := f.writes[len(f.writes)-1]
	if w.method != "PATCH" || w.ifMatch != "\"w1-0\"" || w.body["summary"] != "Besprechung neu" || w.body["location"] != nil || len(w.body) != 2 {
		t.Fatalf("patch %+v", w)
	}
	if _, has := w.body["location"]; !has {
		t.Fatal("an emptied location must be sent as null (removes it at Google)")
	}
	ev := f.find(a, "alice@example.com", "w1")
	if ev["summary"] != "Besprechung neu" || ev["location"] != nil || ev["description"] != "alt" {
		t.Fatalf("event at Google %v", ev)
	}

	// Timed -> all-day: the dateTime fields are nulled, the dates set.
	yes := true
	s, e := "2026-12-08", "2026-12-09"
	if err := h.UpdateEvent(ctx, pluginsdk.UpdateEventRequest{CalendarID: aliceCal, UID: "w1", Start: &s, End: &e, AllDay: &yes}); err != nil {
		t.Fatal(err)
	}
	st, _ := f.find(a, "alice@example.com", "w1")["start"].(map[string]any)
	if st["date"] != "2026-12-08" || st["dateTime"] != nil {
		t.Fatalf("start after the switch %v", st)
	}
	// ... and back to timed.
	no := false
	s, e = "2026-12-08T14:00:00+01:00", "2026-12-08T15:00:00+01:00"
	if err := h.UpdateEvent(ctx, pluginsdk.UpdateEventRequest{CalendarID: aliceCal, UID: "w1", Start: &s, End: &e, AllDay: &no}); err != nil {
		t.Fatal(err)
	}
	st, _ = f.find(a, "alice@example.com", "w1")["start"].(map[string]any)
	if st["dateTime"] != "2026-12-08T14:00:00+01:00" || st["date"] != nil {
		t.Fatalf("start after switching back %v", st)
	}

	n := len(f.writes)
	bad := "2026-12-07T10:00:00+01:00"
	for name, r := range map[string]pluginsdk.UpdateEventRequest{
		"empty title":        {CalendarID: aliceCal, UID: "w1", Title: &empty},
		"start alone":        {CalendarID: aliceCal, UID: "w1", Start: &s},
		"end before start":   {CalendarID: aliceCal, UID: "w1", Start: &s, End: &bad, AllDay: &no},
		"all-day with times": {CalendarID: aliceCal, UID: "w1", Start: &s, End: &e, AllDay: &yes},
	} {
		if err := h.UpdateEvent(ctx, r); pluginCode(err) != "invalid_args" {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(f.writes) != n {
		t.Fatal("invalid updates reached Google")
	}
	if err := h.UpdateEvent(ctx, pluginsdk.UpdateEventRequest{CalendarID: aliceCal, UID: "w1"}); err != nil || len(f.writes) != n {
		t.Fatalf("nothing to change: %v", err)
	}
}

func TestUpdateAndDeleteErrorBranches(t *testing.T) {
	f, a, h, out := writableAlice(t)
	ctx := context.Background()
	t1 := "x"
	upd := func(id string) error {
		return h.UpdateEvent(ctx, pluginsdk.UpdateEventRequest{CalendarID: aliceCal, UID: id, Title: &t1})
	}
	del := func(id string) error {
		return h.DeleteEvent(ctx, pluginsdk.DeleteEventRequest{CalendarID: aliceCal, UID: id})
	}

	// Not plain events: refused after the read, nothing is written.
	n := len(f.writes)
	for _, c := range []struct {
		id, want string
	}{{"rec_20261209", pluginsdk.CodeEventRecurring}, {"bday", pluginsdk.CodeEventReadOnly}, {"gone", pluginsdk.CodeEventNotFound}, {"missing", pluginsdk.CodeEventNotFound}} {
		if err := upd(c.id); pluginCode(err) != c.want {
			t.Errorf("update %s: %v, want %s", c.id, err, c.want)
		}
		if err := del(c.id); pluginCode(err) != c.want {
			t.Errorf("delete %s: %v, want %s", c.id, err, c.want)
		}
	}
	for _, w := range f.writes[n:] {
		if w.method == "PATCH" || w.method == "DELETE" {
			if w.path != "alice@example.com/missing" {
				t.Errorf("a refused event was written: %+v", w)
			}
		}
	}

	// A change at Google between our read and our write: 412 -> conflict, nothing lost.
	f.bumpOnGet = true
	if err := upd("w1"); pluginCode(err) != pluginsdk.CodeEventConflict {
		t.Fatalf("update with a concurrent change: %v", err)
	}
	if err := del("w1"); pluginCode(err) != pluginsdk.CodeEventConflict {
		t.Fatalf("delete with a concurrent change: %v", err)
	}
	if f.find(a, "alice@example.com", "w1") == nil || f.find(a, "alice@example.com", "w1")["summary"] != "Besprechung" {
		t.Fatal("a conflicting write changed the event")
	}
	f.bumpOnGet = false

	// A token that lacks the write scope although the plugin believes it has it: Google's 403.
	acc := a
	acc.scope = scopeCalendarRO
	if err := upd("w1"); pluginCode(err) != pluginsdk.CodeEventReadOnly {
		t.Fatalf("403 from Google: %v", err)
	}
	acc.scope = ""

	// An expired access token is refreshed once and the write goes through.
	f.reject401 = true
	if err := upd("w1"); err != nil {
		t.Fatalf("write after a 401: %v", err)
	}
	if f.find(a, "alice@example.com", "w1")["summary"] != "x" {
		t.Fatal("not written")
	}
	// Google down: a plain code, no body or token in the text.
	f.failList = 0
	if err := del("w1"); err != nil {
		t.Fatal(err)
	}
	if f.find(a, "alice@example.com", "w1") != nil {
		t.Fatal("event not deleted")
	}
	if err := del("w1"); pluginCode(err) != pluginsdk.CodeEventNotFound {
		t.Fatalf("delete twice: %v", err)
	}
	for _, err := range []error{upd("rec_20261209"), del("w1")} {
		if err != nil && (strings.Contains(err.Error(), "access-") || strings.Contains(err.Error(), "refresh-")) {
			t.Errorf("secret in %q", err)
		}
	}
	assertNoSecrets(t, out.allLogs())
}

func TestDeleteEvent(t *testing.T) {
	f, a, h, _ := writableAlice(t)
	if err := h.DeleteEvent(context.Background(), pluginsdk.DeleteEventRequest{CalendarID: aliceCal, UID: "w1"}); err != nil {
		t.Fatal(err)
	}
	w := f.writes[len(f.writes)-1]
	if w.method != "DELETE" || w.ifMatch != "\"w1-0\"" || w.path != "alice@example.com/w1" {
		t.Fatalf("delete request %+v", w)
	}
	if f.find(a, "alice@example.com", "w1") != nil {
		t.Fatal("still there")
	}
	if err := h.DeleteEvent(context.Background(), pluginsdk.DeleteEventRequest{CalendarID: aliceCal}); pluginCode(err) != pluginsdk.CodeEventNotFound {
		t.Fatalf("no uid: %v", err)
	}
}

func TestWriteErrorMapping(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"412":          {&statusError{code: 412}, pluginsdk.CodeEventConflict},
		"409":          {&statusError{code: 409}, pluginsdk.CodeEventConflict},
		"404":          {&statusError{code: 404}, pluginsdk.CodeEventNotFound},
		"410":          {&statusError{code: 410}, pluginsdk.CodeEventNotFound},
		"403":          {&statusError{code: 403}, pluginsdk.CodeEventReadOnly},
		"403 forbid":   {&statusError{code: 403, reason: "forbidden"}, pluginsdk.CodeEventReadOnly},
		"403 rate":     {&statusError{code: 403, reason: "rateLimitExceeded"}, "rate_limited"},
		"403 disabled": {&statusError{code: 403, reason: "accessNotConfigured"}, "api_disabled"},
		"429":          {&statusError{code: 429}, "rate_limited"},
		"500":          {&statusError{code: 500}, "unavailable"},
		"plugin error": {pluginsdk.Errorf(pluginsdk.CodeEventRecurring, "x"), pluginsdk.CodeEventRecurring},
	} {
		if got := pluginCode(writeError(c.err)); got != c.want {
			t.Errorf("%s: %s, want %s", name, got, c.want)
		}
	}
	if writeError(nil) != nil {
		t.Error("nil became an error")
	}
}

func mustTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}
