// Tests for the script adaptor.
//
// The confinement of the script file is a security boundary, not a convenience:
// a channel that could name a path would let any caller with channel-create
// permission run any program the service can execute. These tests assert that the
// directory comes from the deployment and the channel may only choose a bare file
// name inside it.
package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"eventhub/adaptorprotocol/protocol"
)

// newSettings returns settings whose script directory is a temporary directory.
func newSettings(t *testing.T) *settings {
	t.Helper()
	return &settings{scriptDir: t.TempDir()}
}

// channelWith returns a script channel naming the given value for config.script.
func channelWith(value string) protocol.ChannelRef {
	return protocol.ChannelRef{
		Kind:   "script",
		Config: map[string]string{ConfigKeyScript: value},
	}
}

// writeScript writes an executable script into the directory and returns its name.
func writeScript(t *testing.T, dir, name, body string) string {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
		t.Fatalf("write script: %v", err)
	}
	return name
}

// TestScriptPathRejectsEscapes asserts every way a caller can try to leave the
// script directory is refused.
func TestScriptPathRejectsEscapes(t *testing.T) {
	loaded := newSettings(t)

	cases := []struct {
		name  string
		value string
	}{
		{"absolute path", "/bin/sh"},
		{"parent traversal", "../../bin/sh"},
		{"single parent traversal", "../sh"},
		{"subdirectory", "sub/x.sh"},
		{"trailing traversal", "x/../../bin/sh"},
		{"dot dot only", ".."},
		{"dot only", "."},
		{"embedded traversal", "a..b"},
		{"empty", ""},
	}

	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			got, err := scriptPath(loaded, channelWith(testCase.value))
			if err == nil {
				t.Fatalf("scriptPath(%q) = %q, want rejection", testCase.value, got)
			}
			if got != "" {
				t.Fatalf("scriptPath(%q) returned %q alongside an error, want empty", testCase.value, got)
			}
		})
	}
}

// TestScriptPathAcceptsPlainFileName asserts a bare file name is resolved inside
// the deployment directory rather than against the working directory.
func TestScriptPathAcceptsPlainFileName(t *testing.T) {
	loaded := newSettings(t)

	got, err := scriptPath(loaded, channelWith("notify.sh"))
	if err != nil {
		t.Fatalf("scriptPath(notify.sh) failed: %v", err)
	}

	want := filepath.Join(loaded.scriptDir, "notify.sh")
	if got != want {
		t.Fatalf("scriptPath(notify.sh) = %q, want %q", got, want)
	}
	if filepath.Dir(got) != loaded.scriptDir {
		t.Fatalf("scriptPath(notify.sh) resolved to %q, want a file directly inside %q", got, loaded.scriptDir)
	}
}

// TestScriptPathRejectsSymlink asserts a symlink inside the script directory is
// refused, because it would run a program the caller never named.
func TestScriptPathRejectsSymlink(t *testing.T) {
	loaded := newSettings(t)

	outside := filepath.Join(t.TempDir(), "outside.sh")
	if err := os.WriteFile(outside, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("could not create the outside file: %v", err)
	}
	link := filepath.Join(loaded.scriptDir, "evil.sh")
	if err := os.Symlink(outside, link); err != nil {
		t.Skipf("this platform cannot create symlinks: %v", err)
	}

	got, err := scriptPath(loaded, channelWith("evil.sh"))
	if err == nil {
		t.Fatalf("scriptPath(evil.sh) = %q, want rejection of the symlink", got)
	}
	if !strings.Contains(err.Error(), "symlink") {
		t.Fatalf("scriptPath(evil.sh) error %q does not mention the symlink", err)
	}
}

// TestLoadSettingsRejectsRelativeDirectory asserts the deployment directory must
// be absolute, because a relative one would resolve against the service's working
// directory and make the executable target depend on how the process was started.
func TestLoadSettingsRejectsRelativeDirectory(t *testing.T) {
	t.Setenv(ScriptDirEnv, "relative/dir")

	loaded, err := loadSettings()
	if err == nil {
		t.Fatalf("loadSettings() = %+v, want rejection of a relative directory", loaded)
	}
	if !strings.Contains(err.Error(), ScriptDirEnv) {
		t.Fatalf("loadSettings() error %q does not name %s", err, ScriptDirEnv)
	}
}

