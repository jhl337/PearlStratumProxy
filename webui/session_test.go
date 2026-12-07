package webui

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestTokenLifetime(t *testing.T) {
	s := newSessions()
	now := time.Unix(0, 0)
	s.now = func() time.Time { return now }
	login := func(ttl int) *http.Request {
		token, err := s.issue(ttl)
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("GET", "/dashboard", nil)
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
		return r
	}
	permanent, minute := login(0), login(1)
	now = now.Add(time.Minute - time.Nanosecond)
	if _, _, ok := s.lookup(minute); !ok {
		t.Fatal("expired early")
	}
	now = now.Add(time.Nanosecond)
	if _, _, ok := s.lookup(minute); ok {
		t.Fatal("valid at deadline")
	}
	now = now.Add(100 * 365 * 24 * time.Hour)
	if _, _, ok := s.lookup(permanent); !ok {
		t.Fatal("default session unexpectedly expired")
	}
	if _, _, ok := newSessions().lookup(permanent); ok {
		t.Fatal("session survived restart")
	}
}
