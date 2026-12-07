package connection

import (
	"runtime/debug"
	"stratumproxy/internal/console"
)

func PanicHandler() {
	err := recover()

	if err != nil {
		console.Session.Errorf("会话异常退出：%v\n%s", err, debug.Stack())
	}
}
