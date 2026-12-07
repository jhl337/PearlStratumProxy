// Package console formats proxy events consistently on a terminal and in redirected logs.
package console

import (
	"bytes"
	"fmt"
	"sort"
	"strings"

	log "github.com/sirupsen/logrus"
)

const moduleKey = "module"

var (
	System   = log.WithField(moduleKey, "系统")
	Config   = log.WithField(moduleKey, "配置")
	Listener = log.WithField(moduleKey, "监听")
	Admin    = log.WithField(moduleKey, "面板")
	Session  = log.WithField(moduleKey, "会话")
	Upstream = log.WithField(moduleKey, "上游")
	Share    = log.WithField(moduleKey, "份额")
)

type Formatter struct{}

// Indent continuation lines (notably panic stacks) under the event that owns them.
var continuation = strings.NewReplacer("\r\n", "\n    | ", "\n", "\n    | ", "\r", `\r`, "\x1b", `\x1b`)

func (Formatter) Format(e *log.Entry) ([]byte, error) {
	b := e.Buffer
	if b == nil {
		b = &bytes.Buffer{}
	}
	module, _ := e.Data[moduleKey].(string)
	if module == "" {
		module = "系统"
	}
	level := strings.ToUpper(e.Level.String())
	if e.Level == log.WarnLevel {
		level = "WARN"
	}
	fmt.Fprintf(b, "%s  %-5s  [%s]  ", e.Time.Format("2006-01-02 15:04:05.000"), level, module)
	_, _ = continuation.WriteString(b, strings.TrimRight(e.Message, "\r\n"))
	var keys []string
	for k := range e.Data {
		if k != moduleKey {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(b, "  %s=%q", k, fmt.Sprint(e.Data[k]))
	}
	b.WriteByte('\n')
	return b.Bytes(), nil
}