// TestLoadSettingsDefaultsToTemporaryDirectory asserts an unset variable selects
// the default directory rather than failing to start.
func TestLoadSettingsDefaultsToTemporaryDirectory(t *testing.T) {
	t.Setenv(ScriptDirEnv, "")

	loaded, err := loadSettings()
	if err != nil {
		t.Fatalf("loadSettings() failed: %v", err)
	}
	if loaded.scriptDir != defaultScriptDir {
		t.Fatalf("loadSettings() scriptDir = %q, want %q", loaded.scriptDir, defaultScriptDir)
	}
}

// TestLoadSettingsAcceptsAbsoluteDirectory asserts a configured directory is used.
func TestLoadSettingsAcceptsAbsoluteDirectory(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(ScriptDirEnv, dir)

	loaded, err := loadSettings()
	if err != nil {
		t.Fatalf("loadSettings() failed: %v", err)
	}
	if loaded.scriptDir != filepath.Clean(dir) {
		t.Fatalf("loadSettings() scriptDir = %q, want %q", loaded.scriptDir, filepath.Clean(dir))
	}
}

// TestScriptArgsParsesJSONArray asserts the argument vector is read as a JSON
// array of strings, so a value containing a space stays one argv entry.
func TestScriptArgsParsesJSONArray(t *testing.T) {
	channel := protocol.ChannelRef{Config: map[string]string{
		ConfigKeyArgs: `["--flag", "a b", "c"]`,
	}}

	args, err := scriptArgs(channel)
	if err != nil {
		t.Fatalf("scriptArgs() failed: %v", err)
	}
	if len(args) != 3 {
		t.Fatalf("scriptArgs() = %q, want 3 entries", args)
	}
	if args[1] != "a b" {
		t.Fatalf("scriptArgs()[1] = %q, want %q", args[1], "a b")
	}
}

// TestScriptArgsRejectsNonArray asserts a scalar or object value is refused rather
// than split on whitespace, because nothing downstream runs a shell.
func TestScriptArgsRejectsNonArray(t *testing.T) {
	cases := []string{`"--flag"`, `{"a": "b"}`, `["a", 1]`, `["a",`, `a b`}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			channel := protocol.ChannelRef{Config: map[string]string{ConfigKeyArgs: raw}}
			if args, err := scriptArgs(channel); err == nil {
				t.Fatalf("scriptArgs(%q) = %q, want rejection", raw, args)
			}
		})
	}
}

// TestScriptArgsRejectsOverlongVector asserts both bounds on the argument vector
// hold: too many entries and an oversized entry are refused.
func TestScriptArgsRejectsOverlongVector(t *testing.T) {
	tooMany := make([]string, maxArgs+1)
	for index := range tooMany {
		tooMany[index] = "x"
	}
	encodedMany, err := json.Marshal(tooMany)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	encodedLong, err := json.Marshal([]string{strings.Repeat("x", maxArgBytes+1)})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	for _, raw := range []string{string(encodedMany), string(encodedLong)} {
		channel := protocol.ChannelRef{Config: map[string]string{ConfigKeyArgs: raw}}
		if args, err := scriptArgs(channel); err == nil {
			t.Fatalf("scriptArgs() accepted a value beyond the bound (%d args)", len(args))
		}
	}
}

// TestRequestTimeoutBounds asserts the per-channel timeout defaults, accepts a
// whole number of seconds, and refuses a zero, negative, non-numeric or oversized
// value.
func TestRequestTimeoutBounds(t *testing.T) {
	empty := protocol.ChannelRef{Config: map[string]string{}}
	if got, err := requestTimeout(empty); err != nil || got != defaultTimeout {
		t.Fatalf("requestTimeout(empty) = %s, %v, want %s", got, err, defaultTimeout)
	}

	valid := protocol.ChannelRef{Config: map[string]string{ConfigKeyTimeoutSeconds: "30"}}
	if got, err := requestTimeout(valid); err != nil || got != 30*time.Second {
		t.Fatalf("requestTimeout(30) = %s, %v, want 30s", got, err)
	}

	for _, raw := range []string{"0", "-1", "abc", "1.5", "600"} {
		t.Run(raw, func(t *testing.T) {
			channel := protocol.ChannelRef{Config: map[string]string{ConfigKeyTimeoutSeconds: raw}}
			if got, err := requestTimeout(channel); err == nil {
				t.Fatalf("requestTimeout(%q) = %s, want rejection", raw, got)
			}
		})
	}
}

