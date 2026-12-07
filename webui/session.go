package webui

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/kataras/iris/v12/context"
)

const sessionCookie = "stratum_admin"

type sessionEntry struct{ issued, expires time.Time }
type adminSessions struct {
	mu      sync.Mutex
	entries map[[32]byte]sessionEntry
	now     func() time.Time
	checks  chan struct{}
}

func newSessions() *adminSessions {
	return &adminSessions{entries: make(map[[32]byte]sessionEntry), now: time.Now, checks: make(chan struct{}, 2)}
}

// Called with mu held. Each process starts with an empty table, even with TTL=0.
func (s *adminSessions) lookup(r *http.Request) ([32]byte, sessionEntry, bool) {
	c, err := r.Cookie(sessionCookie)
	if err != nil || len(c.Value) != 43 {
		return [32]byte{}, sessionEntry{}, false
	}
	k := sha256.Sum256([]byte(c.Value))
	v, ok := s.entries[k]
	if ok && !v.expires.IsZero() && !s.now().Before(v.expires) {
		delete(s.entries, k)
		ok = false
	}
	return k, v, ok
}

func (s *adminSessions) issue(ttl int) (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:])
	now := s.now()
	v := sessionEntry{issued: now}
	if ttl > 0 {
		v.expires = now.Add(time.Duration(ttl) * time.Minute)
	}
	var oldest [32]byte
	var first time.Time
	for k, e := range s.entries {
		if !e.expires.IsZero() && !now.Before(e.expires) {
			delete(s.entries, k)
			continue
		}
		if first.IsZero() || e.issued.Before(first) {
			oldest = k
			first = e.issued
		}
	}
	if len(s.entries) >= 1024 {
		delete(s.entries, oldest)
	}
	s.entries[sha256.Sum256([]byte(token))] = v
	return token, nil
}

func cookie(ctx *context.Context, token string, maxAge int) {
	http.SetCookie(ctx.ResponseWriter(), &http.Cookie{Name: sessionCookie, Value: token, Path: "/", HttpOnly: true, Secure: ctx.Request().TLS != nil, SameSite: http.SameSiteStrictMode, MaxAge: maxAge})
}

func guardOrigin(ctx *context.Context) {
	r := ctx.Request()
	ctx.Header("Cache-Control", "no-store")
	if r.Method == http.MethodPost {
		origin := r.Header.Get("Origin")
		site := r.Header.Get("Sec-Fetch-Site")
		u, err := url.Parse(origin)
		if (site != "" && site != "same-origin" && site != "none") || (origin != "" && (err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Host, r.Host))) {
			ctx.StopWithStatus(http.StatusForbidden)
			return
		}
	}
	ctx.Next()
}

func (s *adminSessions) authed(ctx *context.Context) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, _, ok := s.lookup(ctx.Request())
	return ok
}

func (s *adminSessions) require(ctx *context.Context) {
	s.mu.Lock()
	_, entry, ok := s.lookup(ctx.Request())
	s.mu.Unlock()
	if !ok {
		if strings.HasPrefix(ctx.Path(), "/api/") {
			ctx.StopWithStatus(http.StatusUnauthorized)
		} else {
			ctx.Redirect("/login", http.StatusSeeOther)
		}
		return
	}
	ctx.Values().Set("admin-expires", entry.expires)
	ctx.Next()
}
