// Package qqlog 是 botgo 的静默 logger：丢弃 Debug，避免 access_token / secret 落到日志。
package qqlog

import (
	"fmt"
	stdlog "log"
	"strings"
	"sync"

	"github.com/tencent-connect/botgo/log"
)

// Logger 只保留警告/错误；可选在出现 READY 时回调。
type Logger struct {
	once    sync.Once
	onReady func()
}

var _ log.Logger = (*Logger)(nil)

// New 创建静默 logger；onReady 可为 nil。
func New(onReady func()) *Logger { return &Logger{onReady: onReady} }

func (l *Logger) Debug(...interface{})          {}
func (l *Logger) Debugf(string, ...interface{}) {}

func (l *Logger) Info(v ...interface{}) {
	l.maybeReady(fmt.Sprint(v...))
}

func (l *Logger) Infof(format string, v ...interface{}) {
	l.maybeReady(fmt.Sprintf(format, v...))
}

func (l *Logger) Warn(v ...interface{}) { stdlog.Println(append([]interface{}{"[qq warn]"}, v...)...) }
func (l *Logger) Error(v ...interface{}) {
	stdlog.Println(append([]interface{}{"[qq error]"}, v...)...)
}

func (l *Logger) Warnf(format string, v ...interface{}) {
	stdlog.Printf("[qq warn] "+format, v...)
}

func (l *Logger) Errorf(format string, v ...interface{}) {
	stdlog.Printf("[qq error] "+format, v...)
}

func (l *Logger) Sync() error { return nil }

func (l *Logger) maybeReady(text string) {
	if l.onReady == nil {
		return
	}
	if strings.Contains(text, "READY") {
		l.once.Do(l.onReady)
	}
}
