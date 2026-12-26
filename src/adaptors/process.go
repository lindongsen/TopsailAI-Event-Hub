package adaptors

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"

	"event_hub/src/models"
)

// MaxStderrBytes bounds how much of an adaptor's diagnostics is retained.
//
// The tail is attached to a failure reason, because an adaptor that exits without
// explaining itself is otherwise undebuggable. The bound is what keeps a chatty
// adaptor from growing the service's memory.
const MaxStderrBytes = 4096

// Process drives one adaptor as a one-shot child process.
//
// It owns the entire child lifecycle: spawn, bounded read, group termination, and
// outcome classification. The caller supplies a binary path and a request and
// receives an outcome; it never sees a file descriptor or a signal.
type Process struct {
	// Binary is the adaptor executable path.
	Binary string
	// Timeout bounds one action. It is enforced here rather than trusted to the
	// child, because a deadline the child is free to ignore is not a deadline.
	Timeout time.Duration
}

// NewProcess builds a driver for one adaptor binary.
func NewProcess(binary string, timeout time.Duration) *Process {
	return &Process{Binary: binary, Timeout: timeout}
}

// Run performs one action and classifies the result.
//
// Every path returns an outcome rather than an error. A failure to run the
// adaptor is a delivery failure with a classification, not a programming error in
// the caller: the delivery service must be able to record it, retry it, or give
// up on it exactly as it would a destination that refused the payload.
func (p *Process) Run(ctx context.Context, request *Request) models.DeliveryOutcome {
	if p == nil || strings.TrimSpace(p.Binary) == "" {
		return models.DeliveryOutcome{
			Retryable: false,
			Reason:    "no adaptor binary is configured for this channel kind",
		}
	}
	if request == nil {
		return models.DeliveryOutcome{Retryable: false, Reason: "request is missing"}
	}

	timeout := p.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}

	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := newAdaptorCommand(runCtx, p.Binary)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return models.DeliveryOutcome{Retryable: false, Reason: fmt.Sprintf("open adaptor stdin: %v", err)}
	}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return models.DeliveryOutcome{Retryable: false, Reason: fmt.Sprintf("open adaptor stdout: %v", err)}
	}

	// stderr is drained concurrently. A child that fills the pipe buffer and
	// blocks would otherwise deadlock against a parent that is waiting for it to
	// finish, and the deadlock would only end at the timeout.
	stderr := &boundedBuffer{limit: MaxStderrBytes}
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return models.DeliveryOutcome{
			Retryable: false,
			Reason:    fmt.Sprintf("start adaptor %q: %v", p.Binary, err),
		}
	}

	// The process group is terminated on every path, including the success path.
	// An adaptor that forgets to exit would otherwise leak one process per
	// delivery, and a timeout that killed only the direct child would leave the
	// adaptor's own children running as orphans.
	defer terminateProcess(cmd)

	// The request is written before the response is read. An adaptor reads its
	// stdin first, so reading first would block the parent while the child waits
	// for input that never arrives, and the deadlock would only end at the
	// timeout.
	payload, encodeErr := EncodeRequest(request)
	if encodeErr == nil {
		if _, writeErr := stdin.Write(payload); writeErr != nil {
			// A broken pipe here means the child died before reading the
			// request. It is reported as a permanent failure, because the same
			// child would refuse again.
			_ = stdin.Close()
			return models.DeliveryOutcome{
				Retryable: false,
				Reason:    fmt.Sprintf("write request to adaptor: %v", writeErr),
			}
		}
	}
	// stdin is closed so the adaptor sees end of input and can finish.
	_ = stdin.Close()

	if encodeErr != nil {
		return models.DeliveryOutcome{Retryable: false, Reason: encodeErr.Error()}
	}

	line, readErr := readResponseLine(runCtx, stdout)

	if errors.Is(readErr, context.DeadlineExceeded) {
		return models.DeliveryOutcome{
			Retryable: true,
			Reason:    fmt.Sprintf("adaptor %q did not answer within %s", p.Binary, timeout),
		}
	}
	if readErr != nil {
		// A child that produced no readable response is broken rather than
		// transient. Its exit status and stderr tail are the only evidence, so
		// both are attached.
		return models.DeliveryOutcome{
			Retryable: false,
			Reason:    describeUnreadableResponse(p.Binary, readErr, stderr, cmd),
		}
	}

	response, decodeErr := DecodeResponse(line, request.RequestID)
	if decodeErr != nil {
		return models.DeliveryOutcome{Retryable: false, Reason: decodeErr.Error()}
	}

	if response.Ok {
		return models.DeliveryOutcome{Delivered: true, Result: response.Result}
	}
	return models.DeliveryOutcome{
		Retryable: response.Retryable,
		Reason:    failureReason(response.Reason, stderr),
		Result:    response.Result,
	}
}

