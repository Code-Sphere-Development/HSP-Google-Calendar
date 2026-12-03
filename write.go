package main

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// Event writes (pluginsdk.CalendarWriter): the core checks the user's rights
// and the texts, this file carries the write out at Google. Only one-off
// events of default type in calendars where Google gives the account the role
// writer or owner are written; a recurring event, a birthday or an out-of-office
// entry is refused (codes recurring / read_only), as is everything while the
// account holds only the read-only scope ("Schreibzugriff erteilen").
//
// An update or delete reads the event first and sends If-Match with the etag
// it got: a change made at Google between that read and the write is
// refused by Google (412) and reported as conflict. A change made between
// the core's last sync and the click cannot be told apart, the core's copy
// has no etag; the write then simply replaces the fields the user edited.

// writeTarget finds the account and the Google calendar of a calendar ID of
// the core and checks that both may be written.
func (h *handler) writeTarget(ctx context.Context, key string) (*account, string, error) {
	email, calID, ok := splitCalendarKey(key)
	if !ok {
		return nil, "", pluginsdk.Errorf(pluginsdk.CodeEventNotFound, "unknown calendar")
	}
	h.mu.Lock()
	a := h.accounts[email]
	h.mu.Unlock()
	if a == nil {
		return nil, "", pluginsdk.Errorf(pluginsdk.CodeEventNotFound, "unknown account")
	}
	a.mu.Lock()
	writable, entries, have := canWrite(a.scope), a.cals, a.haveCal
	a.mu.Unlock()
	if !writable {
		return nil, "", pluginsdk.Errorf(pluginsdk.CodeEventReadOnly, "the account has no write access")
	}
	if !have {
		var err error
		if entries, _, err = h.lists(ctx, a); err != nil {
			return nil, "", providerError(err)
		}
	}
	for _, e := range entries {
		if e.ID == calID {
			if !roleWrites(e.AccessRole) {
				return nil, "", pluginsdk.Errorf(pluginsdk.CodeEventReadOnly, "the calendar is read-only for this account")
			}
			return a, calID, nil
		}
	}
	return nil, "", pluginsdk.Errorf(pluginsdk.CodeEventNotFound, "unknown calendar")
}

// writeError maps a failed write to the codes the core knows.
func writeError(err error) error {
	var se *statusError
	var pe *pluginsdk.Error
	if errors.As(err, &pe) {
		return err
	}
	if errors.As(err, &se) {
		switch {
		case se.code == http.StatusPreconditionFailed || se.code == http.StatusConflict:
			return pluginsdk.Errorf(pluginsdk.CodeEventConflict, "the event was changed at Google")
		case se.code == http.StatusNotFound || se.code == http.StatusGone:
			return pluginsdk.Errorf(pluginsdk.CodeEventNotFound, "the event does not exist (any more)")
		case se.code == http.StatusForbidden && se.reason != "accessNotConfigured" && !strings.Contains(strings.ToLower(se.reason), "ratelimit") &&
			se.reason != "quotaExceeded":
			return pluginsdk.Errorf(pluginsdk.CodeEventReadOnly, "Google does not allow this change")
		}
	}
	return providerError(err)
}

// parseDay reads a date "2006-01-02".
func parseDay(v string) (time.Time, bool) {
	t, err := time.Parse(time.DateOnly, v)
	return t, err == nil
}

// timeBody builds the start and end objects of an event. For a patch
// (clearOther) the field of the other kind is set to null, so an event
// switching between all-day and timed does not keep the old one.
func timeBody(allDay bool, start, end string, clearOther bool) (s, e map[string]any, ok bool) {
	if allDay {
		sd, ok1 := parseDay(start)
		ed, ok2 := parseDay(end)
		if !ok1 || !ok2 || !ed.After(sd) {
			return nil, nil, false
		}
		s, e = map[string]any{"date": start}, map[string]any{"date": end}
		if clearOther {
			s["dateTime"], e["dateTime"] = nil, nil
		}
		return s, e, true
	}
	st, err1 := time.Parse(time.RFC3339, start)
	en, err2 := time.Parse(time.RFC3339, end)
	if err1 != nil || err2 != nil || !en.After(st) {
		return nil, nil, false
	}
	// RFC 3339 with its offset: Google reads it as that instant.
	s, e = map[string]any{"dateTime": start}, map[string]any{"dateTime": end}
	if clearOther {
		s["date"], e["date"] = nil, nil
	}
	return s, e, true
}

