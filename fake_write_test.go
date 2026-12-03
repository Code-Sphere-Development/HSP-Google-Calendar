package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// writeAPI serves the event write endpoints of the fake (insert, get one,
// patch, delete) for the calendars of account a; it reports whether it
// answered. f.mu is held.
//
// Rules like Google's: a write needs the write scope (else 403
// insufficientPermissions) and the role writer or owner on the calendar (else
// 403 forbidden); PATCH and DELETE with If-Match fail with 412 if the etag is
// not the event's current one; patching with null removes a field.
func (f *fakeGoogle) writeAPI(w http.ResponseWriter, r *http.Request, a *fakeAccount) bool {
	rest := strings.TrimPrefix(r.URL.EscapedPath(), "/calendar/calendars/")
	calEsc, tail, found := strings.Cut(rest, "/events")
	if !found || (r.Method == http.MethodGet && tail == "") {
		return false
	}
	calID := unescape(calEsc)
	evID := ""
	if tail != "" {
		evID, _ = url.PathUnescape(strings.TrimPrefix(tail, "/"))
	}
	var body map[string]any
	if r.Body != nil && r.Method != http.MethodGet && r.Method != http.MethodDelete {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}
	if r.Method != http.MethodGet {
		f.writes = append(f.writes, fakeWrite{method: r.Method, path: calID + "/" + evID, ifMatch: r.Header.Get("If-Match"),
			query: r.URL.RawQuery, body: body})
		if !canWrite(a.grantedScope()) {
			writeJSON(w, 403, map[string]any{"error": map[string]any{"code": 403, "errors": []any{map[string]any{"reason": "insufficientPermissions"}}}})
			return true
		}
		for _, c := range a.calendars {
			if c["id"] == calID && c["accessRole"] != "owner" && c["accessRole"] != "writer" {
				writeJSON(w, 403, map[string]any{"error": map[string]any{"code": 403, "errors": []any{map[string]any{"reason": "forbidden"}}}})
				return true
			}
		}
	}
	events := a.events[calID]
	idx := -1
	for i, e := range events {
		if e["id"] == evID {
			idx = i
		}
	}
	notFound := func() bool {
		writeJSON(w, 404, map[string]any{"error": map[string]any{"code": 404, "errors": []any{map[string]any{"reason": "notFound"}}}})
		return true
	}
	switch {
	case r.Method == http.MethodPost && evID == "":
		f.etagSeq++
		id := fmt.Sprintf("new%d", f.etagSeq)
		ev := map[string]any{"id": id, "status": "confirmed", "etag": fmt.Sprintf("\"e%d\"", f.etagSeq)}
		for k, v := range body {
			ev[k] = v
		}
		if a.events == nil {
			a.events = map[string][]map[string]any{}
		}
		a.events[calID] = append(a.events[calID], ev)
		writeJSON(w, 200, map[string]any{"id": id})
	case idx < 0:
		return notFound()
	case r.Method == http.MethodGet:
		ev := events[idx]
		out := map[string]any{}
		for k, v := range ev {
			out[k] = v
		}
		if f.bumpOnGet { // somebody else edits right after our read
			f.etagSeq++
			ev["etag"] = fmt.Sprintf("\"e%d\"", f.etagSeq)
		}
		writeJSON(w, 200, out)
	case r.Method == http.MethodPatch:
		ev := events[idx]
		if m := r.Header.Get("If-Match"); m != "" && m != ev["etag"] {
			writeJSON(w, 412, map[string]any{"error": map[string]any{"code": 412, "errors": []any{map[string]any{"reason": "conditionNotMet"}}}})
			return true
		}
		for k, v := range body {
			switch nested := v.(type) {
			case nil:
				delete(ev, k)
			case map[string]any:
				cur, _ := ev[k].(map[string]any)
				if cur == nil {
					cur = map[string]any{}
				}
				for nk, nv := range nested {
					if nv == nil {
						delete(cur, nk)
					} else {
						cur[nk] = nv
					}
				}
				ev[k] = cur
			default:
				ev[k] = v
			}
		}
		f.etagSeq++
		ev["etag"] = fmt.Sprintf("\"e%d\"", f.etagSeq)
		writeJSON(w, 200, map[string]any{"id": evID})
	case r.Method == http.MethodDelete:
		if m := r.Header.Get("If-Match"); m != "" && m != events[idx]["etag"] {
			writeJSON(w, 412, map[string]any{"error": map[string]any{"code": 412, "errors": []any{map[string]any{"reason": "conditionNotMet"}}}})
			return true
		}
		a.events[calID] = append(events[:idx:idx], events[idx+1:]...)
		w.WriteHeader(204)
	default:
		writeJSON(w, 405, map[string]any{})
	}
	return true
}