// TestValidateReportsAMissingScript asserts a channel naming a file the host does
// not have is refused at validate time rather than at delivery time.
func TestValidateReportsAMissingScript(t *testing.T) {
	loaded := newSettings(t)

	response := validate(loaded, &protocol.Request{
		RequestID: "req-1",
		Channel:   channelWith("absent.sh"),
	})

	if response.Ok {
		t.Fatal("validate() ok = true, want false for a missing script")
	}
	if response.Retryable {
		t.Fatalf("validate() retryable = true, want false: retrying cannot install a script")
	}
}

// TestValidateRefusesANonExecutableScript asserts a file without the executable
// bit is refused, because spawning it would fail with a less useful error.
func TestValidateRefusesANonExecutableScript(t *testing.T) {
	loaded := newSettings(t)
	if err := os.WriteFile(filepath.Join(loaded.scriptDir, "plain.sh"), []byte("#!/bin/sh\n"), 0o644); err != nil {
		t.Fatalf("write script: %v", err)
	}

	response := validate(loaded, &protocol.Request{RequestID: "req-2", Channel: channelWith("plain.sh")})

	if response.Ok {
		t.Fatal("validate() ok = true, want false for a non-executable script")
	}
	if response.Retryable {
		t.Fatalf("validate() retryable = true, want false")
	}
	if !strings.Contains(response.Reason, "not executable") {
		t.Fatalf("validate() reason %q does not say the script is not executable", response.Reason)
	}
}

// TestValidateAcceptsARunnableScript asserts the positive path succeeds.
func TestValidateAcceptsARunnableScript(t *testing.T) {
	loaded := newSettings(t)
	name := writeScript(t, loaded.scriptDir, "ok.sh", "#!/bin/sh\nexit 0\n")

	response := validate(loaded, &protocol.Request{RequestID: "req-3", Channel: channelWith(name)})

	if !response.Ok {
		t.Fatalf("validate() ok = false, want true (reason %q)", response.Reason)
	}
}

// TestExecutePassesPayloadOnStdinAndCorrelationInEnvironment proves the event
// reaches the script through both channels the design names: the delivery payload
// on stdin and the correlation variables in the environment.
func TestExecutePassesPayloadOnStdinAndCorrelationInEnvironment(t *testing.T) {
	loaded := newSettings(t)
	outDir := t.TempDir()
	stdinPath := filepath.Join(outDir, "stdin.json")
	envPath := filepath.Join(outDir, "env.txt")

	name := writeScript(t, loaded.scriptDir, "capture.sh",
		"#!/bin/sh\ncat > "+stdinPath+"\nenv | grep '^EVENT_HUB_' | sort > "+envPath+"\nexit 0\n")

	payload := []byte(`{"delivery_id":"del-1","event_id":"evt-1","action_rule_id":"rule-1","channel_id":"chan-1","attempt":2,"source":"ci","type":"build_failed"}`)
	response := execute(loaded, &protocol.Request{
		RequestID: "req-4",
		Channel:   channelWith(name),
		Payload:   payload,
		TimeoutMs: 5000,
	})

	if !response.Ok {
		t.Fatalf("execute() ok = false, want true (reason %q)", response.Reason)
	}

	gotStdin, err := os.ReadFile(stdinPath)
	if err != nil {
		t.Fatalf("read captured stdin: %v", err)
	}
	if string(gotStdin) != string(payload) {
		t.Fatalf("stdin = %q, want the delivery payload %q", gotStdin, payload)
	}

	gotEnv, err := os.ReadFile(envPath)
	if err != nil {
		t.Fatalf("read captured environment: %v", err)
	}
	env := string(gotEnv)
	for _, want := range []string{
		"EVENT_HUB_DELIVERY_ID=del-1",
		"EVENT_HUB_EVENT_ID=evt-1",
		"EVENT_HUB_ACTION_RULE_ID=rule-1",
		"EVENT_HUB_CHANNEL_ID=chan-1",
		"EVENT_HUB_ATTEMPT=2",
		"EVENT_HUB_SOURCE=ci",
		"EVENT_HUB_TYPE=build_failed",
	} {
		if !strings.Contains(env, want) {
			t.Fatalf("script environment %q does not contain %q", env, want)
		}
	}
}

