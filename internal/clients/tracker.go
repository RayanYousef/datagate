package clients

import (
	"net/http"
	"sort"
	"sync"
	"time"
)

// Session is one MCP session seen on the HTTP endpoint.
type Session struct {
	ID            string    `json:"id"`
	Key           string    `json:"key"`
	ClientName    string    `json:"clientName"`
	ClientVersion string    `json:"clientVersion"`
	RemoteAddr    string    `json:"remoteAddr"`
	UserAgent     string    `json:"userAgent"`
	Started       time.Time `json:"started"`
	LastSeen      time.Time `json:"lastSeen"`
	Requests      int       `json:"requests"`
	Ended         bool      `json:"ended"`
}

// Rejected is a request that used a key not in the store.
type Rejected struct {
	Key        string    `json:"key"`
	RemoteAddr string    `json:"remoteAddr"`
	UserAgent  string    `json:"userAgent"`
	FirstSeen  time.Time `json:"firstSeen"`
	LastSeen   time.Time `json:"lastSeen"`
	Count      int       `json:"count"`
}

// Limits keep the tracker small even if someone sends many requests.
const (
	maxSessions = 500
	maxRejected = 100
	forgetAfter = 24 * time.Hour
)

// Tracker remembers live sessions and rejected keys, in memory only.
type Tracker struct {
	mu       sync.Mutex
	sessions map[string]*Session
	rejected map[string]*Rejected
	now      func() time.Time
}

func NewTracker() *Tracker {
	return &Tracker{sessions: map[string]*Session{}, rejected: map[string]*Rejected{}, now: time.Now}
}

// Touch records a request from session id using key.
func (t *Tracker) Touch(id, key string, r *http.Request) {
	if id == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	s := t.sessions[id]
	if s == nil || s.Key != key {
		// A session ID seen with another key is tracked separately: the
		// key, not the session ID, is what grants access.
		if s != nil {
			id = id + " (" + shortKey(key) + ")"
			s = t.sessions[id]
		}
		if s == nil {
			s = &Session{ID: id, Key: key, Started: now}
			t.sessions[id] = s
		}
	}
	s.LastSeen = now
	s.Requests++
	s.Ended = false
	if r != nil {
		s.RemoteAddr = clientAddr(r)
		s.UserAgent = truncate(r.UserAgent(), 200)
	}
	t.pruneLocked()
}

// SetClientInfo records the name and version a client sent at start-up.
func (t *Tracker) SetClientInfo(id, key, name, version string) {
	if id == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	s := t.sessions[id]
	if s == nil {
		now := t.now()
		s = &Session{ID: id, Key: key, Started: now, LastSeen: now}
		t.sessions[id] = s
	}
	s.ClientName = truncate(name, 100)
	s.ClientVersion = truncate(version, 50)
	t.pruneLocked()
}

// End marks a session as closed by the client.
func (t *Tracker) End(id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if s := t.sessions[id]; s != nil {
		s.Ended = true
		s.LastSeen = t.now()
	}
}

// Reject records a request with an unknown key.
func (t *Tracker) Reject(key string, r *http.Request) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	x := t.rejected[key]
	if x == nil {
		if len(t.rejected) >= maxRejected {
			t.dropOldestRejectedLocked()
		}
		x = &Rejected{Key: key, FirstSeen: now}
		t.rejected[key] = x
	}
	x.LastSeen = now
	x.Count++
	if r != nil {
		x.RemoteAddr = clientAddr(r)
		x.UserAgent = truncate(r.UserAgent(), 200)
	}
}

// ForgetRejected removes a key from the rejected list (after it was added).
func (t *Tracker) ForgetRejected(key string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.rejected, key)
}

// Snapshot returns copies of the sessions (newest activity first) and the
// rejected keys (newest first).
func (t *Tracker) Snapshot() ([]Session, []Rejected) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked()
	ss := make([]Session, 0, len(t.sessions))
	for _, s := range t.sessions {
		ss = append(ss, *s)
	}
	sort.Slice(ss, func(i, j int) bool { return ss[i].LastSeen.After(ss[j].LastSeen) })
	rr := make([]Rejected, 0, len(t.rejected))
	for _, r := range t.rejected {
		rr = append(rr, *r)
	}
	sort.Slice(rr, func(i, j int) bool { return rr[i].LastSeen.After(rr[j].LastSeen) })
	return ss, rr
}

func (t *Tracker) pruneLocked() {
	cutoff := t.now().Add(-forgetAfter)
	for id, s := range t.sessions {
		if s.LastSeen.Before(cutoff) {
			delete(t.sessions, id)
		}
	}
	for len(t.sessions) > maxSessions {
		var oldest string
		for id, s := range t.sessions {
			if oldest == "" || s.LastSeen.Before(t.sessions[oldest].LastSeen) {
				oldest = id
			}
		}
		delete(t.sessions, oldest)
	}
}

func (t *Tracker) dropOldestRejectedLocked() {
	var oldest string
	for k, r := range t.rejected {
		if oldest == "" || r.LastSeen.Before(t.rejected[oldest].LastSeen) {
			oldest = k
		}
	}
	delete(t.rejected, oldest)
}

// clientAddr is the caller's address. Behind a tunnel this is the tunnel's
// local end; X-Forwarded-For is not trusted because anyone can send it.
func clientAddr(r *http.Request) string { return r.RemoteAddr }

func shortKey(k string) string {
	if len(k) > 6 {
		return k[:6] + "…"
	}
	return k
}

func truncate(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}
