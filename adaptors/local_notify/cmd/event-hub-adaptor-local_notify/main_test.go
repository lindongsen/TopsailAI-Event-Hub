// Tests for the log destination confinement in the local notification adaptor.
//
// The confinement is a security boundary, not a convenience: a channel that could
// name a path would let any caller with channel-create permission append chosen
// text to any file the service process can write. These tests assert that the
// directory comes from the deployment and the channel may only choose a file name
// inside it.
package main

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"eventhub/adaptorprotocol/protocol"
)

// newSettings returns a settings value writing into a temporary directory.
func newSettings(t *testing.T) *settings {
	t.Helper()
	return &settings{logDir: t.TempDir()}
}

// channelWith returns a channel whose log notifier writes to the given name.
func channelWith(name string) protocol.ChannelRef {
	config := map[string]string{ConfigKeyNotifier: NotifierLog}
	if name != "" {
		config[ConfigKeyPath] = name
	}
	return protocol.ChannelRef{Kind: "local_notify", Config: config}
}

// TestLogPathRejectsEscapes asserts every way a caller can try to leave the log
// directory is refused.
func TestLogPathRejectsEscapes(t *testing.T) {
	loaded := newSettings(t)

	cases := []struct {
		name string
		path string
	}{
		{"absolute path", "/etc/passwd"},
		{"parent traversal", "../../etc/passwd"},
		{"single parent traversal", "../etc/passwd"},
		{"subdirectory", "sub/x.log"},
		{"trailing traversal", "x/../../etc/passwd"},
		{"dot dot only", ".."},
		{"dot only", "."},
		{"embedded traversal", "a..b"},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := logPath(loaded, channelWith(testCase.path))
			if err == nil {
				t.Fatalf("logPath(%q) = %q, want rejection", testCase.path, got)
			}
			if got != "" {
				t.Fatalf("logPath(%q) returned %q alongside an error, want empty", testCase.path, got)
			}
			if !strings.Contains(err.Error(), ConfigKeyPath) {
				t.Fatalf("logPath(%q) error %q does not name config.%s", testCase.path, err, ConfigKeyPath)
			}
		})
	}
}

// TestLogPathAcceptsPlainFileName asserts a bare file name is resolved inside the
// deployment directory rather than against the working directory.
func TestLogPathAcceptsPlainFileName(t *testing.T) {
	loaded := newSettings(t)

	got, err := logPath(loaded, channelWith("real.log"))
	if err != nil {
		t.Fatalf("logPath(real.log) failed: %v", err)
	}

	want := filepath.Join(loaded.logDir, "real.log")
	if got != want {
		t.Fatalf("logPath(real.log) = %q, want %q", got, want)
	}
	if filepath.Dir(got) != loaded.logDir {
		t.Fatalf("logPath(real.log) resolved to %q, want a file directly inside %q", got, loaded.logDir)
	}
}

// TestLogPathDefaultsToDeploymentFile asserts an absent name selects the default
// file inside the deployment directory.
func TestLogPathDefaultsToDeploymentFile(t *testing.T) {
	loaded := newSettings(t)

	got, err := logPath(loaded, channelWith(""))
	if err != nil {
		t.Fatalf("logPath(empty) failed: %v", err)
	}

	want := filepath.Join(loaded.logDir, defaultLogFileName)
	if got != want {
		t.Fatalf("logPath(empty) = %q, want %q", got, want)
	}
}

// TestLogPathRejectsSymlink asserts a symlink inside the log directory is refused,
// because it would redirect the append to a file the caller never named.
func TestLogPathRejectsSymlink(t *testing.T) {
	loaded := newSettings(t)

	outside := filepath.Join(t.TempDir(), "outside.log")
	if err := os.WriteFile(outside, []byte("sentinel"), 0o600); err != nil {
		t.Fatalf("could not create the outside file: %v", err)
	}
	link := filepath.Join(loaded.logDir, "evil.log")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("this platform cannot create symlinks: %v", err)
	}

	got, err := logPath(loaded, channelWith("evil.log"))
	if err == nil {
		t.Fatalf("logPath(evil.log) = %q, want rejection of the symlink", got)
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("logPath(evil.log) error %q does not mention the symlink", err)
	}

	// The target must be untouched: a rejected channel must not write anywhere.
	content, readErr := os.ReadFile(outside)
	if readErr != nil {
		t.Fatalf("could not read the outside file: %v", readErr)
	}
	if string(content) != "sentinel" {
		t.Fatalf("outside file content = %q, want the original sentinel", content)
	}
}

