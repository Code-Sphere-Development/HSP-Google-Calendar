package main

import (
	"context"
	"encoding/json"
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
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.ep.API+path+"?"+q.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")
	body, code, err := doJSON(g.hc, req)
	if err != nil {
		return err
	}
	if code != http.StatusOK {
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
	if err := json.Unmarshal(body, out); err != nil {
		return errInvalidReply
	}
	return nil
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
