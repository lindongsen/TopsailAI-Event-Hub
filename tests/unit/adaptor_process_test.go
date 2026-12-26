package unit

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"event_hub/src/adaptors"
	"event_hub/src/models"
)

// fakeAdaptorScript writes a shell script that answers one protocol request.
//
// The script stands in for a real adaptor so the driver can be tested without
// building a second binary. It is written to the temporary directory rather than
// the source tree, because a test artifact must never land in the repository.
func fakeAdaptorScript(t *testing.T, body string) string {
	t.Helper()

	if runtime.GOOS == "windows" {
		t.Skip("the fake adaptor is a POSIX shell script")
	}

	script := filepath.Join(t.TempDir(), "fake-adaptor.sh")
	contents := "#!/bin/sh\n" + body + "\n"
	require.NoError(t, os.WriteFile(script, []byte(contents), 0o755))
	return script
}

// echoRequest writes one valid response echoing the request it read.
const echoRequest = `read -r line
request_id=$(printf '%s' "$line" | sed -n 's/.*"request_id":"\([^"]*\)".*/\1/p')
printf '{"protocol":"event_hub.action.v1","request_id":"%s","ok":true}\n' "$request_id"`

// testRequest builds a request the driver can send to a fake adaptor.
func testRequest() *adaptors.Request {
	return &adaptors.Request{
		Protocol:  adaptors.ProtocolVersion,
		Action:    adaptors.ActionExecute,
		RequestID: "dlv_test",
		Channel: adaptors.ChannelRef{
			Kind:   "webhook",
			Name:   "test",
			Config: map[string]string{"url": "https://example.test/hook"},
		},
		Payload:   json.RawMessage(`{"source":"app-a"}`),
		TimeoutMs: 5000,
	}
}

// TestProcessDeliversOnOk proves a successful adaptor response is classified as
// delivered, because that is the only outcome that stops retrying.
func TestProcessDeliversOnOk(t *testing.T) {
	binary := fakeAdaptorScript(t, echoRequest)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.True(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Empty(t, outcome.Reason)
}

// TestProcessReportsRetryableFailure proves an adaptor that says the failure may
// clear is retried, because the attempt budget should be spent on a retry that
// could plausibly succeed.
func TestProcessReportsRetryableFailure(t *testing.T) {
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v1","request_id":"dlv_test","ok":false,"retryable":true,"reason":"destination returned status 503"}\n'`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.True(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "503")
}

// TestProcessReportsPermanentFailure proves an adaptor that says the failure will
// not clear is not retried, because a destination that rejects the payload shape
// will reject it again.
func TestProcessReportsPermanentFailure(t *testing.T) {
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v1","request_id":"dlv_test","ok":false,"retryable":false,"reason":"destination returned status 400"}\n'`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "400")
}

// TestProcessTreatsTimeoutAsRetryable proves a child that never answers is
// retried, because a slow destination may recover while a broken one will not.
func TestProcessTreatsTimeoutAsRetryable(t *testing.T) {
	binary := fakeAdaptorScript(t, "sleep 30")
	process := adaptors.NewProcess(binary, 300*time.Millisecond)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.True(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "did not answer")
}

// TestProcessTreatsSilentChildAsPermanent proves a child that exits without
// answering is not retried, because no number of attempts will make it speak.
func TestProcessTreatsSilentChildAsPermanent(t *testing.T) {
	binary := fakeAdaptorScript(t, "exit 3")
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "no response")
}

// TestProcessAttachesStderrTail proves a silent child's diagnostics reach the
// stored reason, because a child that wrote nothing has told the service nothing
// and the stderr tail is the only evidence available.
func TestProcessAttachesStderrTail(t *testing.T) {
	binary := fakeAdaptorScript(t, `echo "notifier exploded" >&2
exit 1`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.Contains(t, outcome.Reason, "notifier exploded")
}

// TestProcessRejectsProtocolMismatch proves an adaptor answering a different
// contract is treated as broken rather than as a success, because guessing the
// meaning of an ambiguous answer would turn a failure into a delivery.
func TestProcessRejectsProtocolMismatch(t *testing.T) {
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v0","request_id":"dlv_test","ok":true}\n'`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "protocol")
}

// TestProcessRejectsRequestIDMismatch proves a response that does not echo the
// request identifier is rejected, because it may belong to a different attempt.
func TestProcessRejectsRequestIDMismatch(t *testing.T) {
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v1","request_id":"other","ok":true}\n'`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "request_id")
}

// TestProcessRejectsMissingBinary proves a kind with no adaptor is a permanent
// failure, because retrying cannot make a binary appear.
func TestProcessRejectsMissingBinary(t *testing.T) {
	process := adaptors.NewProcess(filepath.Join(t.TempDir(), "absent-adaptor"), 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "start adaptor")
}

// TestProcessRejectsMissingRequest proves a nil request is reported rather than
// panicked on, because the delivery service must always receive an outcome.
func TestProcessRejectsMissingRequest(t *testing.T) {
	binary := fakeAdaptorScript(t, echoRequest)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), nil)

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "request is missing")
}