// TestLoadSettingsRejectsRelativeDirectory asserts the deployment directory must be
// absolute, because a relative one would resolve against the service's working
// directory and make the write target depend on how the process was started.
func TestLoadSettingsRejectsRelativeDirectory(t *testing.T) {
	t.Setenv(LogDirEnv, "relative/dir")

	loaded, err := loadSettings()
	if err == nil {
		t.Fatalf("loadSettings() = %+v, want rejection of a relative directory", loaded)
	}
	if !strings.Contains(err.Error(), LogDirEnv) {
		t.Fatalf("loadSettings() error %q does not name %s", err, LogDirEnv)
	}
}

// TestLoadSettingsDefaultsToTemporaryDirectory asserts an unset variable selects
// the default directory rather than failing to start.
func TestLoadSettingsDefaultsToTemporaryDirectory(t *testing.T) {
	t.Setenv(LogDirEnv, "")

	loaded, err := loadSettings()
	if err != nil {
		t.Fatalf("loadSettings() failed: %v", err)
	}
	if loaded.logDir != defaultLogDir {
		t.Fatalf("loadSettings() logDir = %q, want %q", loaded.logDir, defaultLogDir)
	}
}

// TestLoadSettingsAcceptsAbsoluteDirectory asserts a configured directory is used
// as given.
func TestLoadSettingsAcceptsAbsoluteDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(LogDirEnv, dir)

	loaded, err := loadSettings()
	if err != nil {
		t.Fatalf("loadSettings() failed: %v", err)
	}
	if loaded.logDir != filepath.Clean(dir) {
		t.Fatalf("loadSettings() logDir = %q, want %q", loaded.logDir, filepath.Clean(dir))
	}
}

// TestMissingDisplayClassifiesHeadlessOutput asserts the wording a notifier
// prints when the host has no desktop session is recognised as permanent.
//
// The classification decides where a delivery goes. A host with no display will
// not grow one between attempts, so retrying only moves the delivery through the
// whole budget and into the dead letter queue while the reason an operator reads
// still names the missing display.
func TestMissingDisplayClassifiesHeadlessOutput(t *testing.T) {
	cases := []struct {
		name   string
		output string
		want   bool
	}{
		{
			name:   "dbus autolaunch without x11",
			output: "Cannot autolaunch D-Bus without X11 $DISPLAY\n",
			want:   true,
		},
		{
			name:   "no display",
			output: "notify-send: no display specified\n",
			want:   true,
		},
		{
			name:   "cannot open display",
			output: "Gtk-WARNING **: cannot open display:\n",
			want:   true,
		},
		{
			name:   "unable to open display",
			output: "wall: unable to open display 'localhost:0.0'\n",
			want:   true,
		},
		{
			name:   "display not specified",
			output: "Cannot open display: DISPLAY is not specified\n",
			want:   true,
		},
		{
			name:   "dbus session missing",
			output: "Failed to connect to the D-Bus session\n",
			want:   true,
		},
		{
			name:   "matching ignores case",
			output: "CANNOT AUTOLAUNCH D-BUS WITHOUT X11 $DISPLAY\n",
			want:   true,
		},
		{
			name:   "matching ignores surrounding text",
			output: "some warning\nCannot autolaunch D-Bus without X11 $DISPLAY\nmore output\n",
			want:   true,
		},
		{
			name:   "an ordinary failure stays retryable",
			output: "notify-send: message too long\n",
			want:   false,
		},
		{
			name:   "a permission failure stays retryable",
			output: "notify-send: Permission denied\n",
			want:   false,
		},
		{
			name:   "empty output stays retryable",
			output: "",
			want:   false,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := missingDisplay([]byte(testCase.output)); got != testCase.want {
				t.Fatalf("missingDisplay(%q) = %v, want %v", testCase.output, got, testCase.want)
			}
		})
	}
}

// TestMissingDisplayPatternsAreLowercase guards the matching rule itself.
//
// The comparison lowercases the notifier output before matching. A pattern
// written with a capital letter would therefore never match, and the failure
// would be silent: the delivery would be classified retryable and no test would
// notice until a headless host started filling the dead letter queue.
func TestMissingDisplayPatternsAreLowercase(t *testing.T) {
	for _, pattern := range missingDisplayPatterns {
		if pattern != strings.ToLower(pattern) {
			t.Errorf("pattern %q is not lowercase and can never match", pattern)
		}
		if strings.TrimSpace(pattern) == "" {
			t.Errorf("pattern %q is empty and would match every failure", pattern)
		}
	}
}

// fakeNotifier installs a script named name on a PATH that contains nothing
// else, so a test drives the real notifier branch instead of a stub.
//
// The script prints output and exits with the given status. Putting it on a
// PATH of its own also keeps the test from picking up whatever the host happens
// to have installed, which would make the result depend on the machine.
func fakeNotifier(t *testing.T, name, output string, exitCode int) {
	t.Helper()

	binDir := t.TempDir()
	script := filepath.Join(binDir, name)
	body := "#!/bin/sh\nprintf '%s\\n' " + shellQuote(output) + "\nexit " + strconv.Itoa(exitCode) + "\n"
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatalf("write fake notifier: %v", err)
	}
	t.Setenv("PATH", binDir)
}