// CreateEvent creates a one-off event.
func (h *handler) CreateEvent(ctx context.Context, req pluginsdk.CreateEventRequest) (pluginsdk.CreatedEvent, error) {
	a, calID, err := h.writeTarget(ctx, req.CalendarID)
	if err != nil {
		return pluginsdk.CreatedEvent{}, err
	}
	title := strings.TrimSpace(req.Title)
	s, e, ok := timeBody(req.AllDay, req.Start, req.End, false)
	if title == "" || !ok {
		return pluginsdk.CreatedEvent{}, pluginsdk.Errorf("invalid_args", "title or times are not valid")
	}
	body := map[string]any{"summary": title, "start": s, "end": e}
	if req.Description != "" {
		body["description"] = req.Description
	}
	if req.Location != "" {
		body["location"] = req.Location
	}
	var id string
	err = h.call(ctx, a, func(tok string) error {
		var err error
		id, err = h.api.insert(ctx, tok, calID, body)
		return err
	})
	if err != nil {
		return pluginsdk.CreatedEvent{}, writeError(err)
	}
	return pluginsdk.CreatedEvent{UID: id}, nil
}

// checkWritable refuses events that are not plain one-off events.
func checkWritable(ev eventState) error {
	switch {
	case ev.Status == "cancelled":
		return pluginsdk.Errorf(pluginsdk.CodeEventNotFound, "the event was deleted")
	case ev.RecurringEventID != "" || len(ev.Recurrence) > 0:
		return pluginsdk.Errorf(pluginsdk.CodeEventRecurring, "recurring events cannot be changed")
	case ev.EventType != "" && ev.EventType != "default":
		return pluginsdk.Errorf(pluginsdk.CodeEventReadOnly, "events of this type cannot be changed")
	}
	return nil
}

// UpdateEvent changes the fields that are set.
func (h *handler) UpdateEvent(ctx context.Context, req pluginsdk.UpdateEventRequest) error {
	a, calID, err := h.writeTarget(ctx, req.CalendarID)
	if err != nil {
		return err
	}
	if req.UID == "" {
		return pluginsdk.Errorf(pluginsdk.CodeEventNotFound, "no event")
	}
	body := map[string]any{}
	if req.Title != nil {
		t := strings.TrimSpace(*req.Title)
		if t == "" {
			return pluginsdk.Errorf("invalid_args", "the title is empty")
		}
		body["summary"] = t
	}
	for key, v := range map[string]*string{"description": req.Description, "location": req.Location} {
		if v == nil {
			continue
		}
		if *v == "" {
			body[key] = nil // null removes the field
		} else {
			body[key] = *v
		}
	}
	if req.Start != nil || req.End != nil || req.AllDay != nil {
		if req.Start == nil || req.End == nil || req.AllDay == nil {
			return pluginsdk.Errorf("invalid_args", "start, end and all_day belong together")
		}
		s, e, ok := timeBody(*req.AllDay, *req.Start, *req.End, true)
		if !ok {
			return pluginsdk.Errorf("invalid_args", "the times are not valid")
		}
		body["start"], body["end"] = s, e
	}
	if len(body) == 0 {
		return nil
	}
	err = h.call(ctx, a, func(tok string) error {
		ev, err := h.api.event(ctx, tok, calID, req.UID)
		if err != nil {
			return err
		}
		if err := checkWritable(ev); err != nil {
			return err
		}
		return h.api.patch(ctx, tok, calID, req.UID, ev.ETag, body)
	})
	return writeError(err)
}

// DeleteEvent deletes an event.
func (h *handler) DeleteEvent(ctx context.Context, req pluginsdk.DeleteEventRequest) error {
	a, calID, err := h.writeTarget(ctx, req.CalendarID)
	if err != nil {
		return err
	}
	if req.UID == "" {
		return pluginsdk.Errorf(pluginsdk.CodeEventNotFound, "no event")
	}
	err = h.call(ctx, a, func(tok string) error {
		ev, err := h.api.event(ctx, tok, calID, req.UID)
		if err != nil {
			return err
		}
		if err := checkWritable(ev); err != nil {
			return err
		}
		return h.api.remove(ctx, tok, calID, req.UID, ev.ETag)
	})
	return writeError(err)
}
