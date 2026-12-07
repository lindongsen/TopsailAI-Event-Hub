package utils

import (
	"errors"
	"fmt"
	"io"
	"os"
	"sync"
	"syscall"

	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"gopkg.in/natefinch/lumberjack.v2"
)

// LogConfig configures the process-wide logger.
type LogConfig struct {
	Level      string
	Output     string // stdout or file
	FilePath   string
	MaxSizeMB  int
	MaxBackups int
	MaxAgeDays int
}

var (
	globalLogger *zap.Logger
	loggerOnce   sync.Once
	loggerErr    error
)

// InitGlobalLogger initializes the package-level logger exactly once.
func InitGlobalLogger(cfg LogConfig) error {
	loggerOnce.Do(func() {
		globalLogger, loggerErr = buildLogger(cfg)
	})
	return loggerErr
}

// ResetGlobalLoggerForTest resets the logger singleton so tests can re-initialize it.
// It must only be called from test code.
func ResetGlobalLoggerForTest() {
	loggerOnce = sync.Once{}
	globalLogger = nil
	loggerErr = nil
}

// buildLogger constructs a zap logger from the provided configuration.
func buildLogger(cfg LogConfig) (*zap.Logger, error) {
	level, err := zapcore.ParseLevel(cfg.Level)
	if err != nil {
		return nil, fmt.Errorf("invalid log level %q: %w", cfg.Level, err)
	}

	encoderCfg := zapcore.EncoderConfig{
		TimeKey:        "ts",
		LevelKey:       "level",
		NameKey:        "logger",
		CallerKey:      "caller",
		FunctionKey:    zapcore.OmitKey,
		MessageKey:     "msg",
		StacktraceKey:  "stacktrace",
		LineEnding:     zapcore.DefaultLineEnding,
		EncodeLevel:    zapcore.LowercaseLevelEncoder,
		EncodeTime:     zapcore.ISO8601TimeEncoder,
		EncodeDuration: zapcore.SecondsDurationEncoder,
		EncodeCaller:   zapcore.ShortCallerEncoder,
	}

	var out io.Writer
	if cfg.Output == "file" {
		out = &lumberjack.Logger{
			Filename:   cfg.FilePath,
			MaxSize:    cfg.MaxSizeMB,
			MaxBackups: cfg.MaxBackups,
			MaxAge:     cfg.MaxAgeDays,
			Compress:   true,
		}
	} else {
		out = os.Stdout
	}

	core := zapcore.NewCore(zapcore.NewJSONEncoder(encoderCfg), zapcore.AddSync(out), level)
	return zap.New(core, zap.AddCaller(), zap.AddStacktrace(zapcore.ErrorLevel)), nil
}

// Logger returns the global logger, initializing a default one when needed.
func Logger() *zap.Logger {
	if globalLogger == nil {
		_ = InitGlobalLogger(LogConfig{Level: "info", Output: "stdout", MaxSizeMB: 100, MaxBackups: 10, MaxAgeDays: 30})
	}
	return globalLogger
}

// Info logs an informational message with optional structured fields.
func Info(msg string, fields map[string]any) {
	Logger().Info(msg, mapToFields(fields)...)
}

// Warn logs a warning message with optional structured fields.
func Warn(msg string, fields map[string]any) {
	Logger().Warn(msg, mapToFields(fields)...)
}

// Error logs an error message with optional structured fields.
func Error(msg string, fields map[string]any) {
	Logger().Error(msg, mapToFields(fields)...)
}

// Debug logs a debug message with optional structured fields.
func Debug(msg string, fields map[string]any) {
	Logger().Debug(msg, mapToFields(fields)...)
}

// Sync flushes buffered log entries.
//
// A sync on a terminal or pipe returns EINVAL on Linux, which is not a logging
// failure: the bytes were already written. Treating it as an error would make
// every shutdown report a false problem, so that specific case is ignored while
// a real file sync error is still returned.
func Sync() error {
	if globalLogger == nil {
		return nil
	}
	if err := globalLogger.Sync(); err != nil && !errors.Is(err, syscall.EINVAL) {
		return err
	}
	return nil
}

func mapToFields(m map[string]any) []zap.Field {
	if len(m) == 0 {
		return nil
	}
	fields := make([]zap.Field, 0, len(m))
	for k, v := range m {
		fields = append(fields, zap.Any(k, v))
	}
	return fields
}
