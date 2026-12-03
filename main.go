// Command plugin-googlecalendar brings Google Calendars into HomeSphere
// (provides: [calendar]) and lets one create, change and delete events there
// (accounts with write access, calendars where Google allows it). It shows per
// account whether the connection works (see plugin/plugin.yaml).
package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/Code-Sphere-Development/HomeSphere/sdk/go/pluginsdk"
)

// sink is what the handler reports to (the SDK client).
type sink interface {
	UpsertDevice(pluginsdk.Device) error
	RemoveDevice(extID string) error
	StateWithReason(extCapID string, avail pluginsdk.Availability, reason string, reported any) error
	ProviderChanged(kind string, ids ...string) error
	Logf(level, format string, args ...any)
}

type handler struct {
	mu       sync.Mutex
	out      sink
	ctx      context.Context
	locale   string // system language from Welcome ("" means German)
	cfg      config
	st       store
	accounts map[string]*account // by email
	sessions map[string]*authSession
	api      *gcal
	ep       endpoints
	hc       *http.Client

	// Seams (zero values select the real ones).
	pollEvery time.Duration // instead of poll_minutes
	manual    bool          // no polling loops: tests call poll themselves
	now       func() time.Time
}

var (
	_ pluginsdk.CalendarProvider = (*handler)(nil)
	_ pluginsdk.CalendarWriter   = (*handler)(nil)
)

func main() { pluginsdk.Run("googlecalendar", &handler{}) }

func (h *handler) clock() time.Time {
	if h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *handler) Start(ctx context.Context, c *pluginsdk.Client, raw json.RawMessage) error {
	h.mu.Lock()
	h.locale = c.Locale()
	if h.st.dir == "" {
		h.st = store{dir: os.Getenv(pluginsdk.EnvData)}
	}
	h.mu.Unlock()
	return h.start(ctx, c, raw)
}

// start returns at once: the accounts are polled in the background, so the
// plugin is Ready even while Google is unreachable.
func (h *handler) start(ctx context.Context, out sink, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		out.Logf("warn", "Google Calendar plugin: %v, using the defaults", err)
	}
	h.mu.Lock()
	h.out, h.ctx, h.cfg = out, ctx, cfg
	if h.ep == (endpoints{}) {
		h.ep = defaultEndpoints()
	}
	if h.hc == nil {
		h.hc = newHTTPClient()
	}
	h.api = &gcal{hc: h.hc, ep: h.ep}
	h.accounts = map[string]*account{}
	h.sessions = map[string]*authSession{}
	data, lerr := h.st.load()
	h.mu.Unlock()
	if lerr != nil {
		out.Logf("warn", "reading the accounts failed: %v", lerr)
		return nil
	}
	for _, a := range data.Accounts {
		h.addAccount(a)
	}
	return nil
}

// ConfigChanged applies a new poll interval: the loops restart.
func (h *handler) ConfigChanged(_ context.Context, raw json.RawMessage) error {
	cfg, err := parseConfig(raw)
	if err != nil {
		return err
	}
	h.mu.Lock()
	h.cfg = cfg
	accs := h.sortedAccountsLocked()
	h.mu.Unlock()
	for _, a := range accs {
		h.launch(a)
	}
	return nil
}

func (h *handler) sortedAccountsLocked() []*account {
	out := make([]*account, 0, len(h.accounts))
	for _, a := range h.accounts {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].email < out[j].email })
	return out
}

func (h *handler) sortedAccounts() []*account {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.sortedAccountsLocked()
}

func (h *handler) Command(_ context.Context, extCapID, _ string, _ map[string]any) error {
	return pluginsdk.Errorf("invalid_args", "capability %q takes no commands", extCapID)
}

func (h *handler) Snapshot(context.Context, string) ([]byte, string, error) {
	return nil, "", pluginsdk.Errorf("unsupported", "the Google Calendar plugin has no snapshots")
}
