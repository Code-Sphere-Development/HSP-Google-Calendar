package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
)

const (
	pageSize     = 250
	maxPages     = 40   // pages per events or calendar list request
	maxOccurs    = 5000 // occurrences per calendar and request
	listFields   = "nextPageToken,items(id,summary,summaryOverride,backgroundColor,accessRole,primary,deleted,hidden)"
	eventsFields = "nextPageToken,items(id,iCalUID,status,summary,description,location,start,end,recurringEventId,eventType)"
)

// gcal is the Calendar API v3 client; it gets the access token per call.
type gcal struct {
	hc *http.Client
	ep endpoints
}

type calListEntry struct {
	ID              string `json:"id"`
	Summary         string `json:"summary"`
	SummaryOverride string `json:"summaryOverride"`
	BackgroundColor string `json:"backgroundColor"`
	AccessRole      string `json:"accessRole"`
	Primary         bool   `json:"primary"`
	Deleted         bool   `json:"deleted"`
	Hidden          bool   `json:"hidden"`
}

type eventTime struct {
	Date     string `json:"date"`
	DateTime string `json:"dateTime"`
	TimeZone string `json:"timeZone"`
}

type apiEvent struct {
	ID               string    `json:"id"`
	ICalUID          string    `json:"iCalUID"`
	Status           string    `json:"status"`
	Summary          string    `json:"summary"`
	Description      string    `json:"description"`
	Location         string    `json:"location"`
	Start            eventTime `json:"start"`
	End              eventTime `json:"end"`
	RecurringEventID string    `json:"recurringEventId"`
	EventType        string    `json:"eventType"`
}

var reasonOK = regexp.MustCompile(`^[A-Za-z]{1,40}$`)

// errUnauthorized: the access token was rejected (expired or revoked).
var errUnauthorized = &statusError{code: http.StatusUnauthorized}

func (g *gcal) get(ctx context.Context, token, path string, q url.Values, out any) error {
	return g.call(ctx, token, http.MethodGet, path, q, nil, "", out)
}

// call sends one request to the Calendar API. body (nil: none) is sent as
// JSON, ifMatch (empty: none) as If-Match; out (nil: the answer is ignored,
// as for a DELETE's empty one) receives the JSON answer. A status that is
// not 2xx is a *statusError.
func (g *gcal) call(ctx context.Context, token, method, path string, q url.Values, body any, ifMatch string, out any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	u := g.ep.API + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if ifMatch != "" {
		req.Header.Set("If-Match", ifMatch)
	}
	resp, code, err := doJSON(g.hc, req)
	if err != nil {
		return err
	}
	return g.answer(resp, code, out)
}

// answer turns a status and body into an error or the decoded result.
func (g *gcal) answer(body []byte, code int, out any) error {
	if code < 200 || code > 299 {
		se := &statusError{code: code}
		var e struct {
			Error struct {
				Errors []struct {
					Reason string `json:"reason"`
				} `json:"errors"`
			} `json:"error"`
		}
		if json.Unmarshal(body, &e) == nil && len(e.Error.Errors) > 0 && reasonOK.MatchString(e.Error.Errors[0].Reason) {
			se.reason = e.Error.Errors[0].Reason
		}
		return se
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return errInvalidReply
	}
	return nil
}

// writeFields are the event fields an update looks at before it writes.
const writeFields = "id,etag,status,eventType,recurringEventId,recurrence,start,end"

// eventState is the current state of an event, as far as a write needs it.
type eventState struct {
	ID               string    `json:"id"`
	ETag             string    `json:"etag"`
	Status           string    `json:"status"`
	EventType        string    `json:"eventType"`
	RecurringEventID string    `json:"recurringEventId"`
	Recurrence       []string  `json:"recurrence"`
	Start            eventTime `json:"start"`
	End              eventTime `json:"end"`
}

func eventPath(calendarID, eventID string) string {
	return "/calendars/" + url.PathEscape(calendarID) + "/events/" + url.PathEscape(eventID)
}

// event reads the state of one event.
func (g *gcal) event(ctx context.Context, token, calendarID, eventID string) (eventState, error) {
	var ev eventState
	err := g.get(ctx, token, eventPath(calendarID, eventID), url.Values{"fields": {writeFields}}, &ev)
	return ev, err
}

// insert creates an event and returns its ID. Guests are not notified.
func (g *gcal) insert(ctx context.Context, token, calendarID string, body map[string]any) (string, error) {
	var res struct {
		ID string `json:"id"`
	}
	err := g.call(ctx, token, http.MethodPost, "/calendars/"+url.PathEscape(calendarID)+"/events",
		url.Values{"sendUpdates": {"none"}, "fields": {"id"}}, body, "", &res)
	if err == nil && res.ID == "" {
		err = errInvalidReply
	}
	return res.ID, err
}

// patch changes the given fields of an event if its etag is still etag
// (If-Match; a changed event answers 412).
func (g *gcal) patch(ctx context.Context, token, calendarID, eventID, etag string, body map[string]any) error {
	return g.call(ctx, token, http.MethodPatch, eventPath(calendarID, eventID),
		url.Values{"sendUpdates": {"none"}, "fields": {"id"}}, body, etag, nil)
}

// remove deletes an event if its etag is still etag.
func (g *gcal) remove(ctx context.Context, token, calendarID, eventID, etag string) error {
	return g.call(ctx, token, http.MethodDelete, eventPath(calendarID, eventID), url.Values{"sendUpdates": {"none"}}, nil, etag, nil)
}

// calendars lists the calendars of the account (all pages).
func (g *gcal) calendars(ctx context.Context, token string) ([]calListEntry, error) {
	var all []calListEntry
	page := ""
	for i := 0; i < maxPages; i++ {
		q := url.Values{"maxResults": {strconv.Itoa(pageSize)}, "fields": {listFields}, "minAccessRole": {"freeBusyReader"}}
		if page != "" {
			q.Set("pageToken", page)
		}
		var res struct {
			NextPageToken string         `json:"nextPageToken"`
			Items         []calListEntry `json:"items"`
		}
		if err := g.get(ctx, token, "/users/me/calendarList", q, &res); err != nil {
			return nil, err
		}
		all = append(all, res.Items...)
		if res.NextPageToken == "" {
			return all, nil
		}
		page = res.NextPageToken
	}
	return all, nil
}

// events returns the single events (recurrences resolved by Google) of a
// calendar overlapping [timeMin, timeMax), all pages; truncated is true if a limit stopped it.
func (g *gcal) events(ctx context.Context, token, calendarID, timeMin, timeMax string) (items []apiEvent, truncated bool, err error) {
	page := ""
	for i := 0; i < maxPages; i++ {
		q := url.Values{
			"singleEvents": {"true"}, "orderBy": {"startTime"}, "showDeleted": {"false"},
			"timeMin": {timeMin}, "timeMax": {timeMax}, "maxResults": {strconv.Itoa(pageSize)}, "fields": {eventsFields},
		}
		if page != "" {
			q.Set("pageToken", page)
		}
		var res struct {
			NextPageToken string     `json:"nextPageToken"`
			Items         []apiEvent `json:"items"`
		}
		if err := g.get(ctx, token, "/calendars/"+url.PathEscape(calendarID)+"/events", q, &res); err != nil {
			return nil, false, err
		}
		items = append(items, res.Items...)
		if len(items) >= maxOccurs {
			return items[:maxOccurs], res.NextPageToken != "" || len(items) > maxOccurs, nil
		}
		if res.NextPageToken == "" {
			return items, false, nil
		}
		page = res.NextPageToken
	}
	return items, true, nil
}
