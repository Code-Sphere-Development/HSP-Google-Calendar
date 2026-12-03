package main

import (
	"regexp"
	"strings"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

var (
	colorRe  = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	wallRe   = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}$`)
	accessOK = map[string]bool{"reader": true, "writer": true, "owner": true, "freeBusyReader": true}
)

// calendarKey is the calendar ID the core sees: the account and Google's
// calendar ID (several accounts may share a calendar).
func calendarKey(email, calID string) string { return email + "|" + calID }

// splitCalendarKey is the inverse; ok is false for a malformed ID.
func splitCalendarKey(key string) (email, calID string, ok bool) {
	email, calID, ok = strings.Cut(key, "|")
	return email, calID, ok && email != "" && calID != ""
}

// calendarInfos maps the calendar list of an account. With several accounts
// the name gets the account in parentheses. Sorted as Google returns them
// (the core sorts by name); deleted and hidden calendars are skipped. A
// calendar is Writable if the account holds the write scope and Google lets it
// write there (accessRole writer or owner).
func calendarInfos(email string, entries []calListEntry, multiAccount, accountWritable bool) []pluginsdk.CalendarInfo {
	out := []pluginsdk.CalendarInfo{}
	for _, e := range entries {
		if e.Deleted || e.Hidden || e.ID == "" || !accessOK[e.AccessRole] && e.AccessRole != "" {
			continue
		}
		name := e.SummaryOverride
		if name == "" {
			name = e.Summary
		}
		if name == "" {
			name = e.ID
		}
		if multiAccount {
			name += " (" + email + ")"
		}
		color := ""
		if colorRe.MatchString(e.BackgroundColor) {
			color = strings.ToLower(e.BackgroundColor)
		}
		out = append(out, pluginsdk.CalendarInfo{ID: calendarKey(email, e.ID), Name: name, Color: color,
			Writable: accountWritable && roleWrites(e.AccessRole)})
	}
	return out
}

// roleWrites reports whether the accessRole of a calendar allows writing events.
func roleWrites(role string) bool { return role == "writer" || role == "owner" }

// mapEvents turns events into occurrences; cancelled events and events with
// an unreadable time are skipped.
func mapEvents(locale string, events []apiEvent) []pluginsdk.Occurrence {
	out := []pluginsdk.Occurrence{}
	seen := map[string]bool{}
	for _, e := range events {
		if e.Status == "cancelled" || e.ID == "" || seen[e.ID] {
			continue
		}
		start, end, allDay, ok := mapTimes(e)
		if !ok {
			continue
		}
		seen[e.ID] = true
		title := strings.TrimSpace(e.Summary)
		if title == "" {
			switch e.EventType {
			case "birthday":
				title = text(locale, "birthday")
			case "focusTime", "outOfOffice", "workingLocation":
				title = text(locale, "busy")
			default:
				title = text(locale, "untitled")
			}
		}
		// The UID is Google's event ID: the core addresses the event with it
		// when it writes (update_event, delete_event).
		out = append(out, pluginsdk.Occurrence{Key: e.ID, UID: e.ID, Title: title, Description: e.Description,
			Location: e.Location, Start: start, End: end, AllDay: allDay, Recurring: e.RecurringEventID != ""})
	}
	return out
}

// mapTimes returns start and end in the SDK's formats: dates for all-day
// events (end exclusive, as Google gives it), RFC 3339 instants otherwise.
func mapTimes(e apiEvent) (start, end string, allDay, ok bool) {
	if e.Start.Date != "" {
		s, err := time.Parse(time.DateOnly, e.Start.Date)
		if err != nil {
			return "", "", false, false
		}
		end := e.End.Date
		if t, err := time.Parse(time.DateOnly, end); err != nil || !t.After(s) {
			end = s.AddDate(0, 0, 1).Format(time.DateOnly)
		}
		return e.Start.Date, end, true, true
	}
	s, ok1 := instant(e.Start, "")
	if !ok1 {
		return "", "", false, false
	}
	en, ok2 := instant(e.End, e.Start.TimeZone)
	if !ok2 {
		en = s // zero length
	}
	return s, en, false, true
}

// instant normalises an event time: RFC 3339 as is; a wall-clock time
// without offset is read in the event's time zone.
func instant(t eventTime, fallbackZone string) (string, bool) {
	if t.DateTime == "" {
		return "", false
	}
	if _, err := time.Parse(time.RFC3339, t.DateTime); err == nil {
		return t.DateTime, true
	}
	if wallRe.MatchString(t.DateTime) {
		zone := t.TimeZone
		if zone == "" {
			zone = fallbackZone
		}
		loc, err := time.LoadLocation(zone)
		if zone == "" || err != nil {
			return "", false
		}
		w, err := time.ParseInLocation("2006-01-02T15:04:05", t.DateTime, loc)
		if err != nil {
			return "", false
		}
		return w.Format(time.RFC3339), true
	}
	return "", false
}
