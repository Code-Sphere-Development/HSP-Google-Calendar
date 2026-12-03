package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const accountsFile = "accounts.json"

// storedAccount is a signed-in Google account. The refresh token lives here
// (plugin data directory, mode 0600) and nowhere else; it is never part of an
// action result, a log line, an error or a state.
//
// The OAuth client (the "Desktop app" client the user created) is kept per
// account: adding an account with another client never replaces the client
// of an existing one.
type storedAccount struct {
	Email        string `json:"email"` // lower case; the stable ID of the account
	RefreshToken string `json:"refresh_token"`
	ClientID     string `json:"client_id"`
	ClientSecret string `json:"client_secret"`
	// Scope is what Google granted (space separated); empty for accounts of
	// version 0.1.x, which hold only the read-only scope.
	Scope string `json:"scope,omitempty"`
	// Flow is how the account logged in: flowWeb ("Web application" client)
	// or flowLoopback ("Desktop app" client; also the value of old accounts).
	// A later "Schreibzugriff erteilen" uses the same way, as the client type
	// decides which redirect addresses Google accepts.
	Flow string `json:"flow,omitempty"`
}

// writable says whether the granted scope allows writing events.
func (a storedAccount) writable() bool { return canWrite(a.Scope) }

func (a storedAccount) client() oauthClient {
	return oauthClient{ID: a.ClientID, Secret: a.ClientSecret}
}

// storeData is the content of accounts.json. ClientID/ClientSecret at the top
// level are only read from files of version 0.1.0 (one client for all
// accounts): load copies them to the accounts, save never writes them.
type storeData struct {
	Version      int             `json:"version"`
	ClientID     string          `json:"client_id,omitempty"`
	ClientSecret string          `json:"client_secret,omitempty"`
	Accounts     []storedAccount `json:"accounts"`
}

// store keeps the data in dir; an empty dir means no storage.
type store struct{ dir string }

// load reads the data; a missing file is empty. Errors never contain file
// contents (they hold secrets). Accounts are sorted by email.
func (s store) load() (storeData, error) {
	if s.dir == "" {
		return storeData{}, nil
	}
	raw, err := os.ReadFile(filepath.Join(s.dir, accountsFile))
	if errors.Is(err, os.ErrNotExist) {
		return storeData{}, nil
	}
	if err != nil {
		return storeData{}, err
	}
	var d storeData
	if err := json.Unmarshal(raw, &d); err != nil {
		return storeData{}, fmt.Errorf("%s is not valid JSON", accountsFile)
	}
	for i := range d.Accounts {
		a := &d.Accounts[i]
		if a.ClientID == "" && a.ClientSecret == "" { // file of version 0.1.0
			a.ClientID, a.ClientSecret = d.ClientID, d.ClientSecret
		}
		if a.Email == "" || a.Email != strings.ToLower(a.Email) || a.RefreshToken == "" || a.ClientID == "" || a.ClientSecret == "" {
			return storeData{}, fmt.Errorf("%s: an account entry is invalid", accountsFile)
		}
		if a.Flow != flowWeb { // accounts of version 0.1.x logged in with the loopback flow
			a.Flow = flowLoopback
		}
	}
	d.ClientID, d.ClientSecret = "", ""
	sort.Slice(d.Accounts, func(i, j int) bool { return d.Accounts[i].Email < d.Accounts[j].Email })
	return d, nil
}

// save writes the data atomically with mode 0600.
func (s store) save(d storeData) error {
	if s.dir == "" {
		return errors.New("the plugin has no data directory")
	}
	d.Version = 2
	d.ClientID, d.ClientSecret = "", ""
	if d.Accounts == nil {
		d.Accounts = []storedAccount{}
	}
	raw, err := json.Marshal(d)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, accountsFile+".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // no-op after the rename
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(s.dir, accountsFile))
}