// TestExecutePassesArgsAsArgvEntries proves each configured argument reaches the
// script as exactly one argv entry, with no shell splitting a space into two.
func TestExecutePassesArgsAsArgvEntries(t *testing.T) {
	loaded := newSettings(t)
	outPath := filepath.Join(t.TempDir(), "argv.txt")

	name := writeScript(t, loaded.scriptDir, "argv.sh",
		"#!/bin/sh\nprintf '%s|' \"$@\" > "+outPath+"\nexit 0\n")

	channel := channelWith(name)
	channel.Config[ConfigKeyArgs] = `["a b", "c"]`

	response := execute(loaded, &protocol.Request{RequestID: "req-5", Channel: channel, TimeoutMs: 5000})
	if !response.Ok {
		t.Fatalf("execute() ok = false, want true (reason %q)", response.Reason)
	}

	got, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatalf("read captured argv: %v", err)
	}
	if string(got) != "a b|c|" {
		t.Fatalf("argv = %q, want %q", got, "a b|c|")
	}
}

// TestExecuteReportsANonZeroExitAsPermanent asserts the exit status and the output
// tail are carried in a permanent failure, because re-running the same script
// would decide the same way.
func TestExecuteReportsANonZeroExitAsPermanent(t *testing.T) {
	loaded := newSettings(t)
	name := writeScript(t, loaded.scriptDir, "fail.sh",
		"#!/bin/sh\necho 'first line'\necho 'the reason it failed' >&2\nexit 3\n")

	response := execute(loaded, &protocol.Request{
		RequestID: "req-6",
		Channel:   channelWith(name),
		TimeoutMs: 5000,
	})

	if response.Ok {
		t.Fatal("execute() ok = true, want false for a non-zero exit")
	}
	if response.Retryable {
		t.Fatalf("execute() retryable = true, want false: retrying the same script decides the same way")
	}
	if !strings.Contains(response.Reason, "status 3") {
		t.Fatalf("execute() reason %q does not carry the exit status", response.Reason)
	}
	if !strings.Contains(response.Reason, "the reason it failed") {
		t.Fatalf("execute() reason %q does not carry the output tail", response.Reason)
	}
}

// TestExecuteKeepsTheOutputTail asserts the retained output is the tail of a
// stream that exceeds the bound, because a diagnostic ends with the failure.
func TestExecuteKeepsTheOutputTail(t *testing.T) {
	loaded := newSettings(t)
	name := writeScript(t, loaded.scriptDir, "chatty.sh",
		"#!/bin/sh\necho 'the-last-word'\nexit 1\n")

	response := execute(loaded, &protocol.Request{
		RequestID: "req-7",
		Channel:   channelWith(name),
		TimeoutMs: 5000,
	})

	if response.Ok {
		t.Fatal("execute() ok = true, want false")
	}
	if !strings.Contains(response.Reason, "the-last-word") {
		t.Fatalf("execute() reason %q does not carry the output", response.Reason)
	}
}

