// Command event-hub-adaptor-local_notify delivers an action as a message on the
// machine that runs it.
//
// It is an independent program. Event Hub never links it and never runs a
// caller-supplied script: the deployment manifest names this binary, and Event
// Hub starts it once per action, writes one JSON request to its stdin, and reads
// one JSON response from its stdout.
//
// The adaptor owns everything kind-specific. It decides which configuration keys
// a local channel needs, which notifier to use, and which failures are worth
// retrying. Event Hub owns only the child lifecycle, the timeout, and the outcome
// classification.
//
// The notifier is chosen by configuration rather than by probing the machine. A
// probe would make the same channel behave differently on two hosts that differ
// only in what happens to be installed, and an operator would have no way to say
// which notifier a channel is supposed to use.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"eventhub/adaptorprotocol/protocol"
)

// Config keys this adaptor reads from the channel configuration.
const (
	// ConfigKeyNotifier names the notifier to use. It is required, so a channel
	// states its intent instead of inheriting whatever the host happens to have.
	ConfigKeyNotifier = "notifier"

	// ConfigKeyTitle names the message title. It is optional; the event type is
	// used when it is absent.
	ConfigKeyTitle = "title"

	// ConfigKeyTimeoutSeconds names an optional per-channel timeout override.
	ConfigKeyTimeoutSeconds = "timeout_seconds"
)

// Notifier names are the values ConfigKeyNotifier accepts.
const (
	// NotifierDesktop sends a desktop notification through notify-send.
	NotifierDesktop = "desktop"

	// NotifierWall sends a message to every logged-in terminal through wall.
	NotifierWall = "wall"

	// NotifierLog appends the message to a file, which is the notifier that
	// works on a host with no desktop and no terminals.
	NotifierLog = "log"
)

// defaultTimeout is the notifier timeout when the channel names none.
const defaultTimeout = 10 * time.Second

// maxTimeout is the largest per-channel timeout this adaptor will honour.
const maxTimeout = 5 * time.Minute

// ConfigKeyPath names the file the log notifier appends to.
//
// It is optional, and it is a file name rather than a path. The directory is
// deployment configuration, not caller configuration: a channel that could name
// an absolute path would let any caller with channel-create permission append
// chosen text to any file the service can write, which is the same class of
// defect as letting a caller name a program. See the project issue
// `local-notify-caller-controlled-log-path`.
const ConfigKeyPath = "path"

// LogDirEnv names the environment variable that sets the log directory.
//
// It is read once at startup and converted into an explicit value, so the rest of
// the adaptor never reads process environment. A deployment that wants notifications
// somewhere other than the temporary directory sets this; a channel cannot.
const LogDirEnv = "EVENT_HUB_LOCAL_NOTIFY_LOG_DIR"

// defaultLogDir is where the log notifier appends when the deployment names none.
//
// It is the temporary directory rather than a fixed system path, because a
// notifier that needs a privileged location to write would fail on every host that
// does not grant it.
const defaultLogDir = "/tmp"

// defaultLogFileName is the file the log notifier appends to when the channel
// names none.
const defaultLogFileName = "event-hub-local-notify.log"

// maxLogLineBytes bounds one message written by the log notifier.
const maxLogLineBytes = 4096

// settings holds the deployment configuration this adaptor reads at startup.
//
// It exists so the process environment is read exactly once, at the boundary, and
// converted into an explicit value that the rest of the adaptor receives as a
// parameter. Nothing below main reads the environment.
type settings struct {
	// logDir is the only directory the log notifier may write into.
	logDir string
}

// loadSettings reads the deployment configuration once.
//
// An unset or empty variable selects the default directory. A value that is not an
// absolute path is rejected, because a relative directory would resolve against
// whatever working directory the service happened to start with, which makes the
// write target depend on the deployment rather than on its configuration.
func loadSettings() (*settings, error) {
	dir := strings.TrimSpace(os.Getenv(LogDirEnv))
	if dir == "" {
		dir = defaultLogDir
	}
	if !filepath.IsAbs(dir) {
		return nil, fmt.Errorf("%s must be an absolute path, got %q", LogDirEnv, dir)
	}
	return &settings{logDir: filepath.Clean(dir)}, nil
}

