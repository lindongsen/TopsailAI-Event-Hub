package unit

import (
	"os"
	"path/filepath"
	"testing"

	"event_hub/src/utils"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLoggerWritesToStdout proves the default logger accepts every level without
// panicking, so a log call can never take the service down.
func TestLoggerWritesToStdout(t *testing.T) {
	utils.ResetGlobalLoggerForTest()
	t.Cleanup(utils.ResetGlobalLoggerForTest)

	require.NoError(t, utils.InitGlobalLogger(utils.LogConfig{
		Level: "debug", Output: "stdout", MaxSizeMB: 100, MaxBackups: 10, MaxAgeDays: 30,
	}))

	utils.Debug("debug message", map[string]any{"k": "v"})
	utils.Info("info message", map[string]any{"k": "v"})
	utils.Warn("warn message", nil)
	utils.Error("error message", map[string]any{"error": "boom"})
	assert.NotNil(t, utils.Logger())
	assert.NoError(t, utils.Sync())
}

// TestLoggerWritesToRotatingFile proves file output creates the log file, so the
// rotation configuration is actually wired rather than silently ignored.
func TestLoggerWritesToRotatingFile(t *testing.T) {
	utils.ResetGlobalLoggerForTest()
	t.Cleanup(utils.ResetGlobalLoggerForTest)

	logPath := filepath.Join(t.TempDir(), "event_hub.log")
	require.NoError(t, utils.InitGlobalLogger(utils.LogConfig{
		Level: "info", Output: "file", FilePath: logPath,
		MaxSizeMB: 1, MaxBackups: 2, MaxAgeDays: 1,
	}))

	utils.Info("written to file", map[string]any{"marker": "file-output"})
	require.NoError(t, utils.Sync())

	content, err := os.ReadFile(logPath)
	require.NoError(t, err, "the log file must exist after a write")
	assert.Contains(t, string(content), "written to file")
}

// TestLoggerRejectsInvalidLevel proves a bad level fails loudly at startup instead
// of silently falling back to a level the operator did not ask for.
func TestLoggerRejectsInvalidLevel(t *testing.T) {
	utils.ResetGlobalLoggerForTest()
	t.Cleanup(utils.ResetGlobalLoggerForTest)

	err := utils.InitGlobalLogger(utils.LogConfig{
		Level: "not-a-level", Output: "stdout", MaxSizeMB: 100, MaxBackups: 10, MaxAgeDays: 30,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "invalid log level")
}

// TestLoggerInitializesOnce proves repeated initialization is idempotent, so a
// second caller cannot replace the process-wide logger mid-flight.
func TestLoggerInitializesOnce(t *testing.T) {
	utils.ResetGlobalLoggerForTest()
	t.Cleanup(utils.ResetGlobalLoggerForTest)

	require.NoError(t, utils.InitGlobalLogger(utils.LogConfig{
		Level: "info", Output: "stdout", MaxSizeMB: 100, MaxBackups: 10, MaxAgeDays: 30,
	}))
	first := utils.Logger()

	require.NoError(t, utils.InitGlobalLogger(utils.LogConfig{
		Level: "debug", Output: "stdout", MaxSizeMB: 100, MaxBackups: 10, MaxAgeDays: 30,
	}))
	assert.Same(t, first, utils.Logger(), "the logger must be initialized exactly once")
}

// TestLoggerLazilyInitializes proves a log call before explicit initialization
// still works, so an early failure can be reported.
func TestLoggerLazilyInitializes(t *testing.T) {
	utils.ResetGlobalLoggerForTest()
	t.Cleanup(utils.ResetGlobalLoggerForTest)

	assert.NotNil(t, utils.Logger())
	utils.Info("lazy init", nil)
}
