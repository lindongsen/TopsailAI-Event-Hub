// Command event-hub-adaptor-script delivers an action by running one script
// file that the deployment put in its script directory.
//
// It is an independent program. Event Hub never links it and never runs a
// caller-supplied program path: the deployment manifest names this binary, and
// Event Hub starts it once per action, writes one JSON request to its stdin, and
// reads one JSON response from its stdout.
//
// The adaptor owns everything kind-specific. It decides which configuration keys
// a script channel needs, which script to run from the deployment directory, and
// which failures are worth retrying. Event Hub owns only the child lifecycle, the
// timeout, and the outcome classification.
//
// The script directory is deployment configuration, not caller configuration. A
// channel that could name an absolute path would let any caller with
// channel-create permission run any program the service can execute, which is the
// same class of defect as letting a caller name a program. The channel may only
// choose a bare file name inside that directory.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"eventhub/adaptorprotocol/protocol"
)

// Config keys this adaptor reads from the channel configuration.
const (
	// ConfigKeyScript names the script file to run. It is required and is a bare
	// file name inside the deployment script directory, never a path.
	ConfigKeyScript = "script"

	// ConfigKeyArgs carries an optional JSON array of strings passed to the
	// script as argv. An array rather than a single string is what makes the
	// boundary unambiguous: no shell parses the values, and nothing needs quoting.
	ConfigKeyArgs = "args"

	// ConfigKeyTimeoutSeconds names an optional per-channel timeout override.
	ConfigKeyTimeoutSeconds = "timeout_seconds"
)

// ScriptDirEnv names the environment variable that sets the script directory.
//
// It is read once at startup and converted into an explicit value, so the rest of
// the adaptor never reads process environment. A deployment that wants scripts
// somewhere other than the temporary directory sets this; a channel cannot.
const ScriptDirEnv = "EVENT_HUB_SCRIPT_DIR"

// defaultScriptDir is where the adaptor looks for scripts when the deployment
// names none.
//
// It is the temporary directory rather than a fixed system path, because a
// script directory that needs a privileged location would fail on every host that
// does not grant it.
const defaultScriptDir = "/tmp/event_hub_scripts"

// defaultTimeout is the script timeout when the channel names none.
const defaultTimeout = 10 * time.Second

// maxTimeout is the largest per-channel timeout this adaptor will honour.
const maxTimeout = 5 * time.Minute

// Bounds on the argument vector and on the retained output.
const (
	// maxArgs bounds how many argv entries a channel may pass.
	maxArgs = 32

	// maxArgBytes bounds one argv entry, so a stored channel cannot carry an
	// unbounded value into a process argument list.
	maxArgBytes = 4096

	// maxOutputBytes bounds the tail of the script's output attached to a
	// failure reason. The protocol reason is bounded too, and a chatty script
	// must not grow the adaptor's memory without limit.
	maxOutputBytes = 512
)

// settings holds the deployment configuration this adaptor reads at startup.
//
// It exists so the process environment is read exactly once, at the boundary, and
// converted into an explicit value that the rest of the adaptor receives as a
// parameter. Nothing below main reads the environment for configuration.
type settings struct {
	// scriptDir is the only directory a script may be run from.
	scriptDir string
}

// loadSettings reads the deployment configuration once.
//
// An unset or empty variable selects the default directory. A value that is not an
// absolute path is rejected, because a relative directory would resolve against
// whatever working directory the service happened to start with, which makes the
// executable target depend on the deployment rather than on its configuration.
func loadSettings() (*settings, error) {
	dir := strings.TrimSpace(os.Getenv(ScriptDirEnv))
	if dir == "" {
		dir = defaultScriptDir
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%s must be an absolute path, got %q", ScriptDirEnv, dir)
	}
	return &settings{scriptDir: filepath.Clean(dir)}, nil
}

// main reads one request, performs one action, and writes one response.
//
// Every exit path after the request is read writes a response. A process that
// exits without answering leaves Event Hub with a broken-adaptor failure and no
// explanation, so the failure is always reported through the protocol instead.
func main() {
	loaded, err := loadSettings()
	if err != nil {
		// Without a request there is no request identifier to echo, so the
		// failure can only be reported on stderr. Event Hub attaches the stderr
		// tail to the reason it stores, so this is still diagnosable.
		fmt.Fprintf(os.Stderr, "script adaptor: %v\n", err)
		os.Exit(1)
	}

	request, err := protocol.ReadRequest()
	if err != nil {
		fmt.Fprintf(os.Stderr, "script adaptor: %v\n", err)
		os.Exit(1)
	}

	response := handle(loaded, request)
	if err := protocol.WriteResponse(response); err != nil {
		fmt.Fprintf(os.Stderr, "script adaptor: %v\n", err)
		os.Exit(1)
	}
}

