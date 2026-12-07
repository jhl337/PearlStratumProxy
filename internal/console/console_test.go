package console

import (
	"bytes"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
)

func TestRedirectedMultilineEvent(t *testing.T) {
	var output bytes.Buffer
	l := log.New()
	l.SetOutput(&output)
	l.SetFormatter(Formatter{})
	e := l.WithFields(log.Fields{moduleKey: "上游", "peer": "A B"}).WithTime(time.Date(2026, 12, 2, 12, 34, 56, 78000000, time.UTC))
	e.Warn("读取失败\r\n第一行\n\x1b[31m第二行\r\n")
	want := "2026-12-02 12:34:56.078  WARN   [上游]  读取失败\n    | 第一行\n    | \\x1b[31m第二行  peer=\"A B\"\n"
	if got := output.String(); got != want {
		t.Fatalf("unexpected redirected log:\n%q", got)
	}
}