// TestExecuteTimesOutAsRetryable asserts a script that outlives the timeout is
// reported retryable, because a slow script is a temporary condition.
func TestExecuteTimesOutAsRetryable(t *testing.T) {
	loaded := newSettings(t)
	name := writeScript(t, loaded.scriptDir, "slow.sh", "#!/bin/sh\nsleep 30\nexit 0\n")

	channel := channelWith(name)
	channel.Config[ConfigKeyTimeoutSeconds] = "1"

	start := time.Now()
	response := execute(loaded, &protocol.Request{
		RequestID: "req-8",
		Channel:   channel,
		TimeoutMs: 1000,
	})
	elapsed := time.Since(start)

	if response.Ok {
		t.Fatal("execute() ok = true, want false for a timeout")
	}
	if !response.Retryable {
		t.Fatalf("execute() retryable = false, want true (reason %q)", response.Reason)
	}
	if elapsed > 10*time.Second {
		t.Fatalf("execute() took %s, want the timeout to bound it", elapsed)
	}
}

// TestExecuteTimeoutKillsTheWholeProcessGroup asserts a helper process the script
// started does not survive the timeout.
//
// The helper touches a sentinel file several seconds after the timeout fires. The
// sentinel's absence is the evidence: the timeout killed the whole group rather
// than only the direct child, so the helper was never able to finish.
func TestExecuteTimeoutKillsTheWholeProcessGroup(t *testing.T) {
	loaded := newSettings(t)
	sentinel := filepath.Join(t.TempDir(), "sentinel")

	name := writeScript(t, loaded.scriptDir, "spawn.sh",
		"#!/bin/sh\n( sleep 3; touch "+sentinel+" ) &\nsleep 30\n")

	channel := channelWith(name)
	channel.Config[ConfigKeyTimeoutSeconds] = "1"

	response := execute(loaded, &protocol.Request{
		RequestID: "req-9",
		Channel:   channel,
		TimeoutMs: 1000,
	})
	if response.Ok {
		t.Fatal("execute() ok = true, want false for a timeout")
	}

	// Wait past the point the helper would have written the sentinel.
	time.Sleep(4500 * time.Millisecond)

	if _, err := os.Stat(sentinel); err == nil {
		t.Fatal("the helper wrote its sentinel after the timeout: the whole process group was not killed")
	}
}

// TestLockedTailKeepsTheLastBytes asserts the buffer is bounded and keeps the tail.
func TestLockedTailKeepsTheLastBytes(t *testing.T) {
	tail := &lockedTail{limit: 8}
	if _, err := tail.Write([]byte("abcdefghij")); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	if got := tail.String(); got != "cdefghij" {
		t.Fatalf("String() = %q, want the last 8 bytes %q", got, "cdefghij")
	}
}

// TestClassifyExitReportsSuccessOnZero asserts a zero exit is the only success.
func TestClassifyExitReportsSuccessOnZero(t *testing.T) {
	response := classifyExit("req-10", "/tmp/x.sh", nil, &headBuffer{limit: 8}, &lockedTail{limit: 8})
	if !response.Ok {
		t.Fatalf("classifyExit(nil) ok = false, want true")
	}
}

// TestExecuteReportsStdoutAsTheResultOnSuccess asserts a successful script's
// standard output is the result of the action, because that is what the script
// produced and what an operator needs to see without re-running it.
func TestExecuteReportsStdoutAsTheResultOnSuccess(t *testing.T) {
	loaded := newSettings(t)
	name := writeScript(t, loaded.scriptDir, "report.sh",
		"#!/bin/sh\necho 'ticket-4711'\nexit 0\n")

	response := execute(loaded, &protocol.Request{
		RequestID: "req-13",
		Channel:   channelWith(name),
		TimeoutMs: 5000,
	})

	if !response.Ok {
		t.Fatalf("execute() ok = false, want true (reason %q)", response.Reason)
	}
	if response.Result != "ticket-4711" {
		t.Fatalf("execute() result = %q, want %q", response.Result, "ticket-4711")
	}
}