// handle performs the action the request names.
func handle(loaded *settings, request *protocol.Request) *protocol.Response {
	switch request.Action {
	case protocol.ActionValidate:
		return validate(loaded, request)
	case protocol.ActionExecute:
		return execute(loaded, request)
	default:
		// An unknown action is a permanent failure. Retrying cannot make the
		// service ask a different question, and answering ok would claim an
		// action that never happened.
		return protocol.Fail(request.RequestID, fmt.Sprintf("unsupported action %q", request.Action), false)
	}
}

// validate checks that the channel names a script this host can run.
//
// The file is checked here rather than at delivery time, because a channel that
// could never work should be refused while the operator is looking at the
// configuration. The script directory is the host's own: a deployment that runs
// the same channel configuration on several machines installs the same script on
// each of them.
func validate(loaded *settings, request *protocol.Request) *protocol.Response {
	path, err := scriptPath(loaded, request.Channel)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := scriptArgs(request.Channel); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := requestTimeout(request.Channel); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if err := requireExecutableScript(path); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	return protocol.Ok(request.RequestID)
}

// execute runs the channel's script once.
func execute(loaded *settings, request *protocol.Request) *protocol.Response {
	path, err := scriptPath(loaded, request.Channel)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}

	args, err := scriptArgs(request.Channel)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}

	timeout, err := requestTimeout(request.Channel)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}

	// The per-channel timeout is capped by the budget Event Hub allows, because
	// that budget is what decides when the attempt ends.
	if budget := time.Duration(request.TimeoutMs) * time.Millisecond; budget > 0 && timeout > budget {
		timeout = budget
	}

	// A script that is gone or lost its executable bit is a deployment problem
	// rather than a transient one. Retrying cannot restore it, and marking the
	// delivery dead tells the operator which file is wrong.
	if err := requireExecutableScript(path); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	return runScript(ctx, request, timeout, path, args)
}

// requireExecutableScript reports whether the path is a runnable regular file.
//
// A directory, a non-executable file, a symlink, or an absent path is not a
// usable script. The symlink check is separate because a symlink inside the
// script directory would run a program the caller never named, which is the same
// escape the name check in scriptPath prevents.
func requireExecutableScript(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("script %q is not available on this host: %v", filepath.Base(path), err)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("script %q must not be a symlink", filepath.Base(path))
	}
	if info.IsDir() {
		return fmt.Errorf("script %q is a directory", filepath.Base(path))
	}
	if info.Mode()&0o111 == 0 {
		return fmt.Errorf("script %q is not executable", filepath.Base(path))
	}
	return nil
}

// runScript runs one script with the payload on stdin and classifies the result.
//
// The script runs in its own process group and the runtime cancels the whole
// group when the context deadline fires. A script commonly starts a helper, and
// killing only the direct child would leave that helper running after the timeout
// with nobody waiting for it.
//
// The cancellation is registered through cmd.Cancel rather than left to the
// runtime's default, because the default kills only the direct child. The group
// identifier is captured from the started process, so the kill addresses exactly
// the group this attempt created and never a reused one.
// stdout and stderr are collected separately. stdout is the result the script
// produced and is reported as the protocol result; stderr is diagnostics and its
// tail is attached to a failure reason, because a diagnostic ends with the
// failure and a head-only reason would show the startup chatter instead.
func runScript(ctx context.Context, request *protocol.Request, timeout time.Duration, path string, args []string) *protocol.Response {
	cmd := exec.CommandContext(ctx, path, args...)
	setChildProcessGroup(cmd)
	cmd.Cancel = func() error { return killProcessGroup(cmd) }
	cmd.WaitDelay = waitDelay

	// The payload is passed through unchanged: it is exactly the delivery
	// payload Event Hub built, so a script receives the same fields a webhook
	// receiver would. When the request carries none, the script sees an empty
	// stdin rather than a guessed document.
	if len(request.Payload) > 0 {
		cmd.Stdin = bytes.NewReader(request.Payload)
	}

	stdout := &headBuffer{limit: protocol.MaxResultBytes}
	stderr := &lockedTail{limit: maxOutputBytes}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	cmd.Env = append(os.Environ(), scriptEnv(request)...)

	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		// The deadline is reported as retryable because the script may have
		// been slow rather than broken, and a slow downstream call is a
		// temporary condition. Whatever the script printed before the deadline
		// is still reported, because it is the only evidence of how far it got.
		response := protocol.Fail(request.RequestID,
			fmt.Sprintf("script %q did not finish within %s", filepath.Base(path), timeout), true)
		response.Result = strings.TrimSpace(stdout.String())
		return response
	}
	return classifyExit(request.RequestID, path, err, stdout, stderr)
}