// TestProcessBoundsStderr proves a chatty child cannot grow the service's memory,
// because the retained diagnostics are bounded to the tail.
func TestProcessBoundsStderr(t *testing.T) {
	binary := fakeAdaptorScript(t, `yes "chatter that repeats" | head -c 200000 >&2
exit 1`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.LessOrEqual(t, len(outcome.Reason), adaptors.MaxStderrBytes+512)
}

// TestRouterRejectsUnregisteredKind proves a channel whose kind has no adaptor is
// refused at configuration time, because the channel would be stored and then
// never deliver.
func TestRouterRejectsUnregisteredKind(t *testing.T) {
	router := adaptors.NewRouter(&adaptors.Manifest{Paths: map[string]string{}}, time.Second)

	err := router.Validate(&models.Channel{Name: "hook", Kind: "webhook"})

	require.Error(t, err)
	assert.Contains(t, err.Error(), "no adaptor is registered")
	assert.False(t, router.Supports("webhook"))
}

// TestRouterAcceptsRegisteredKind proves a channel whose kind has an adaptor is
// checked by that adaptor rather than by a hardcoded rule.
func TestRouterAcceptsRegisteredKind(t *testing.T) {
	binary := fakeAdaptorScript(t, echoRequest)
	router := adaptors.NewRouter(
		&adaptors.Manifest{Paths: map[string]string{"webhook": binary}},
		5*time.Second,
	)

	require.NoError(t, router.Validate(&models.Channel{
		ID:     "chan_test",
		Name:   "hook",
		Kind:   "webhook",
		Config: map[string]string{"url": "https://example.test/hook"},
	}))
	assert.True(t, router.Supports("webhook"))
	assert.Equal(t, []string{"webhook"}, router.Kinds())
}

// TestRouterSendUsesTheKindAdaptor proves a delivery is performed by the binary
// registered for the channel kind, which is what makes the kind list open.
func TestRouterSendUsesTheKindAdaptor(t *testing.T) {
	binary := fakeAdaptorScript(t, echoRequest)
	router := adaptors.NewRouter(
		&adaptors.Manifest{Paths: map[string]string{"webhook": binary}},
		5*time.Second,
	)

	outcome := router.Send(context.Background(), &models.Channel{
		ID:     "chan_test",
		Name:   "hook",
		Kind:   "webhook",
		Config: map[string]string{"url": "https://example.test/hook"},
	}, &models.DeliveryPayload{DeliveryID: "dlv_test", Source: "app-a"})

	assert.True(t, outcome.Delivered)
}

// TestRouterSendRejectsMissingChannel proves a nil channel is a permanent
// failure, so a delivery pointing at nothing does not consume the attempt budget.
func TestRouterSendRejectsMissingChannel(t *testing.T) {
	router := adaptors.NewRouter(&adaptors.Manifest{Paths: map[string]string{}}, time.Second)

	outcome := router.Send(context.Background(), nil, &models.DeliveryPayload{})

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "channel")
}

// TestProcessExplainsAReasonlessFailure proves a child that reports failure
// without a reason still yields a diagnosable reason, because an empty reason
// would leave an operator with nothing to search for.
func TestProcessExplainsAReasonlessFailure(t *testing.T) {
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v1","request_id":"dlv_test","ok":false,"retryable":true}\n'`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.True(t, outcome.Retryable)
	assert.NotEmpty(t, outcome.Reason, "a failure must always carry a reason")
}