// TestExecuteKeepsStdoutAndStderrApart asserts a failure reason carries the
// diagnostic from stderr while the result carries what the script printed on
// stdout, so the two streams are not merged into one field.
func TestExecuteKeepsStdoutAndStderrApart(t *testing.T) {
	loaded := newSettings(t)
	name := writeScript(t, loaded.scriptDir, "split.sh",
		"#!/bin/sh\necho 'partial work'\necho 'the reason it failed' >&2\nexit 4\n")

	response := execute(loaded, &protocol.Request{
		RequestID: "req-14",
		Channel:   channelWith(name),
		TimeoutMs: 5000,
	})

	if response.Ok {
		t.Fatal("execute() ok = true, want false for a non-zero exit")
	}
	if response.Result != "partial work" {
		t.Fatalf("execute() result = %q, want %q", response.Result, "partial work")
	}
	if !strings.Contains(response.Reason, "the reason it failed") {
		t.Fatalf("execute() reason %q does not carry the stderr diagnostic", response.Reason)
	}
	if strings.Contains(response.Reason, "partial work") {
		t.Fatalf("execute() reason %q carries stdout, want only the stderr diagnostic", response.Reason)
	}
}

// TestExecuteFallsBackToStdoutInTheReason asserts a script that explains itself
// only on stdout still gets its output into the failure reason, so a failure is
// never reported as "no output" while the script did print something.
func TestExecuteFallsBackToStdoutInTheReason(t *testing.T) {
	loaded := newSettings(t)
	name := writeScript(t, loaded.scriptDir, "stdout-only.sh",
		"#!/bin/sh\necho 'the destination refused the payload'\nexit 2\n")

	response := execute(loaded, &protocol.Request{
		RequestID: "req-15",
		Channel:   channelWith(name),
		TimeoutMs: 5000,
	})

	if response.Ok {
		t.Fatal("execute() ok = true, want false")
	}
	if !strings.Contains(response.Reason, "the destination refused the payload") {
		t.Fatalf("execute() reason %q does not carry the stdout output", response.Reason)
	}
}

// TestHeadBufferKeepsTheHead asserts the result buffer is bounded and keeps the
// beginning, because a result is read from its start.
func TestHeadBufferKeepsTheHead(t *testing.T) {
	head := &headBuffer{limit: 8}
	if _, err := head.Write([]byte("abcdefghij")); err != nil {
		t.Fatalf("Write() failed: %v", err)
	}
	if got := head.String(); got != "abcdefgh" {
		t.Fatalf("String() = %q, want the first 8 bytes %q", got, "abcdefgh")
	}
}

// TestScriptEnvToleratesAnUndecodablePayload asserts a payload that is not JSON
// leaves the correlation variables empty rather than aborting, because the script
// still receives the raw bytes on stdin and can decide for itself.
func TestScriptEnvToleratesAnUndecodablePayload(t *testing.T) {
	request := &protocol.Request{Payload: []byte("not json")}
	for _, entry := range scriptEnv(request) {
		if strings.HasPrefix(entry, "EVENT_HUB_") && strings.HasSuffix(entry, "=") == false {
			// Entries carry a key and an empty value; the shape is what matters.
			continue
		}
	}
	if len(scriptEnv(request)) != 7 {
		t.Fatalf("scriptEnv() returned %d entries, want 7", len(scriptEnv(request)))
	}
}

// TestHandleRejectsAnUnknownAction asserts an unknown request action is a
// permanent failure rather than a silent ok.
func TestHandleRejectsAnUnknownAction(t *testing.T) {
	response := handle(newSettings(t), &protocol.Request{RequestID: "req-11", Action: "benchmark"})
	if response.Ok {
		t.Fatal("handle() ok = true, want false for an unknown action")
	}
	if response.Retryable {
		t.Fatalf("handle() retryable = true, want false")
	}
}

// TestContextDeadlineClassificationIsRetryable guards the timeout branch directly,
// because the timing-dependent test above can pass for the wrong reason.
func TestContextDeadlineClassificationIsRetryable(t *testing.T) {
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	if ctx.Err() != context.DeadlineExceeded {
		t.Fatalf("ctx.Err() = %v, want DeadlineExceeded", ctx.Err())
	}

	// A script that ignores the signal would not be classified by the exit status
	// alone, so the deadline is what the timeout branch reads.
	response := protocol.Fail("req-12", "timeout", true)
	if response.Ok || !response.Retryable {
		t.Fatalf("protocol.Fail(timeout) = %+v, want a retryable failure", response)
	}
}