// shellQuote renders s as a single-quoted POSIX shell word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// TestRunNotifierMarksAMissingDisplayPermanent drives the branch that decides
// whether a failed notification is retried.
//
// Asserting on the classification helper alone would not prove the branch uses
// it. A notifier that cannot reach a display is a deployment condition: the host
// will not grow one between attempts, so the delivery must be marked dead rather
// than moved through the whole retry budget into the dead letter queue.
func TestRunNotifierMarksAMissingDisplayPermanent(t *testing.T) {
	cases := []struct {
		name          string
		output        string
		wantRetryable bool
	}{
		{
			name:          "dbus autolaunch without x11",
			output:        "Cannot autolaunch D-Bus without X11 $DISPLAY",
			wantRetryable: false,
		},
		{
			name:          "no display",
			output:        "notify-send: no display specified",
			wantRetryable: false,
		},
		{
			name:          "an ordinary failure is still retried",
			output:        "notify-send: message too long",
			wantRetryable: true,
		},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			fakeNotifier(t, "notify-send", testCase.output, 1)

			response := runNotifier(context.Background(), "req-1", time.Second,
				desktopCommand("title", "body"))

			if response.Ok {
				t.Fatalf("runNotifier() ok = true, want false for a failing notifier")
			}
			if response.Retryable != testCase.wantRetryable {
				t.Fatalf("runNotifier() retryable = %v, want %v (reason %q)",
					response.Retryable, testCase.wantRetryable, response.Reason)
			}
			if !strings.Contains(response.Reason, testCase.output) {
				t.Fatalf("runNotifier() reason %q does not carry the notifier output", response.Reason)
			}
		})
	}
}

// TestRunNotifierReportsSuccessForAWorkingNotifier proves the success path is
// unaffected by the new classification.
func TestRunNotifierReportsSuccessForAWorkingNotifier(t *testing.T) {
	fakeNotifier(t, "notify-send", "", 0)

	response := runNotifier(context.Background(), "req-2", time.Second,
		desktopCommand("title", "body"))

	if !response.Ok {
		t.Fatalf("runNotifier() ok = false, want true (reason %q)", response.Reason)
	}
}

// TestRunNotifierReportsTheNotifierOutputAsTheResult asserts what a successful
// notifier printed is reported as the delivery result, because it is the only
// evidence the notifier gave about the delivery.
func TestRunNotifierReportsTheNotifierOutputAsTheResult(t *testing.T) {
	fakeNotifier(t, "notify-send", "notification sent", 0)

	response := runNotifier(context.Background(), "req-4", time.Second,
		desktopCommand("title", "body"))

	if !response.Ok {
		t.Fatalf("runNotifier() ok = false, want true (reason %q)", response.Reason)
	}
	if response.Result != "notification sent" {
		t.Fatalf("runNotifier() result = %q, want %q", response.Result, "notification sent")
	}
}

// TestResultOfOutputIsEmptyWhenTheNotifierPrintedNothing asserts a silent
// notifier yields an empty result rather than a diagnostic phrase, because the
// result field answers what the action produced.
func TestResultOfOutputIsEmptyWhenTheNotifierPrintedNothing(t *testing.T) {
	if got := resultOfOutput([]byte("  \n")); got != "" {
		t.Fatalf("resultOfOutput(blank) = %q, want an empty result", got)
	}
}

// TestResultOfOutputIsBoundedAndRuneSafe asserts the result is bounded without
// splitting a multi-byte character, because the stored column is text and
// invalid UTF-8 would make the database refuse the write.
func TestResultOfOutputIsBoundedAndRuneSafe(t *testing.T) {
	// Three-byte characters make the bound land inside a character when the
	// cut is not rune-aware.
	value := strings.Repeat("\u4e2d", protocol.MaxResultBytes)
	got := resultOfOutput([]byte(value))
	if len(got) > protocol.MaxResultBytes {
		t.Fatalf("resultOfOutput() returned %d bytes, want at most %d", len(got), protocol.MaxResultBytes)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("resultOfOutput() returned invalid UTF-8")
	}
}

// TestRunNotifierRefusesAnUnavailableNotifier proves a missing command stays
// permanent, which is the case the classification must not change.
func TestRunNotifierRefusesAnUnavailableNotifier(t *testing.T) {
	t.Setenv("PATH", t.TempDir())

	response := runNotifier(context.Background(), "req-3", time.Second,
		desktopCommand("title", "body"))

	if response.Ok {
		t.Fatal("runNotifier() ok = true, want false for a missing notifier")
	}
	if response.Retryable {
		t.Fatalf("runNotifier() retryable = true, want false: retrying cannot install a package")
	}
}
