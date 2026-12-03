package main

import "testing"

func TestMapTimes(t *testing.T) {
	cases := []struct {
		name       string
		ev         apiEvent
		start, end string
		allDay, ok bool
	}{
		{"timed", apiEvent{Start: eventTime{DateTime: "2026-12-03T10:00:00+01:00"}, End: eventTime{DateTime: "2026-12-03T11:00:00+01:00"}},
			"2026-12-03T10:00:00+01:00", "2026-12-03T11:00:00+01:00", false, true},
		{"utc", apiEvent{Start: eventTime{DateTime: "2026-12-03T10:00:00Z"}, End: eventTime{DateTime: "2026-12-03T11:00:00Z"}},
			"2026-12-03T10:00:00Z", "2026-12-03T11:00:00Z", false, true},
		{"all day", apiEvent{Start: eventTime{Date: "2026-12-24"}, End: eventTime{Date: "2026-12-27"}}, "2026-12-24", "2026-12-27", true, true},
		{"all day no end", apiEvent{Start: eventTime{Date: "2026-12-31"}}, "2026-12-31", "2027-01-01", true, true},
		{"all day bad end", apiEvent{Start: eventTime{Date: "2026-12-31"}, End: eventTime{Date: "2026-12-30"}}, "2026-12-31", "2027-01-01", true, true},
		{"wall clock with zone", apiEvent{Start: eventTime{DateTime: "2026-12-03T10:00:00", TimeZone: "Europe/Berlin"}, End: eventTime{DateTime: "2026-12-03T11:00:00"}},
			"2026-12-03T10:00:00+01:00", "2026-12-03T11:00:00+01:00", false, true},
		{"wall clock without zone", apiEvent{Start: eventTime{DateTime: "2026-12-03T10:00:00"}}, "", "", false, false},
		{"bad date", apiEvent{Start: eventTime{Date: "nonsense"}}, "", "", false, false},
		{"no start", apiEvent{}, "", "", false, false},
		{"no end", apiEvent{Start: eventTime{DateTime: "2026-12-03T10:00:00Z"}}, "2026-12-03T10:00:00Z", "2026-12-03T10:00:00Z", false, true},
	}
	for _, c := range cases {
		s, e, ad, ok := mapTimes(c.ev)
		if s != c.start || e != c.end || ad != c.allDay || ok != c.ok {
			t.Errorf("%s: %q %q %v %v", c.name, s, e, ad, ok)
		}
	}
}

func TestMapEventsTitles(t *testing.T) {
	ev := func(id, typ, title string) apiEvent {
		return apiEvent{ID: id, EventType: typ, Summary: title, Start: eventTime{Date: "2026-12-24"}}
	}
	out := mapEvents("en", []apiEvent{ev("1", "", ""), ev("2", "birthday", ""), ev("3", "focusTime", "  "), ev("4", "", " Lunch "), ev("1", "", "dup")})
	if len(out) != 4 {
		t.Fatalf("%+v", out)
	}
	want := []string{"(Untitled)", "Birthday", "Busy", "Lunch"}
	for i, w := range want {
		if out[i].Title != w {
			t.Errorf("%d: %q want %q", i, out[i].Title, w)
		}
	}
}

func TestCalendarInfos(t *testing.T) {
	entries := []calListEntry{
		{ID: "a@x", Summary: "A", SummaryOverride: "Mein A", BackgroundColor: "#AABBCC", AccessRole: "owner", Primary: true},
		{ID: "b", Summary: "B", BackgroundColor: "red", AccessRole: "reader"},
		{ID: "c", Summary: "C", Deleted: true, AccessRole: "owner"},
		{ID: "d", Summary: "D", Hidden: true, AccessRole: "owner"},
		{ID: "e", AccessRole: "reader"},
	}
	got := calendarInfos("u@x", entries, false, false)
	if len(got) != 3 || got[0].Name != "Mein A" || got[0].Color != "#aabbcc" || got[1].Color != "" || got[2].Name != "e" {
		t.Errorf("%+v", got)
	}
	for _, g := range got {
		if g.Writable {
			t.Errorf("%s writable without the write scope", g.Name)
		}
	}
	// With the write scope only writer and owner calendars are writable.
	entries = append(entries, calListEntry{ID: "w", Summary: "W", AccessRole: "writer"}, calListEntry{ID: "f", Summary: "F", AccessRole: "freeBusyReader"})
	w := map[string]bool{}
	for _, g := range calendarInfos("u@x", entries, true, true) {
		w[g.ID] = g.Writable
	}
	if !w["u@x|a@x"] || !w["u@x|w"] || w["u@x|b"] || w["u@x|e"] || w["u@x|f"] {
		t.Errorf("writable by calendar: %v", w)
	}
	if e, id, ok := splitCalendarKey(got[0].ID); !ok || e != "u@x" || id != "a@x" {
		t.Errorf("%s %s %v", e, id, ok)
	}
	for _, bad := range []string{"", "x", "|y", "x|"} {
		if _, _, ok := splitCalendarKey(bad); ok {
			t.Errorf("%q accepted", bad)
		}
	}
}
