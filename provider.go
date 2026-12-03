package main

import (
	"context"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// Calendars lists the calendars of all accounts. A failing account keeps its
// last known calendars (so one broken account does not make the others'
// calendars vanish); only if nothing at all can be answered the error is returned.
func (h *handler) Calendars(ctx context.Context) ([]pluginsdk.CalendarInfo, error) {
	accs := h.sortedAccounts()
	out := []pluginsdk.CalendarInfo{}
	var firstErr error
	answered := len(accs) == 0
	for _, a := range accs {
		entries, _, err := h.lists(ctx, a)
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			a.mu.Lock()
			entries = a.cals
			have := a.haveCal
			a.mu.Unlock()
			if !have {
				continue
			}
		}
		answered = true
		a.mu.Lock()
		writable := canWrite(a.scope)
		a.mu.Unlock()
		out = append(out, calendarInfos(a.email, entries, len(accs) > 1, writable)...)
	}
	if !answered {
		return nil, providerError(firstErr)
	}
	return out, nil
}

// Occurrences asks Google every time: the core reconciles its mirror
// against the truth.
func (h *handler) Occurrences(ctx context.Context, calendarID string, start, end time.Time) ([]pluginsdk.Occurrence, error) {
	email, calID, ok := splitCalendarKey(calendarID)
	if !ok {
		return nil, pluginsdk.Errorf("not_found", "unknown calendar")
	}
	h.mu.Lock()
	a := h.accounts[email]
	locale := h.locale
	h.mu.Unlock()
	if a == nil {
		return nil, pluginsdk.Errorf("not_found", "unknown account")
	}
	var events []apiEvent
	var truncated bool
	err := h.call(ctx, a, func(tok string) error {
		var e error
		events, truncated, e = h.api.events(ctx, tok, calID, start.UTC().Format(time.RFC3339), end.UTC().Format(time.RFC3339))
		return e
	})
	if err != nil {
		return nil, providerError(err)
	}
	if truncated {
		h.mu.Lock()
		out := h.out
		h.mu.Unlock()
		out.Logf("warn", "calendar of %s has more events than the plugin reports at once; the later ones are left out", email)
	}
	return mapEvents(locale, events), nil
}
