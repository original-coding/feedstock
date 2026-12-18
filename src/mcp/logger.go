package mcp

import (
	"io"
	"log/slog"
)

// Logger 把结构化日志写到 stderr。只允许记录契约 4.6 列出的字段：时间、级别、
// 事件名、transport、tool、request_id、错误码、HTTP 状态/耗时、字节数、file_id、
// project_id、connector_id。调用点不得传入 PAT、ticket、请求体、路径、q、purpose 等。
type Logger struct {
	l *slog.Logger
}

func newLogger(w io.Writer) *Logger {
	if w == nil {
		w = io.Discard
	}
	return &Logger{l: slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo}))}
}

func (l *Logger) info(event string, attrs ...any) {
	if l == nil || l.l == nil {
		return
	}
	l.l.Info(event, attrs...)
}

func (l *Logger) warn(event string, attrs ...any) {
	if l == nil || l.l == nil {
		return
	}
	l.l.Warn(event, attrs...)
}

func (l *Logger) error(event string, attrs ...any) {
	if l == nil || l.l == nil {
		return
	}
	l.l.Error(event, attrs...)
}
