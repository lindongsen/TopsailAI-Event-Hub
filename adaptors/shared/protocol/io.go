package protocol

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// stdinReader and stdoutWriter are the process streams the adaptor speaks over.
//
// They are variables rather than direct uses of os.Stdin and os.Stdout so a test
// can drive the protocol without spawning a process. Nothing in an adaptor
// reassigns them, so in production they are always the real streams.
var (
	stdinReader  io.Reader = os.Stdin
	stdoutWriter io.Writer = os.Stdout
)

// ReadRequest reads exactly one request line from stdin.
//
// It is the counterpart of EncodeRequest and lives here so every adaptor frames
// its input the same way. The read is bounded by MaxResponseBytes, so a peer that
// never emits a newline cannot grow the adaptor's memory without limit.
func ReadRequest() (*Request, error) {
	reader := bufio.NewReaderSize(stdinReader, MaxResponseBytes)

	line, err := reader.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return nil, fmt.Errorf("read request: %w", err)
	}

	var request Request
	if err := json.Unmarshal(line, &request); err != nil {
		return nil, fmt.Errorf("request is not valid JSON: %w", err)
	}
	if got := strings.TrimSpace(request.Protocol); got != ProtocolVersion {
		return nil, fmt.Errorf("request protocol is %q, want %q", got, ProtocolVersion)
	}
	return &request, nil
}