// readResponseLine reads exactly one line from the adaptor's stdout.
//
// The read runs in its own goroutine so the context deadline can interrupt it. A
// blocking read cannot be cancelled directly, and without the goroutine a child
// that never writes would hold the worker until the process was killed.
func readResponseLine(ctx context.Context, reader io.Reader) ([]byte, error) {
	type result struct {
		line []byte
		err  error
	}

	// The scanner is bounded by MaxResponseBytes, so a child that never emits a
	// newline cannot grow the buffer without limit.
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 4096), MaxResponseBytes)

	done := make(chan result, 1)
	go func() {
		if scanner.Scan() {
			done <- result{line: scanner.Bytes(), err: nil}
			return
		}
		err := scanner.Err()
		if err == nil {
			err = errors.New("adaptor closed stdout without a response")
		}
		done <- result{line: nil, err: err}
	}()

	select {
	case outcome := <-done:
		return outcome.line, outcome.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// failureReason returns the reason to store for a failed action.
//
// The adaptor's own reason is preferred because it is the most specific
// description available. When the adaptor gave none, its stderr tail is used, so
// a silent failure is still diagnosable.
func failureReason(adaptorReason string, stderr *boundedBuffer) string {
	if trimmed := strings.TrimSpace(adaptorReason); trimmed != "" {
		return trimmed
	}
	if tail := strings.TrimSpace(stderr.String()); tail != "" {
		return fmt.Sprintf("adaptor reported failure without a reason: %s", tail)
	}
	return "adaptor reported failure without a reason"
}

// describeUnreadableResponse builds the reason for a child that produced no
// usable response.
//
// The exit status and the stderr tail are attached because they are the only
// evidence available: a child that wrote nothing has told the service nothing,
// and a reason of "no response" alone would send an operator looking in the
// wrong place.
func describeUnreadableResponse(binary string, readErr error, stderr *boundedBuffer, cmd *exec.Cmd) string {
	reason := fmt.Sprintf("adaptor %q produced no response: %v", binary, readErr)
	if cmd != nil && cmd.ProcessState != nil && cmd.ProcessState.Exited() {
		reason = fmt.Sprintf("%s (exit status %d)", reason, cmd.ProcessState.ExitCode())
	}
	if tail := strings.TrimSpace(stderr.String()); tail != "" {
		reason = fmt.Sprintf("%s; stderr: %s", reason, tail)
	}
	return reason
}

// boundedBuffer collects at most limit bytes and keeps the tail.
//
// The tail is kept rather than the head because a diagnostic ends with the
// failure, and a head-only buffer would show the startup chatter instead.
type boundedBuffer struct {
	limit int
	buf   []byte
}

// Write appends to the buffer, dropping the oldest bytes once the limit is
// reached.
func (b *boundedBuffer) Write(p []byte) (int, error) {
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.limit {
		// The slice is resliced rather than copied on every write, so a chatty
		// child costs one allocation per overflow rather than one per byte.
		b.buf = b.buf[len(b.buf)-b.limit:]
	}
	return len(p), nil
}

// String returns the retained bytes.
func (b *boundedBuffer) String() string {
	return string(b.buf)
}
