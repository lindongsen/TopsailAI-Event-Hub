// Tests that drive the built binary over the action protocol.
//
// The tests in main_test.go call handle() directly, which proves the behaviour
// but not the wire: a binary that read the wrong stream, wrote a second line to
// stdout, or exited without answering would still pass them. These tests compile
// the adaptor and speak to it the way Event Hub does — one JSON request line on
// stdin, one JSON response line on stdout — so the contract is proved inside this
// project rather than only by Event Hub's integration suite.
//
// The binary is built into t.TempDir(), which the test framework removes, so no
// artifact is left in the repository.
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"eventhub/adaptorprotocol/protocol"
)

// buildBinary compiles the adaptor into a temporary directory and returns the
// path of the binary.
//
// It is skipped in -short mode because it invokes the Go toolchain and starts a
// process, the same reason the service's end-to-end build check is skipped.
func buildBinary(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("skipping the binary protocol check in short mode")
	}

	moduleRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatalf("resolve the adaptor module root: %v", err)
	}

	binary := filepath.Join(t.TempDir(), "event-hub-adaptor-email")
	build := exec.Command("go", "build", "-o", binary, "./cmd/...")
	build.Dir = moduleRoot
	build.Env = append(os.Environ(), "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build the adaptor: %v\n%s", err, out)
	}
	return binary
}

// accountEnv returns the environment a deployment sets for the mailbox account.
//
// The environment is built from nothing rather than inherited, so a variable in
// the developer's shell cannot make a test pass: the adaptor must read exactly
// these names and nothing else.
func accountEnv(extra ...string) []string {
	env := []string{
		SMTPHostEnv + "=127.0.0.1",
		FromEnv + "=event-hub@example.test",
		TLSModeEnv + "=" + TLSModeNone,
	}
	return append(env, extra...)
}

// runBinary runs the adaptor with one request line on stdin.
//
// It returns stdout, stderr, and the exit code. A non-zero exit is a result the
// caller asserts on rather than a test failure, because refusing to start is one
// of the behaviours under test.
func runBinary(t *testing.T, binary string, env []string, request []byte) (string, string, int) {
	t.Helper()

	cmd := exec.Command(binary)
	cmd.Env = env
	cmd.Stdin = bytes.NewReader(request)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	code := 0
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run the adaptor: %v", err)
		}
		code = exitErr.ExitCode()
	}
	return stdout.String(), stderr.String(), code
}

// decodeSingleResponse asserts stdout holds exactly one response line and decodes
// it with the same strict decoder Event Hub uses.
func decodeSingleResponse(t *testing.T, stdout string, requestID string) *protocol.Response {
	t.Helper()

	if got := strings.Count(stdout, "\n"); got != 1 {
		t.Fatalf("stdout must hold exactly one response line, got %d newline(s): %q", got, stdout)
	}
	response, err := protocol.DecodeResponse([]byte(stdout), requestID)
	if err != nil {
		t.Fatalf("decode the response: %v\nstdout: %q", err, stdout)
	}
	return response
}

// TestBinaryAnswersValidateOverTheWire proves the built binary reads one request
// from stdin and writes one response to stdout.
func TestBinaryAnswersValidateOverTheWire(t *testing.T) {
	binary := buildBinary(t)

	request := &protocol.Request{
		Protocol:  protocol.ProtocolVersion,
		Action:    protocol.ActionValidate,
		RequestID: "req_validate",
		Channel: protocol.ChannelRef{
			Kind:   "email",
			Name:   "oncall",
			Config: map[string]string{ConfigKeyTo: "oncall@example.test"},
		},
	}
	line, err := protocol.EncodeRequest(request)
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}

	stdout, stderr, code := runBinary(t, binary, accountEnv(), line)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %q", code, stderr)
	}
	if stderr != "" {
		t.Errorf("stderr = %q, want empty", stderr)
	}

	response := decodeSingleResponse(t, stdout, request.RequestID)
	if !response.Ok {
		t.Errorf("ok = false, reason = %q", response.Reason)
	}
}