// classifyExit turns a script's exit status into an outcome.
//
// A zero exit is the only success, and the script's stdout is the result of the
// action. A non-zero exit is permanent: the script ran and decided the action
// failed, and re-running the same script would decide the same way. The status
// and the stderr tail are attached to the reason so an operator can see what the
// script said without re-running it, and stdout is still reported as the result
// because it is what the script printed before it gave up.
func classifyExit(requestID, path string, err error, stdout *headBuffer, stderr *lockedTail) *protocol.Response {
	result := strings.TrimSpace(stdout.String())
	if err == nil {
		response := protocol.Ok(requestID)
		response.Result = result
		return response
	}

	status := "unknown"
	if exitErr, ok := err.(*exec.ExitError); ok {
		status = fmt.Sprintf("%d", exitErr.ExitCode())
	}
	response := protocol.Fail(requestID,
		fmt.Sprintf("script %q exited with status %s: %s", filepath.Base(path), status, describeOutput(stderr.String(), result)),
		false)
	response.Result = result
	return response
}

// describeOutput renders the retained output for a failure reason.
//
// The diagnostic is preferred because it is what the script wrote about the
// failure. A script that explains itself only on stdout still gets its output
// into the reason, so a failure is never reported as "no output" while the
// script did print something.
func describeOutput(diagnostic, result string) string {
	if trimmed := strings.TrimSpace(diagnostic); trimmed != "" {
		return trimmed
	}
	if result != "" {
		return result
	}
	return "no output"
}

// scriptEnv builds the correlation variables exported to the script.
//
// A script can read the payload from stdin, but a shell script that only needs
// to know which event and which rule triggered it should not have to parse JSON
// to answer that. Every value comes from the payload the service built, so the
// set is complete and carries nothing the payload does not already carry.
func scriptEnv(request *protocol.Request) []string {
	var payload struct {
		DeliveryID   string `json:"delivery_id"`
		EventID      string `json:"event_id"`
		ActionRuleID string `json:"action_rule_id"`
		ChannelID    string `json:"channel_id"`
		Attempt      int    `json:"attempt"`
		Source       string `json:"source"`
		Type         string `json:"type"`
	}
	if len(request.Payload) > 0 {
		// A payload that cannot be decoded leaves the variables empty rather
		// than aborting: the script still receives the raw bytes on stdin and
		// can decide for itself.
		_ = json.Unmarshal(request.Payload, &payload)
	}

	return []string{
		"EVENT_HUB_DELIVERY_ID=" + payload.DeliveryID,
		"EVENT_HUB_EVENT_ID=" + payload.EventID,
		"EVENT_HUB_ACTION_RULE_ID=" + payload.ActionRuleID,
		"EVENT_HUB_CHANNEL_ID=" + payload.ChannelID,
		"EVENT_HUB_ATTEMPT=" + fmt.Sprintf("%d", payload.Attempt),
		"EVENT_HUB_SOURCE=" + payload.Source,
		"EVENT_HUB_TYPE=" + payload.Type,
	}
}

