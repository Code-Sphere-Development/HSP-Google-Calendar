package main

import (
	"encoding/json"
	"errors"
	"time"
)

const (
	defaultPollMinutes = 5
	minPollMinutes     = 1
	maxPollMinutes     = 60
)

// config is the plugin configuration (plugin/schema.json), defaults applied.
type config struct{ PollMinutes int }

func (c config) pollEvery() time.Duration { return time.Duration(c.PollMinutes) * time.Minute }

// parseConfig validates the configuration. The accounts themselves are not
// part of it: they are added in the UI and live in the data directory.
func parseConfig(raw json.RawMessage) (config, error) {
	c := config{PollMinutes: defaultPollMinutes}
	var in struct {
		PollMinutes *int `json:"poll_minutes"`
	}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &in); err != nil {
			return c, errors.New("configuration is not a JSON object of the expected shape")
		}
	}
	if in.PollMinutes != nil {
		if *in.PollMinutes < minPollMinutes || *in.PollMinutes > maxPollMinutes {
			return c, errors.New("poll_minutes must be between 1 and 60")
		}
		c.PollMinutes = *in.PollMinutes
	}
	return c, nil
}