// TestBinarySendsTheMessageOverTheWire proves the built binary performs a
// delivery: the request arrives on stdin, the message reaches the SMTP server,
// and the server's reply comes back as the result.
func TestBinarySendsTheMessageOverTheWire(t *testing.T) {
	binary := buildBinary(t)
	server := newFakeServer(t)

	request := executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`)
	request.RequestID = "req_execute"
	line, err := protocol.EncodeRequest(request)
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}

	env := accountEnv(fmt.Sprintf("%s=%d", SMTPPortEnv, server.port()))
	stdout, stderr, code := runBinary(t, binary, env, line)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %q", code, stderr)
	}

	response := decodeSingleResponse(t, stdout, request.RequestID)
	if !response.Ok {
		t.Fatalf("ok = false, reason = %q", response.Reason)
	}
	if !strings.Contains(response.Result, "250 2.0.0 message accepted") {
		t.Errorf("result = %q, want the server's reply", response.Result)
	}
	if message := server.received(); !strings.Contains(message, "Subject: event_hub: risk.delete") {
		t.Errorf("the message did not reach the server: %q", message)
	}
}

// TestBinaryRefusesToStartWithoutAnAccount proves a deployment that names no SMTP
// server fails loudly: the binary writes the reason to stderr and exits non-zero
// without writing a response, which is what Event Hub reports as a broken adaptor
// at channel creation.
func TestBinaryRefusesToStartWithoutAnAccount(t *testing.T) {
	binary := buildBinary(t)

	request := &protocol.Request{
		Protocol:  protocol.ProtocolVersion,
		Action:    protocol.ActionValidate,
		RequestID: "req_no_account",
		Channel:   channelWith("oncall@example.test"),
	}
	line, err := protocol.EncodeRequest(request)
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}

	// The sender is set and the host is not, so the failure names the host.
	stdout, stderr, code := runBinary(t, binary, []string{FromEnv + "=event-hub@example.test"}, line)
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero; stdout: %q", stdout)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty: no request identifier can be echoed", stdout)
	}
	if !strings.Contains(stderr, SMTPHostEnv+" is required") {
		t.Errorf("stderr = %q, want it to name %s", stderr, SMTPHostEnv)
	}
}

// TestBinaryRejectsAnUnknownAction proves an action the adaptor does not know is
// answered through the protocol rather than by exiting, so Event Hub records a
// permanent failure with a reason instead of a broken adaptor.
func TestBinaryRejectsAnUnknownAction(t *testing.T) {
	binary := buildBinary(t)

	request := &protocol.Request{
		Protocol:  protocol.ProtocolVersion,
		Action:    "bogus",
		RequestID: "req_unknown",
		Channel:   channelWith("oncall@example.test"),
	}
	line, err := protocol.EncodeRequest(request)
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}

	stdout, stderr, code := runBinary(t, binary, accountEnv(), line)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %q", code, stderr)
	}

	response := decodeSingleResponse(t, stdout, request.RequestID)
	if response.Ok {
		t.Errorf("ok = true, want false")
	}
	if response.Retryable {
		t.Errorf("retryable = true, want false: retrying cannot change the action")
	}
	if !strings.Contains(response.Reason, "unsupported action") {
		t.Errorf("reason = %q, want it to name the unsupported action", response.Reason)
	}
}

// TestBinaryRefusesARequestFromAnotherProtocolVersion proves a request that
// states a different contract version is refused before any action runs, so an
// adaptor built against another contract fails loudly.
func TestBinaryRefusesARequestFromAnotherProtocolVersion(t *testing.T) {
	binary := buildBinary(t)

	request := &protocol.Request{
		Protocol:  "event_hub.action.v0",
		Action:    protocol.ActionValidate,
		RequestID: "req_old_protocol",
		Channel:   channelWith("oncall@example.test"),
	}
	line, err := protocol.EncodeRequest(request)
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}

	stdout, stderr, code := runBinary(t, binary, accountEnv(), line)
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero; stdout: %q", stdout)
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, "protocol") {
		t.Errorf("stderr = %q, want it to name the protocol", stderr)
	}
}

// TestBinaryRefusesAChannelThatNamesTheAccount proves the account rule holds at
// the wire: a channel whose config names an SMTP host is refused with a reason
// naming the key, so the caller learns the account is deployment configuration.
func TestBinaryRefusesAChannelThatNamesTheAccount(t *testing.T) {
	binary := buildBinary(t)

	request := &protocol.Request{
		Protocol:  protocol.ProtocolVersion,
		Action:    protocol.ActionValidate,
		RequestID: "req_account_key",
		Channel: protocol.ChannelRef{
			Kind: "email",
			Name: "oncall",
			Config: map[string]string{
				ConfigKeyTo: "oncall@example.test",
				"smtp_host": "smtp.example.test",
			},
		},
	}
	line, err := protocol.EncodeRequest(request)
	if err != nil {
		t.Fatalf("encode the request: %v", err)
	}

	stdout, stderr, code := runBinary(t, binary, accountEnv(), line)
	if code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %q", code, stderr)
	}

	response := decodeSingleResponse(t, stdout, request.RequestID)
	if response.Ok {
		t.Errorf("ok = true, want false")
	}
	if !strings.Contains(response.Reason, "smtp_host") {
		t.Errorf("reason = %q, want it to name the key", response.Reason)
	}
}
