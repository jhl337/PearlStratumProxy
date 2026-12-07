package connection

// 下游 HTTP 前置：对先发 HTTP 请求的连接回一个普通网页响应，Stratum 会话不受影响。
// 目的是让主动探测看到与普通网站一致的行为，而不是 JSON 错误帧。

import (
	"bufio"
	"bytes"
	"fmt"
	"net"
	"net/http"
	"time"

	"stratumproxy/config"
)

// Ordinary placeholder markup. Nothing in it names the software.
const defaultCamouflageBody = `<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<meta name="viewport" content="width=device-width, initial-scale=1">
<title>Welcome</title>
<style>
body{margin:0;font:16px/1.6 system-ui,-apple-system,"Segoe UI",sans-serif;color:#1f2933;background:#fff}
main{max-width:680px;margin:0 auto;padding:72px 24px}
h1{font-size:28px;line-height:1.3;margin:0 0 12px}
p{margin:0 0 14px;color:#52606d}
footer{margin-top:48px;font-size:13px;color:#7b8794}
</style>
</head>
<body>
<main>
<h1>Welcome</h1>
<p>The site is currently being updated. Please check back later.</p>
<p>If you have questions, contact the site administrator.</p>
<footer>All rights reserved.</footer>
</main>
</body>
</html>`

const methodNotAllowedBody = "<!DOCTYPE html><html><head><title>405 Not Allowed</title></head><body><h1>405 Not Allowed</h1></body></html>"

func httpProbe(head []byte) bool {
	for _, verb := range []string{"GET ", "POST ", "HEAD ", "OPTIONS ", "PUT ", "DELETE ", "TRACE ", "CONNECT ", "PATCH "} {
		if bytes.HasPrefix(head, []byte(verb)) {
			return true
		}
	}
	return false
}

// requestMethod reads the verb of the request line; anything unparseable counts as GET.
func requestMethod(line []byte) string {
	if i := bytes.IndexByte(line, ' '); i > 0 {
		return string(line[:i])
	}
	return "GET"
}

type peekedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (p *peekedConn) Read(b []byte) (int, error) { return p.reader.Read(b) }

// applyCamouflage 在进入 Stratum 解析前判断连接性质。
// HTTP 探测直接应答并关闭；否则把带缓冲的连接交回会话循环。
func applyCamouflage(c net.Conn, cfg config.CamouflageSettings) (net.Conn, bool) {
	if !cfg.Enable {
		return c, false
	}
	reader := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	head, err := reader.Peek(8)
	if err != nil {
		_ = c.Close()
		return c, true
	}
	_ = c.SetReadDeadline(time.Time{})
	if httpProbe(head) {
		serveCamouflage(c, reader, cfg)
		return c, true
	}
	return &peekedConn{Conn: c, reader: reader}, false
}

// serveCamouflage answers like an ordinary origin server: a status line with
// the usual Server and Date fields, no body for HEAD, and 405 for methods a
// static site does not serve. The request head is consumed, never parsed.
func serveCamouflage(c net.Conn, reader *bufio.Reader, cfg config.CamouflageSettings) {
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	_ = c.SetWriteDeadline(time.Now().Add(3 * time.Second))
	var requestLine []byte
	for total := 0; ; {
		line, err := reader.ReadSlice('\n')
		total += len(line)
		if requestLine == nil {
			requestLine = line
		}
		if err != nil || total > 16*1024 {
			return
		}
		if bytes.Equal(line, []byte("\r\n")) || bytes.Equal(line, []byte("\n")) {
			break
		}
	}
	method := requestMethod(requestLine)
	status, extra, body := "200 OK", "", cfg.Body
	switch {
	case method != "GET" && method != "HEAD":
		status, body = "405 Method Not Allowed", methodNotAllowedBody
		extra = "Allow: GET, HEAD\r\n"
	case cfg.Redirect != "":
		status, body = "302 Found", ""
		extra = "Location: " + cfg.Redirect + "\r\n"
	case body == "":
		body = defaultCamouflageBody
	}
	head := fmt.Sprintf("HTTP/1.1 %s\r\nServer: nginx\r\nDate: %s\r\n%sContent-Type: text/html; charset=utf-8\r\nContent-Length: %d\r\nConnection: close\r\n\r\n",
		status, time.Now().UTC().Format(http.TimeFormat), extra, len(body))
	if method == "HEAD" {
		body = ""
	}
	_, _ = c.Write(append([]byte(head), body...))
}
