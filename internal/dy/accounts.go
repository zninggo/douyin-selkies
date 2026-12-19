package dy

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
)

// Account is a Douyin login the app keeps beside others (#167). Its page
// data, the cookies and the ticket guard's keys in localStorage, lives in
// the WebView session named Session, apart from every other account's: a
// write signed with another login's keys ends the session (write.go).
// Session "" is the default session, where the one login from before there
// were accounts lives, so that login stays where it was.
type Account struct {
	Session string `json:"session"`
	UID     string `json:"uid"`     // the numeric ID
	SecUID  string `json:"sec_uid"` // User.ID
	Name    string `json:"name"`
	Avatar  string `json:"avatar"`
}

// Accounts are the logins kept, in the order they came, and the session in
// use. Current may name a session not in List: one a login is being added
// in, or the default session before its login is known.
type Accounts struct {
	Current string    `json:"current"`
	List    []Account `json:"accounts"`
}

// Remember keeps u as the account of the current session, and forgets any
// other session holding the same account, which a login added again leaves:
// their sessions, returned, are the caller's to clear.
func (s *Accounts) Remember(u User) (dropped []string) {
	if u.ID == "" {
		return nil
	}
	acc := Account{Session: s.Current, UID: u.UID, SecUID: u.ID, Name: u.Name, Avatar: u.Avatar}
	s.List = slices.DeleteFunc(s.List, func(o Account) bool {
		if o.Session != acc.Session && o.SecUID == acc.SecUID {
			dropped = append(dropped, o.Session)
			return true
		}
		return false
	})
	if i := s.index(acc.Session); i >= 0 {
		s.List[i] = acc
	} else {
		s.List = append(s.List, acc)
	}
	return dropped
}

// Remove forgets the account of session. Removing the current one, next is
// the account to go on with, the first one left, if ok; with none left the
// current session stays, logged out.
func (s *Accounts) Remove(session string) (next string, ok bool) {
	s.List = slices.DeleteFunc(s.List, func(o Account) bool { return o.Session == session })
	if session != s.Current || len(s.List) == 0 {
		return "", false
	}
	return s.List[0].Session, true
}

// Saved tells whether session holds a kept account.
func (s Accounts) Saved(session string) bool { return s.index(session) >= 0 }

func (s Accounts) index(session string) int {
	return slices.IndexFunc(s.List, func(o Account) bool { return o.Session == session })
}

// NewSession names a session no account uses, for a login to add.
func (s Accounts) NewSession() string {
	for {
		b := make([]byte, 8)
		rand.Read(b)
		name := "douyin-account-" + hex.EncodeToString(b)
		if name != s.Current && !s.Saved(name) {
			return name
		}
	}
}

// valid drops what a damaged or hand-edited file may hold: accounts with no
// ID and a session twice. A Current that holds no account goes back to the
// first one: a login being added when the app quit was not finished.
func (s Accounts) valid() Accounts {
	var out Accounts
	for _, acc := range s.List {
		if acc.SecUID != "" && !out.Saved(acc.Session) {
			out.List = append(out.List, acc)
		}
	}
	out.Current = s.Current
	if !out.Saved(out.Current) && len(out.List) > 0 {
		out.Current = out.List[0].Session
	}
	return out
}

func (c *Client) accountsFilePath() (string, error) {
	dir := c.configDir
	if dir == "" {
		var err error
		if dir, err = defaultConfigDir(); err != nil {
			return "", err
		}
	}
	return filepath.Join(dir, "accounts.json"), nil
}

// Accounts reads the accounts kept. With none kept, as before accounts
// existed, or a file that does not read, the default session is the
// current one: its login, if any, becomes the first account once known.
func (c *Client) Accounts() Accounts {
	file, err := c.accountsFilePath()
	if err != nil {
		return Accounts{}
	}
	var s Accounts
	if b, err := os.ReadFile(file); err != nil || json.Unmarshal(b, &s) != nil {
		return Accounts{}
	}
	return s.valid()
}

// SaveAccounts keeps s for the next run.
func (c *Client) SaveAccounts(s Accounts) error {
	file, err := c.accountsFilePath()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(s)
	return writePrivate(file, b)
}

// UseLogin makes cs, another account's cookies, the client's login, or
// none: the ticket guard material is the account before's, and goes until
// RefreshGuard reads the new one's from its page. It waits for a write
// through the page in progress, which is the account before's.
func (c *Client) UseLogin(cs []Cookie) error {
	writeGate.lock(true)
	defer writeGate.unlock()
	if !LoggedIn(cs) {
		return c.Logout()
	}
	if p, err := c.guardFilePath(); err == nil {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return c.SaveCookies(cs)
}
