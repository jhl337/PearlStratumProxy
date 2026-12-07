package connection

import (
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"stratumproxy/config"
)

// Drive the HTTP preface over an in-memory pipe. No listener or miner is used.
func camouflageReply(t *testing.T, cfg config.CamouflageSettings, request string) string {
	t.Helper()
	server, client := net.Pipe()
	served := make(chan struct{})
	go func() { applyCamouflage(server, cfg); close(served) }()
	go func() { _, _ = client.Write([]byte(request)) }()
	_ = client.SetReadDeadline(time.Now().Add(3 * time.Second))
	b, err := io.ReadAll(client)
	server.Close()
	client.Close()
	<-served
	if err != nil {
		t.Fatalf("read reply: %v", err)
	}
	return string(b)
}

func splitReply(t *testing.T, reply string) (head, body string) {
	t.Helper()
	h, b, ok := strings.Cut(reply, "\r\n\r\n")
	if !ok {
		t.Fatalf("reply has no header terminator: %q", reply)
	}
	// Keep the terminator of the last header line so every field ends in CRLF.
	return h + "\r\n", b
}

func requireDate(t *testing.T, head string) {
	t.Helper()
	for _, line := range strings.Split(head, "\r\n") {
		if strings.HasPrefix(line, "Date: ") {
			if _, err := http.ParseTime(strings.TrimPrefix(line, "Date: ")); err != nil {
				t.Fatalf("Date is not an HTTP date: %q", line)
			}
			return
		}
	}
	t.Fatalf("no Date field in %q", head)
}

func TestCamouflageLooksLikeAnOriginServer(t *testing.T) {
	on := config.CamouflageSettings{Enable: true}
	head, body := splitReply(t, camouflageReply(t, on, "GET / HTTP/1.1\r\nHost: example.com\r\n\r\n"))
	if !strings.HasPrefix(head, "HTTP/1.1 200 OK\r\n") {
		t.Fatal(head)
	}
	for _, field := range []string{"Server: nginx\r\n", "Content-Type: text/html; charset=utf-8\r\n", "Connection: close\r\n", "Content-Length: " + fmt.Sprint(len(defaultCamouflageBody)) + "\r\n"} {
		if !strings.Contains(head, field) {
			t.Fatalf("missing %q in %q", field, head)
		}
	}
	requireDate(t, head)
	if body != defaultCamouflageBody || strings.Contains(body, "It works!") {
		t.Fatalf("unexpected default page: %q", body)
	}

	// HEAD advertises the same length and sends no body.
	hh, hb := splitReply(t, camouflageReply(t, on, "HEAD / HTTP/1.1\r\nHost: example.com\r\n\r\n"))
	if !strings.HasPrefix(hh, "HTTP/1.1 200 OK\r\n") || !strings.Contains(hh, "Content-Length: "+fmt.Sprint(len(defaultCamouflageBody))+"\r\n") || hb != "" {
		t.Fatalf("HEAD must carry headers only: %q body=%q", hh, hb)
	}
	requireDate(t, hh)

	// A configured page is served verbatim.
	custom := config.CamouflageSettings{Enable: true, Body: "<h1>hello</h1>"}
	ch, cb := splitReply(t, camouflageReply(t, custom, "GET /some/path HTTP/1.1\r\n\r\n"))
	if cb != custom.Body || !strings.Contains(ch, "Content-Length: "+fmt.Sprint(len(custom.Body))+"\r\n") {
		t.Fatalf("custom page: %q %q", ch, cb)
	}

	// Methods a static site does not serve are refused like any origin server would.
	ph, pb := splitReply(t, camouflageReply(t, on, "POST / HTTP/1.1\r\nHost: a\r\nContent-Length: 0\r\n\r\n"))
	if !strings.HasPrefix(ph, "HTTP/1.1 405 Method Not Allowed\r\n") || !strings.Contains(ph, "Allow: GET, HEAD\r\n") || !strings.Contains(ph, "Server: nginx\r\n") || pb != methodNotAllowedBody {
		t.Fatalf("POST: %q %q", ph, pb)
	}
	requireDate(t, ph)

	// Redirect mode answers before any page is considered, with no body.
	away := config.CamouflageSettings{Enable: true, Redirect: "https://example.com/"}
	rh, rb := splitReply(t, camouflageReply(t, away, "GET / HTTP/1.1\r\n\r\n"))
	if !strings.HasPrefix(rh, "HTTP/1.1 302 Found\r\n") || !strings.Contains(rh, "Location: https://example.com/\r\n") || !strings.Contains(rh, "Content-Length: 0\r\n") || rb != "" {
		t.Fatalf("redirect: %q %q", rh, rb)
	}
	requireDate(t, rh)
}