// main reads one request, performs one notification, and writes one response.
//
// Every exit path writes a response. A process that exits without answering
// leaves Event Hub with a broken-adaptor failure and no explanation, so the
// failure is always reported through the protocol instead.
func main() {
	loaded, err := loadSettings()
	if err != nil {
		// Without a request there is no request identifier to echo, so the
		// failure can only be reported on stderr. Event Hub attaches the stderr
		// tail to the reason it stores, so this is still diagnosable.
		fmt.Fprintf(os.Stderr, "local_notify adaptor: %v\n", err)
		os.Exit(1)
	}

	request, err := protocol.ReadRequest()
	if err != nil {
		// Without a request there is no request identifier to echo, so the
		// failure can only be reported on stderr. Event Hub attaches the stderr
		// tail to the reason it stores, so this is still diagnosable.
		fmt.Fprintf(os.Stderr, "local_notify adaptor: %v\n", err)
		os.Exit(1)
	}

	response := handle(loaded, request)
	if err := protocol.WriteResponse(response); err != nil {
		fmt.Fprintf(os.Stderr, "local_notify adaptor: %v\n", err)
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

// validate checks that the channel configuration names a notifier this adaptor
// can run.
//
// It does not check that the notifier is installed. A host may legitimately run
// the same channel configuration on several machines, and a channel that is
// valid on one should not be rejected because another lacks a package. The
// absence surfaces at delivery, where the reason names the missing command.
func validate(loaded *settings, request *protocol.Request) *protocol.Response {
	notifier, err := notifierName(request.Channel)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := requestTimeout(request.Channel); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if notifier == NotifierLog {
		if _, err := logPath(loaded, request.Channel); err != nil {
			return protocol.Fail(request.RequestID, err.Error(), false)
		}
	}
	return protocol.Ok(request.RequestID)
}

// execute performs one notification attempt.
func execute(loaded *settings, request *protocol.Request) *protocol.Response {
	notifier, err := notifierName(request.Channel)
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

	title := strings.TrimSpace(request.Channel.Config[ConfigKeyTitle])
	if title == "" {
		title = eventType(request)
	}
	body := messageBody(request)

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	switch notifier {
	case NotifierDesktop:
		return runNotifier(ctx, request.RequestID, timeout, desktopCommand(title, body))
	case NotifierWall:
		return runNotifier(ctx, request.RequestID, timeout, wallCommand(body))
	case NotifierLog:
		path, err := logPath(loaded, request.Channel)
		if err != nil {
			return protocol.Fail(request.RequestID, err.Error(), false)
		}
		return writeLog(request.RequestID, path, title, body)
	default:
		// validate rejects an unknown notifier, so reaching here means the
		// channel was stored before this rule existed. It is permanent: no
		// retry can make a notifier name valid.
		return protocol.Fail(request.RequestID,
			fmt.Sprintf("config.%s %q is not one of %s, %s, %s",
				ConfigKeyNotifier, notifier, NotifierDesktop, NotifierWall, NotifierLog), false)
	}
}

// runNotifier starts one notifier command and classifies its result.
//
// The command runs in its own process group and the group is killed on every
// path. A notifier such as a desktop helper may fork a daemon that outlives the
// child, and killing only the direct child would leave that daemon running after
// the timeout with nobody waiting for it.
func runNotifier(ctx context.Context, requestID string, timeout time.Duration, command []string) *protocol.Response {
	if len(command) == 0 {
		return protocol.Fail(requestID, "no notifier command is configured", false)
	}

	binary := command[0]
	if _, err := exec.LookPath(binary); err != nil {
		// A missing notifier is permanent. Retrying cannot install a package,
		// and marking the delivery dead is what tells an operator that the
		// channel names a command this host does not have.
		return protocol.Fail(requestID, fmt.Sprintf("notifier %q is not available on this host: %v", binary, err), false)
	}

	cmd := exec.CommandContext(ctx, binary, command[1:]...)
	setChildProcessGroup(cmd)

	output, err := cmd.CombinedOutput()
	if ctx.Err() == context.DeadlineExceeded {
		// The deadline is reported as retryable because the notifier may have
		// been slow rather than broken, and a slow desktop helper is a
		// temporary condition.
		return protocol.Fail(requestID,
			fmt.Sprintf("notifier %q did not finish within %s", binary, timeout), true)
	}
	if err != nil {
		// A notifier that cannot reach a display is reporting a deployment
		// condition, not a transient fault. Retrying would move the delivery
		// through the whole retry budget and into the dead letter queue, and
		// the reason an operator reads would still be the missing display.
		if missingDisplay(output) {
			return protocol.Fail(requestID,
				fmt.Sprintf("notifier %q cannot reach a display: %s", binary, tailOfOutput(output)), false)
		}
		return protocol.Fail(requestID,
			fmt.Sprintf("notifier %q failed: %v: %s", binary, err, tailOfOutput(output)), true)
	}
	// A notifier that succeeded usually prints nothing, so an empty result is
	// the normal case rather than a missing one. What it did print is reported
	// because it is the only evidence the notifier gave about the delivery.
	response := protocol.Ok(requestID)
	response.Result = resultOfOutput(output)
	return response
}

// resultOfOutput renders a notifier's output as the delivery result.
//
// An empty output yields an empty result rather than the "no output" marker the
// failure reason uses: a successful notifier that printed nothing has no result
// to report, and claiming otherwise would put a diagnostic phrase in a field
// that answers what the action produced.
//
// The value is bounded and the cut is rune-safe, because the result is stored in
// a text column and a cut inside a multi-byte character would leave invalid
// UTF-8 that the database refuses to store.
func resultOfOutput(output []byte) string {
	trimmed := strings.TrimSpace(string(output))
	if len(trimmed) <= protocol.MaxResultBytes {
		return trimmed
	}
	cut := protocol.MaxResultBytes
	for cut > 0 && !utf8.RuneStart(trimmed[cut]) {
		cut--
	}
	return trimmed[:cut]
}

// missingDisplay reports whether a notifier's output says the host has no
// desktop session to notify.
//
// The distinction matters because the two outcomes send a delivery different
// places. A notifier that failed for a reason that may pass is retried; a host
// with no display will not grow one between attempts, so the delivery is marked
// dead and the reason names the actual condition.
//
// The output is lowercased and its punctuation removed before matching. Both
// matter: the wording differs between implementations and versions, and the same
// product name is written "D-Bus" and "DBUS" across them. Matching only on case
// would miss every hyphenated spelling, which is the one the common notifiers
// actually print.
func missingDisplay(output []byte) bool {
	text := normaliseForMatch(string(output))
	for _, pattern := range missingDisplayPatterns {
		if strings.Contains(text, pattern) {
			return true
		}
	}
	return false
}

// normaliseForMatch folds a notifier message into the shape the patterns are
// written in: lowercase, with punctuation and repeated whitespace collapsed to
// single spaces.
func normaliseForMatch(output string) string {
	folded := strings.ToLower(output)
	var builder strings.Builder
	builder.Grow(len(folded))

	lastWasSpace := false
	for _, r := range folded {
		switch {
		case r == ' ' || r == '\t' || r == '\n' || r == '\r':
			if !lastWasSpace && builder.Len() > 0 {
				builder.WriteRune(' ')
				lastWasSpace = true
			}
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			builder.WriteRune(r)
			lastWasSpace = false
		default:
			// Punctuation is dropped rather than kept as a separator, so
			// "D-Bus" and "DBUS" fold to the same text.
			continue
		}
	}
	return strings.TrimSpace(builder.String())
}

// missingDisplayPatterns are the substrings that identify a missing desktop
// session.
//
// Kept as a list rather than one long condition so a new notifier's wording can
// be added without touching the classification logic.
//
// Every pattern is written without the hyphen in "D-Bus", because the comparison
// lowercases the output but does not remove punctuation. A pattern spelling the
// product name with its hyphen would match only that exact spelling, and the
// messages this is meant to catch are written both ways across implementations.
var missingDisplayPatterns = []string{
	"cannot autolaunch dbus without x11",
	"dbus session",
	"failed to connect to socket",
	"no display",
	"cannot open display",
	"unable to open display",
	"display is not specified",
}

// writeLog appends one message to the log file.
//
// The log notifier is the one that works on a headless host, so it must not
// depend on a desktop session, a terminal, or a privileged path.
func writeLog(requestID, path, title, body string) *protocol.Response {
	line := fmt.Sprintf("%s %s\n", time.Now().UTC().Format(time.RFC3339), strings.TrimSpace(title+" "+body))
	if len(line) > maxLogLineBytes {
		line = line[:maxLogLineBytes]
	}

	file, err := openLogAppend(path)
	if err != nil {
		// A destination that cannot be opened is permanent for this attempt but
		// may be transient overall: a full disk or a missing directory can be
		// fixed, and the retry budget is what gives it that chance.
		return protocol.Fail(requestID, fmt.Sprintf("open log destination %q: %v", path, err), true)
	}
	defer func() {
		if err := file.Close(); err != nil {
			fmt.Fprintf(os.Stderr, "local_notify adaptor: close log destination: %v\n", err)
		}
	}()

	if _, err := file.WriteString(line); err != nil {
		return protocol.Fail(requestID, fmt.Sprintf("write log destination %q: %v", path, err), true)
	}
	return protocol.Ok(requestID)
}

// desktopCommand builds the notify-send argument vector.
func desktopCommand(title, body string) []string {
	return []string{"notify-send", title, body}
}

// wallCommand builds the wall argument vector.
func wallCommand(body string) []string {
	return []string{"wall", body}
}

// notifierName reads and checks the notifier from the channel config.
func notifierName(channel protocol.ChannelRef) (string, error) {
	notifier := strings.TrimSpace(channel.Config[ConfigKeyNotifier])
	if notifier == "" {
		return "", fmt.Errorf("config.%s is required", ConfigKeyNotifier)
	}
	switch notifier {
	case NotifierDesktop, NotifierWall, NotifierLog:
		return notifier, nil
	default:
		return "", fmt.Errorf("config.%s must be one of %s, %s, %s",
			ConfigKeyNotifier, NotifierDesktop, NotifierWall, NotifierLog)
	}
}

// requestTimeout returns the per-attempt timeout for the channel.
func requestTimeout(channel protocol.ChannelRef) (time.Duration, error) {
	raw := strings.TrimSpace(channel.Config[ConfigKeyTimeoutSeconds])
	if raw == "" {
		return defaultTimeout, nil
	}

	var seconds int64
	if _, err := fmt.Sscanf(raw, "%d", &seconds); err != nil {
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

// logPath returns the file the log notifier appends to.
//
// The directory comes from the deployment and the channel may only choose a file
// name inside it. A channel that could name a path would let any caller with
// channel-create permission append chosen text to any file the service can write,
// so the name is rejected when it is absolute, when it contains a separator, when
// it escapes the directory, or when it is a symlink pointing somewhere else.
func logPath(loaded *settings, channel protocol.ChannelRef) (string, error) {
	name := strings.TrimSpace(channel.Config[ConfigKeyPath])
	if name == "" {
		name = defaultLogFileName
	}

	if filepath.IsAbs(name) {
		return "", fmt.Errorf("config.%s must be a file name, not an absolute path", ConfigKeyPath)
	}
	if strings.ContainsRune(name, '/') || strings.ContainsRune(name, os.PathSeparator) {
		return "", fmt.Errorf("config.%s must be a file name, not a path", ConfigKeyPath)
	}
	if name == "." || name == ".." || strings.Contains(name, "..") {
		return "", fmt.Errorf("config.%s must not contain %q", ConfigKeyPath, "..")
	}

	target := filepath.Join(loaded.logDir, name)
	if !strings.HasPrefix(target, loaded.logDir+string(os.PathSeparator)) {
		return "", fmt.Errorf("config.%s must stay inside the log directory", ConfigKeyPath)
	}

	// A symlink inside the log directory would redirect the append to a file the
	// caller never named, which is the same escape the name check above prevents.
	info, err := os.Lstat(target)
	if err == nil && info.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("config.%s must not be a symlink", ConfigKeyPath)
	}

	return target, nil
}

// eventType returns the event type as the default title.
func eventType(request *protocol.Request) string {
	var payload struct {
		Type string `json:"type"`
	}
	if len(request.Payload) == 0 {
		return "event"
	}
	if err := json.Unmarshal(request.Payload, &payload); err != nil {
		return "event"
	}
	if trimmed := strings.TrimSpace(payload.Type); trimmed != "" {
		return trimmed
	}
	return "event"
}

// messageBody renders the notification text from the delivery payload.
//
// The body carries the fields a reader needs to act: where the event came from,
// what it was, and what it said. The full payload is not included, because a
// notification is a pointer to an event rather than a copy of it, and a payload
// large enough to fill a notification would be unreadable in every notifier.
func messageBody(request *protocol.Request) string {
	var payload struct {
		Source     string         `json:"source"`
		Type       string         `json:"type"`
		IntakePath string         `json:"intake_path"`
		Subject    string         `json:"subject"`
		Data       map[string]any `json:"data"`
	}
	if len(request.Payload) > 0 {
		if err := json.Unmarshal(request.Payload, &payload); err != nil {
			return fmt.Sprintf("delivery %s could not be decoded", request.RequestID)
		}
	}

	parts := make([]string, 0, 4)
	if trimmed := strings.TrimSpace(payload.Source); trimmed != "" {
		parts = append(parts, "source="+trimmed)
	}
	if trimmed := strings.TrimSpace(payload.Type); trimmed != "" {
		parts = append(parts, "type="+trimmed)
	}
	if trimmed := strings.TrimSpace(payload.IntakePath); trimmed != "" {
		parts = append(parts, "intake="+trimmed)
	}
	if trimmed := strings.TrimSpace(payload.Subject); trimmed != "" {
		parts = append(parts, "subject="+trimmed)
	}
	if len(parts) == 0 {
		return fmt.Sprintf("delivery %s", request.RequestID)
	}
	return strings.Join(parts, " ")
}

// tailOfOutput returns the tail of a notifier's combined output.
//
// The tail is kept rather than the head because a diagnostic ends with the
// failure, and a head-only reason would show the startup chatter instead.
func tailOfOutput(output []byte) string {
	trimmed := strings.TrimSpace(string(output))
	if trimmed == "" {
		return "no output"
	}
	const limit = 512
	if len(trimmed) > limit {
		trimmed = trimmed[len(trimmed)-limit:]
	}
	return trimmed
}