// scriptPath returns the file the channel names inside the deployment directory.
//
// The directory comes from the deployment and the channel may only choose a file
// name inside it. A channel that could name a path would let any caller with
// channel-create permission run any program the service can execute, so the name
// is rejected when it is absolute, when it contains a separator, when it escapes
// the directory, or when it is a symlink pointing somewhere else.
func scriptPath(loaded *settings, channel protocol.ChannelRef) (string, error) {
	name := strings.TrimSpace(channel.Config[ConfigKeyScript])
	if name == "" {
		return "", fmt.Errorf("config.%s is required", ConfigKeyScript)
	}

	if filepath.IsAbs(name) {
		return "", fmt.Errorf("config.%s must be a file name, not an absolute path", ConfigKeyScript)
	}
	if strings.ContainsRune(name, '/') || strings.ContainsRune(name, os.PathSeparator) {
		return "", fmt.Errorf("config.%s must be a file name, not a path", ConfigKeyScript)
	}
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return "", fmt.Errorf("config.%s must not contain %q", ConfigKeyScript, "..")
	}

	target := filepath.Join(loaded.scriptDir, name)
	if !strings.HasPrefix(target, loaded.scriptDir+string(os.PathSeparator)) {
		return "", fmt.Errorf("config.%s must stay inside the script directory", ConfigKeyScript)
	}

	// A symlink inside the script directory would run a program the caller never
	// named, which is the same escape the name check above prevents.
	info, err := os.Lstat(target)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("config.%s must not be a symlink", ConfigKeyScript)
	}

	return target, nil
}

// scriptArgs reads the argument vector from the channel configuration.
//
// The value is a JSON array of strings. An array is parsed as a list rather than
// split on whitespace because nothing downstream runs a shell: the script receives
// each element as exactly one argv entry, so a value containing a space stays one
// argument and no quoting rules apply.
func scriptArgs(channel protocol.ChannelRef) ([]string, error) {
	raw := strings.TrimSpace(channel.Config[ConfigKeyArgs])
	if raw == "" {
		return nil, nil
	}

	var args []string
	if err := json.Unmarshal([]byte(raw), &args); err != nil {
		return nil, fmt.Errorf("config.%s must be a JSON array of strings: %v", ConfigKeyArgs, err)
	}
	if len(args) > maxArgs {
		return nil, fmt.Errorf("config.%s must not exceed %d entries", ConfigKeyArgs, maxArgs)
	}
	for index, value := range args {
		if len(value) > maxArgBytes {
			return nil, fmt.Errorf("config.%s entry %d must not exceed %d bytes", ConfigKeyArgs, index, maxArgBytes)
		}
	}
	return args, nil
}

// requestTimeout returns the per-attempt timeout for the channel.
//
// The value is parsed as a whole number rather than read with a prefix-scanning
// format, because a prefix scan accepts "1.5" as one second and a fractional
// timeout would silently take a value the operator never wrote.
func requestTimeout(channel protocol.ChannelRef) (time.Duration, error) {
	raw := strings.TrimSpace(channel.Config[ConfigKeyTimeoutSeconds])
	if raw == "" {
		return defaultTimeout, nil
	}

	seconds, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("config.%s must be a whole number of seconds", ConfigKeyTimeoutSeconds)
	}
	if seconds <= 0 {
		return 0, fmt.Errorf("config.%s must be greater than zero", ConfigKeyTimeoutSeconds)
	}

	timeout := time.Duration(seconds) * time.Second
	if timeout > maxTimeout {
		return 0, fmt.Errorf("config.%s must not exceed %s", ConfigKeyTimeoutSeconds, maxTimeout)
	}
	return timeout, nil
}

// lockedTail collects at most limit bytes and keeps the tail.
//
// The tail is kept because a diagnostic ends with the failure. The lock is
// required because os/exec copies a stream from its own goroutine, and a writer
// shared by two streams would otherwise race.
type lockedTail struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

// Write appends to the buffer, dropping the oldest bytes once the limit is
// reached.
func (b *lockedTail) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		b.buf = b.buf[len(b.buf)-b.limit:]
	}
	return len(p), nil
}

// String returns the retained bytes.
func (b *lockedTail) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}

// headBuffer collects at most limit bytes and keeps the head.
//
// The head is kept because a result is read from its beginning: a script that
// prints a JSON document or a ticket number puts it first, and keeping the tail
// would drop exactly the part an operator needs. Bytes past the limit are
// discarded rather than buffered, so a chatty script cannot grow the adaptor's
// memory without limit.
type headBuffer struct {
	mu    sync.Mutex
	limit int
	buf   []byte
}

// Write appends to the buffer while there is room and discards the rest.
func (b *headBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if room := b.limit - len(b.buf); room > 0 {
		if len(p) > room {
			b.buf = append(b.buf, p[:room]...)
		} else {
			b.buf = append(b.buf, p...)
		}
	}
	return len(p), nil
}

// String returns the retained bytes.
func (b *headBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return string(b.buf)
}
