package logger

import (
	"log/slog"
	"os"
	"strings"
)

// Init 按环境变量 TALKMESH_LOG_LEVEL 配置全局日志，main 启动时调一次。
func Init() {
	loglevel := os.Getenv("TALKMESH_LOG_LEVEL")
	levels := map[string]slog.Level{
		"debug": slog.LevelDebug,
		"info":  slog.LevelInfo,
		"warn":  slog.LevelWarn,
		"error": slog.LevelError,
	}

	level, ok := levels[loglevel]
	if !ok {
		level = slog.LevelInfo
	}

	format := os.Getenv("TALKMESH_LOG_FORMAT")

	var h slog.Handler

	if strings.ToLower(format) == "json" {
		h = slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
			Level: level,
		})
	} else {
		h = slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{
			Level: level,
		})
	}

	logger := slog.New(h)
	slog.SetDefault(logger)
}