// TestProcessPrefersTheAdaptorReason proves the adaptor's own explanation is kept
// when it gives one, because it is the most specific description available.
func TestProcessPrefersTheAdaptorReason(t *testing.T) {
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v1","request_id":"dlv_test","ok":false,"retryable":false,"reason":"url is not reachable"}\n'
echo "chatter on stderr" >&2`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable, "the adaptor decides whether a retry can help")
	assert.Equal(t, "url is not reachable", outcome.Reason)
}

// TestProcessRejectsAMissingRequest proves a nil request is reported rather than
// panicking, because the delivery worker must be able to record the failure.
func TestProcessRejectsAMissingRequest(t *testing.T) {
	process := adaptors.NewProcess("/bin/true", 5*time.Second)

	outcome := process.Run(context.Background(), nil)

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "request is missing")
}

// TestProcessWithoutABinary proves an unconfigured kind is a permanent failure,
// because the same child would be missing on every retry.
func TestProcessWithoutABinary(t *testing.T) {
	process := adaptors.NewProcess("  ", 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
	assert.Contains(t, outcome.Reason, "no adaptor binary")
}

// TestProcessRejectsAnUnencodableRequest proves a request that cannot be written
// is reported before the child is even consulted.
func TestProcessRejectsAnUnencodableRequest(t *testing.T) {
	process := adaptors.NewProcess("/bin/true", 5*time.Second)
	request := testRequest()
	request.Payload = json.RawMessage("not json")

	outcome := process.Run(context.Background(), request)

	assert.False(t, outcome.Delivered)
	assert.False(t, outcome.Retryable)
}

// TestProcessTimeoutKillsTheWholeProcessGroup proves a timed-out adaptor cannot
// leave work running behind the service.
//
// The fake adaptor spawns a grandchild and then hangs. Killing only the direct
// child would reap the shell but leave the grandchild alive, so every timeout
// would accumulate an orphan until the host ran out of processes. The test
// therefore checks for the grandchild itself rather than trusting the driver's
// exit status, which reports a timeout either way.
func TestProcessTimeoutKillsTheWholeProcessGroup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process groups are a POSIX concept")
	}

	pidFile := filepath.Join(t.TempDir(), "grandchild.pid")
	// The grandchild must not inherit the driver's pipes. If it held stdout open,
	// cmd.Wait would block until the grandchild exited on its own, so the test
	// would wait out the sleep and then find no survivor either way. Detaching
	// its stdio makes the assertion about the kill, not about pipe inheritance.
	script := fakeAdaptorScript(t, fmt.Sprintf(
		"sleep 300 </dev/null >/dev/null 2>&1 & echo $! > %s\nwait\n", pidFile))

	process := adaptors.NewProcess(script, 500*time.Millisecond)
	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered, "a hanging adaptor must not report delivered")
	assert.True(t, outcome.Retryable, "a timeout is a transient failure")

	// Poll briefly so the assertion is about the driver's behaviour rather than
	// about scheduling luck.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if !grandchildAlive(pidFile) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("grandchild %q survived the timeout; the driver killed only the child",
		strings.TrimSpace(readFileOrEmpty(pidFile)))
}

// grandchildAlive reports whether the pid recorded in path is still running.
func grandchildAlive(pidFile string) bool {
	pid, err := strconv.Atoi(strings.TrimSpace(readFileOrEmpty(pidFile)))
	if err != nil || pid <= 0 {
		return false
	}
	// Signal 0 performs the existence check without disturbing the process.
	return syscall.Kill(pid, 0) == nil
}

// readFileOrEmpty reads path, returning an empty string when it is absent.
func readFileOrEmpty(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return string(data)
}

// TestProcessCarriesTheResultOnSuccess proves the result an adaptor reports
// reaches the outcome, because the delivery record is the only place it can be
// read from afterwards.
func TestProcessCarriesTheResultOnSuccess(t *testing.T) {
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v1","request_id":"dlv_test","ok":true,"result":"ticket-4711"}\n'`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.True(t, outcome.Delivered)
	assert.Equal(t, "ticket-4711", outcome.Result)
}

// TestProcessCarriesTheResultOnFailure proves a failed attempt still reports what
// the adaptor produced, because that is the evidence of how far it got.
func TestProcessCarriesTheResultOnFailure(t *testing.T) {
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v1","request_id":"dlv_test","ok":false,"retryable":false,"reason":"exit status 4","result":"partial work"}\n'`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.False(t, outcome.Delivered)
	assert.Equal(t, "partial work", outcome.Result)
}

// TestProcessBoundsTheResult proves an oversized result is cut to the bound
// rather than stored whole, because an unbounded value would grow the row and
// every response that lists a delivery.
func TestProcessBoundsTheResult(t *testing.T) {
	oversized := strings.Repeat("x", adaptors.MaxResultBytes+100)
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v1","request_id":"dlv_test","ok":true,"result":"`+oversized+`"}\n'`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.True(t, outcome.Delivered)
	assert.Len(t, outcome.Result, adaptors.MaxResultBytes)
}

// TestProcessReplacesInvalidUTF8InTheResult proves invalid bytes are replaced
// rather than stored, because the column is text and PostgreSQL refuses invalid
// UTF-8, which would turn a recorded outcome into a failed write.
func TestProcessReplacesInvalidUTF8InTheResult(t *testing.T) {
	binary := fakeAdaptorScript(t, `read -r line
printf '{"protocol":"event_hub.action.v1","request_id":"dlv_test","ok":true,"result":"bad \377 byte"}\n'`)
	process := adaptors.NewProcess(binary, 5*time.Second)

	outcome := process.Run(context.Background(), testRequest())

	assert.True(t, outcome.Delivered)
	assert.True(t, utf8.ValidString(outcome.Result), "the result must be valid UTF-8")
	assert.Contains(t, outcome.Result, "bad")
}

// TestDecodeResponseTruncatesTheResultRuneSafely proves the bound never splits a
// multi-byte character, because a split character leaves invalid UTF-8 that the
// database refuses to store.
func TestDecodeResponseTruncatesTheResultRuneSafely(t *testing.T) {
	// Three-byte characters make the bound land inside a character when the cut
	// is not rune-aware.
	value := strings.Repeat("\u4e2d", adaptors.MaxResultBytes)
	line := []byte(`{"protocol":"event_hub.action.v1","request_id":"dlv_test","ok":true,"result":"` + value + `"}`)

	response, err := adaptors.DecodeResponse(line, "dlv_test")
	require.NoError(t, err)
	assert.LessOrEqual(t, len(response.Result), adaptors.MaxResultBytes)
	assert.True(t, utf8.ValidString(response.Result), "the truncated result must be valid UTF-8")
}
