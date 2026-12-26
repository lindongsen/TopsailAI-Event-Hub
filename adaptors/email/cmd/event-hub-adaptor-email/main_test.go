// Tests for the email adaptor.
//
// The mailbox account is deployment configuration, not caller configuration: a
// channel that could name an SMTP host or a password would let any caller with
// channel-create permission send mail through an account of its choosing and
// would store the credential in a row the API returns. These tests assert that the
// account comes from the environment, that a channel may only choose recipients
// and content, and that a credential never reaches a failure reason.
//
// The SMTP conversation is driven against a fake server written here rather than
// against a real mail provider, so the suite runs offline and asserts the exact
// commands the adaptor sends.
package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/mail"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"eventhub/adaptorprotocol/protocol"
)

// fakeServer is a minimal SMTP server that records what the adaptor sent.
//
// It speaks just enough of the protocol for one message: greeting, EHLO, AUTH
// PLAIN, MAIL, RCPT, DATA, and QUIT. Each reply is configurable so a test can
// make the server refuse a recipient, reject the credential, or answer with a
// temporary failure.
type fakeServer struct {
	listener net.Listener

	// authReply is the reply to AUTH PLAIN. An empty value accepts the credential.
	authReply string

	// rcptReply is the reply to RCPT TO. An empty value accepts the recipient.
	rcptReply string

	// dataReply is the reply to the end of DATA. An empty value accepts the message.
	dataReply string

	// mailReply is the reply to MAIL FROM. An empty value accepts the sender.
	mailReply string

	mu       sync.Mutex
	commands []string
	message  string
}

// newFakeServer starts a server on a loopback port and stops it when the test ends.
func newFakeServer(t *testing.T) *fakeServer {
	t.Helper()

	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	server := &fakeServer{listener: listener}
	go server.serve()
	t.Cleanup(func() { _ = listener.Close() })
	return server
}

// port returns the port the server listens on.
func (s *fakeServer) port() int {
	return s.listener.Addr().(*net.TCPAddr).Port
}

// recorded returns the commands the adaptor sent, in order.
func (s *fakeServer) recorded() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string{}, s.commands...)
}

// received returns the message body the adaptor sent.
func (s *fakeServer) received() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.message
}

// serve accepts one connection at a time and speaks the SMTP dialogue.
func (s *fakeServer) serve() {
	for {
		conn, err := s.listener.Accept()
		if err != nil {
			return
		}
		s.handle(conn)
		_ = conn.Close()
	}
}

// handle runs one SMTP session.
func (s *fakeServer) handle(conn net.Conn) {
	reader := bufio.NewReader(conn)
	write := func(line string) {
		_, _ = conn.Write([]byte(line + "\r\n"))
	}

	write("220 fake ESMTP")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		trimmed := strings.TrimRight(line, "\r\n")
		s.mu.Lock()
		s.commands = append(s.commands, trimmed)
		s.mu.Unlock()

		upper := strings.ToUpper(trimmed)
		switch {
		case strings.HasPrefix(upper, "EHLO"):
			write("250-fake")
			write("250 AUTH PLAIN")
		case strings.HasPrefix(upper, "HELO"):
			write("250 fake")
		case strings.HasPrefix(upper, "AUTH PLAIN"):
			if s.authReply != "" {
				write(s.authReply)
				continue
			}
			write("235 2.7.0 authentication succeeded")
		case strings.HasPrefix(upper, "MAIL FROM"):
			if s.mailReply != "" {
				write(s.mailReply)
				continue
			}
			write("250 2.1.0 sender accepted")
		case strings.HasPrefix(upper, "RCPT TO"):
			if s.rcptReply != "" {
				write(s.rcptReply)
				continue
			}
			write("250 2.1.5 recipient accepted")
		case strings.HasPrefix(upper, "DATA"):
			write("354 end data with <CR><LF>.<CR><LF>")
			body, err := readData(reader)
			if err != nil {
				return
			}
			s.mu.Lock()
			s.message = body
			s.mu.Unlock()
			if s.dataReply != "" {
				write(s.dataReply)
				continue
			}
			write("250 2.0.0 message accepted")
		case strings.HasPrefix(upper, "QUIT"):
			write("221 2.0.0 bye")
			return
		default:
			write("500 5.5.1 unrecognised command")
		}
	}
}

// readData reads a message body up to the terminating dot line.
func readData(reader *bufio.Reader) (string, error) {
	var builder strings.Builder
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return "", err
		}
		if strings.TrimRight(line, "\r\n") == "." {
			return builder.String(), nil
		}
		builder.WriteString(line)
	}
}

// mustAddress parses an address or fails the test.
func mustAddress(raw string) *mail.Address {
	parsed, err := parseSender(raw)
	if err != nil {
		panic(err)
	}
	return parsed
}

// settingsFor returns a settings value pointing at the fake server.
func settingsFor(server *fakeServer) *settings {
	return &settings{
		host:    "127.0.0.1",
		port:    server.port(),
		from:    mustAddress("event-hub@example.test"),
		tlsMode: TLSModeNone,
	}
}

// channelWith returns an email channel naming the given recipients.
func channelWith(to string) protocol.ChannelRef {
	return protocol.ChannelRef{
		Kind:   "email",
		Config: map[string]string{ConfigKeyTo: to},
	}
}

// executeRequest builds an execute request for a channel and a payload.
func executeRequest(channel protocol.ChannelRef, payload string) *protocol.Request {
	return &protocol.Request{
		Protocol:  protocol.ProtocolVersion,
		Action:    protocol.ActionExecute,
		RequestID: "dlv_test",
		Channel:   channel,
		Payload:   []byte(payload),
		TimeoutMs: 5000,
	}
}

// TestLoadSettingsRequiresTheHost asserts a deployment that names no SMTP server
// refuses to start, because a sender with no server fails at the first delivery.
func TestLoadSettingsRequiresTheHost(t *testing.T) {
	t.Setenv(SMTPHostEnv, "")
	t.Setenv(FromEnv, "event-hub@example.test")

	loaded, err := loadSettings()
	if err == nil {
		t.Fatalf("loadSettings() = %+v, want rejection of a missing host", loaded)
	}
	if !strings.Contains(err.Error(), SMTPHostEnv) {
		t.Fatalf("loadSettings() error %q does not name %s", err, SMTPHostEnv)
	}
}

// TestLoadSettingsRequiresTheSender asserts a deployment that names no sender
// refuses to start, because the address becomes an SMTP envelope command.
func TestLoadSettingsRequiresTheSender(t *testing.T) {
	t.Setenv(SMTPHostEnv, "smtp.example.test")
	t.Setenv(FromEnv, "")

	loaded, err := loadSettings()
	if err == nil {
		t.Fatalf("loadSettings() = %+v, want rejection of a missing sender", loaded)
	}
	if !strings.Contains(err.Error(), FromEnv) {
		t.Fatalf("loadSettings() error %q does not name %s", err, FromEnv)
	}
}

// TestLoadSettingsRejectsAnInvalidSender asserts a sender that is not an address
// is refused at startup rather than at the first delivery.
func TestLoadSettingsRejectsAnInvalidSender(t *testing.T) {
	t.Setenv(SMTPHostEnv, "smtp.example.test")
	t.Setenv(FromEnv, "not-an-address")

	if loaded, err := loadSettings(); err == nil {
		t.Fatalf("loadSettings() = %+v, want rejection of an invalid sender", loaded)
	}
}

// TestLoadSettingsRejectsALineBreakInTheSender asserts a sender carrying a line
// break is refused, because it would inject a header into every message.
func TestLoadSettingsRejectsALineBreakInTheSender(t *testing.T) {
	t.Setenv(SMTPHostEnv, "smtp.example.test")
	t.Setenv(FromEnv, "event-hub@example.test\r\nBcc: attacker@example.test")

	if loaded, err := loadSettings(); err == nil {
		t.Fatalf("loadSettings() = %+v, want rejection of a header injection", loaded)
	}
}

// TestLoadSettingsDefaultsToTheSubmissionPort asserts an unset port selects 587,
// which is the port that starts in plaintext and upgrades with STARTTLS.
func TestLoadSettingsDefaultsToTheSubmissionPort(t *testing.T) {
	t.Setenv(SMTPHostEnv, "smtp.example.test")
	t.Setenv(FromEnv, "event-hub@example.test")
	t.Setenv(SMTPPortEnv, "")
	t.Setenv(TLSModeEnv, "")

	loaded, err := loadSettings()
	if err != nil {
		t.Fatalf("loadSettings() failed: %v", err)
	}
	if loaded.port != defaultPort {
		t.Fatalf("loadSettings() port = %d, want %d", loaded.port, defaultPort)
	}
	if loaded.tlsMode != defaultTLSMode {
		t.Fatalf("loadSettings() tlsMode = %q, want %q", loaded.tlsMode, defaultTLSMode)
	}
}

// TestLoadSettingsRejectsAnInvalidPort asserts a port outside the TCP range is
// refused rather than passed to the dialer.
func TestLoadSettingsRejectsAnInvalidPort(t *testing.T) {
	cases := []string{"0", "70000", "abc", "-1"}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			t.Setenv(SMTPHostEnv, "smtp.example.test")
			t.Setenv(FromEnv, "event-hub@example.test")
			t.Setenv(SMTPPortEnv, raw)

			if loaded, err := loadSettings(); err == nil {
				t.Fatalf("loadSettings() = %+v, want rejection of port %q", loaded, raw)
			}
		})
	}
}

// TestLoadSettingsRejectsAnUnknownTLSMode asserts a typo in the TLS mode refuses
// startup rather than silently sending in plaintext.
func TestLoadSettingsRejectsAnUnknownTLSMode(t *testing.T) {
	t.Setenv(SMTPHostEnv, "smtp.example.test")
	t.Setenv(FromEnv, "event-hub@example.test")
	t.Setenv(TLSModeEnv, "ssl")

	if loaded, err := loadSettings(); err == nil {
		t.Fatalf("loadSettings() = %+v, want rejection of an unknown TLS mode", loaded)
	}
}

// TestLoadSettingsRejectsPlaintextToARemoteHost asserts the plaintext mode is
// accepted only for a loopback server, because a credential sent in plaintext to
// another host is readable by anything on the path.
func TestLoadSettingsRejectsPlaintextToARemoteHost(t *testing.T) {
	t.Setenv(SMTPHostEnv, "smtp.example.test")
	t.Setenv(FromEnv, "event-hub@example.test")
	t.Setenv(TLSModeEnv, TLSModeNone)

	loaded, err := loadSettings()
	if err == nil {
		t.Fatalf("loadSettings() = %+v, want rejection of plaintext to a remote host", loaded)
	}
	if !strings.Contains(err.Error(), TLSModeEnv) {
		t.Fatalf("loadSettings() error %q does not name %s", err, TLSModeEnv)
	}
}

// TestLoadSettingsAcceptsPlaintextToALoopbackHost asserts a local relay may be
// used without TLS, which is how a test or a host-local relay is configured.
func TestLoadSettingsAcceptsPlaintextToALoopbackHost(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "localhost", "::1"} {
		t.Run(host, func(t *testing.T) {
			t.Setenv(SMTPHostEnv, host)
			t.Setenv(FromEnv, "event-hub@example.test")
			t.Setenv(TLSModeEnv, TLSModeNone)

			if _, err := loadSettings(); err != nil {
				t.Fatalf("loadSettings() failed for %q: %v", host, err)
			}
		})
	}
}

// TestLoadSettingsRejectsAHalfConfiguredAccount asserts a username without a
// password, or a password without a username, refuses startup rather than
// attempting an authentication that cannot succeed.
func TestLoadSettingsRejectsAHalfConfiguredAccount(t *testing.T) {
	cases := map[string][2]string{
		"username only": {SMTPUsernameEnv, SMTPPasswordEnv},
		"password only": {SMTPPasswordEnv, SMTPUsernameEnv},
	}
	for name, pair := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv(SMTPHostEnv, "smtp.example.test")
			t.Setenv(FromEnv, "event-hub@example.test")
			t.Setenv(pair[0], "value")
			t.Setenv(pair[1], "")

			if loaded, err := loadSettings(); err == nil {
				t.Fatalf("loadSettings() = %+v, want rejection of a half-configured account", loaded)
			}
		})
	}
}

// TestRecipientsRejectsAnInvalidAddress asserts a recipient that is not an
// address is refused at channel creation rather than at delivery time.
func TestRecipientsRejectsAnInvalidAddress(t *testing.T) {
	cases := []string{"not-an-address", "a@example.test, bad", "@example.test"}
	for _, raw := range cases {
		t.Run(raw, func(t *testing.T) {
			if got, err := recipients(channelWith(raw), ConfigKeyTo, true); err == nil {
				t.Fatalf("recipients(%q) = %q, want rejection", raw, got)
			}
		})
	}
}

// TestRecipientsRejectsALineBreak asserts a recipient carrying a line break is
// refused, because it would inject a header into every message.
func TestRecipientsRejectsALineBreak(t *testing.T) {
	channel := channelWith("a@example.test\r\nBcc: attacker@example.test")

	if got, err := recipients(channel, ConfigKeyTo, true); err == nil {
		t.Fatalf("recipients() = %q, want rejection of a header injection", got)
	}
}

// TestRecipientsRejectsAnUnboundedFanOut asserts a channel cannot name more
// recipients than the bound, so one event cannot become an unbounded fan-out.
func TestRecipientsRejectsAnUnboundedFanOut(t *testing.T) {
	addresses := make([]string, maxRecipients+1)
	for index := range addresses {
		addresses[index] = fmt.Sprintf("user%d@example.test", index)
	}

	if got, err := recipients(channelWith(strings.Join(addresses, ",")), ConfigKeyTo, true); err == nil {
		t.Fatalf("recipients() = %d addresses, want rejection above %d", len(got), maxRecipients)
	}
}

// TestRecipientsAcceptsACommaSeparatedList asserts the list form is parsed into
// bare addresses, which is what the SMTP envelope commands carry.
func TestRecipientsAcceptsACommaSeparatedList(t *testing.T) {
	got, err := recipients(channelWith("a@example.test, B <b@example.test>"), ConfigKeyTo, true)
	if err != nil {
		t.Fatalf("recipients() failed: %v", err)
	}
	if len(got) != 2 || got[0] != "a@example.test" || got[1] != "b@example.test" {
		t.Fatalf("recipients() = %q, want the two bare addresses", got)
	}
}

// TestRecipientsRequiresTheToKey asserts a channel with no recipient is refused,
// because a message with no recipient cannot be sent.
func TestRecipientsRequiresTheToKey(t *testing.T) {
	if got, err := recipients(channelWith(""), ConfigKeyTo, true); err == nil {
		t.Fatalf("recipients() = %q, want rejection of an empty recipient list", got)
	}
}

// TestSubjectRejectsALineBreak asserts a subject carrying a line break is refused,
// because it would inject a header into every message.
func TestSubjectRejectsALineBreak(t *testing.T) {
	channel := protocol.ChannelRef{Config: map[string]string{
		ConfigKeySubject: "hello\r\nBcc: attacker@example.test",
	}}

	if got, err := subjectLine(channel); err == nil {
		t.Fatalf("subjectLine() = %q, want rejection of a header injection", got)
	}
}

// TestRequestTimeoutRejectsAFractionalValue asserts a fractional timeout is
// refused rather than truncated to a whole second the operator never wrote.
func TestRequestTimeoutRejectsAFractionalValue(t *testing.T) {
	channel := protocol.ChannelRef{Config: map[string]string{ConfigKeyTimeoutSeconds: "1.5"}}

	if got, err := requestTimeout(channel); err == nil {
		t.Fatalf("requestTimeout() = %s, want rejection of a fractional value", got)
	}
}

// TestRequestTimeoutDefaultsAndBounds asserts the default and the upper bound.
func TestRequestTimeoutDefaultsAndBounds(t *testing.T) {
	if got, err := requestTimeout(protocol.ChannelRef{}); err != nil || got != defaultTimeout {
		t.Fatalf("requestTimeout() = %s, %v, want %s", got, err, defaultTimeout)
	}
	over := protocol.ChannelRef{Config: map[string]string{
		ConfigKeyTimeoutSeconds: strconv.Itoa(int(maxTimeout/time.Second) + 1),
	}}
	if got, err := requestTimeout(over); err == nil {
		t.Fatalf("requestTimeout() = %s, want rejection above %s", got, maxTimeout)
	}
}

// TestValidateAcceptsAUsableChannel asserts a channel naming a recipient passes
// validation without any network call, because a valid channel must not be
// rejected while the mail server is down.
func TestValidateAcceptsAUsableChannel(t *testing.T) {
	loaded := &settings{host: "smtp.example.test", port: 587, from: mustAddress("event-hub@example.test"), tlsMode: TLSModeStartTLS}
	request := &protocol.Request{
		Protocol:  protocol.ProtocolVersion,
		Action:    protocol.ActionValidate,
		RequestID: "chan_test",
		Channel:   channelWith("oncall@example.test"),
	}

	response := handle(loaded, request)
	if !response.Ok {
		t.Fatalf("validate rejected a usable channel: %s", response.Reason)
	}
}

// TestValidateRejectsAChannelWithNoRecipient asserts a channel that could never
// send is refused at creation.
func TestValidateRejectsAChannelWithNoRecipient(t *testing.T) {
	loaded := &settings{host: "smtp.example.test", port: 587, from: mustAddress("event-hub@example.test"), tlsMode: TLSModeStartTLS}
	request := &protocol.Request{
		Protocol:  protocol.ProtocolVersion,
		Action:    protocol.ActionValidate,
		RequestID: "chan_test",
		Channel:   channelWith(""),
	}

	response := handle(loaded, request)
	if response.Ok {
		t.Fatalf("validate accepted a channel with no recipient")
	}
	if response.Retryable {
		t.Fatalf("validate reported a configuration error as retryable")
	}
}

// TestExecuteSendsTheMessage asserts a delivery reaches the server with the
// recipients, the sender, and the rendered body.
func TestExecuteSendsTheMessage(t *testing.T) {
	server := newFakeServer(t)
	loaded := settingsFor(server)

	channel := channelWith("oncall@example.test")
	channel.Config[ConfigKeySubject] = "risk delete"
	request := executeRequest(channel, `{"event_id":"evt_1","type":"risk.delete","source":"orders","labels":[{"key":"risk","value":"high"}]}`)

	response := handle(loaded, request)
	if !response.Ok {
		t.Fatalf("execute failed: %s", response.Reason)
	}

	joined := strings.Join(server.recorded(), "\n")
	for _, expected := range []string{
		"MAIL FROM:<event-hub@example.test>",
		"RCPT TO:<oncall@example.test>",
	} {
		if !strings.Contains(joined, expected) {
			t.Fatalf("the session did not carry %q:\n%s", expected, joined)
		}
	}

	message := server.received()
	for _, expected := range []string{
		"From: event-hub@example.test",
		"To: oncall@example.test",
		"Subject: risk delete",
		"event_id: evt_1",
		"risk=high",
	} {
		if !strings.Contains(message, expected) {
			t.Fatalf("the message did not carry %q:\n%s", expected, message)
		}
	}
}

// TestExecuteUsesTheEventTypeAsTheDefaultSubject asserts a channel that names no
// subject still produces a readable one.
func TestExecuteUsesTheEventTypeAsTheDefaultSubject(t *testing.T) {
	server := newFakeServer(t)
	loaded := settingsFor(server)

	request := executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete","subject":"order 42"}`)

	if response := handle(loaded, request); !response.Ok {
		t.Fatalf("execute failed: %s", response.Reason)
	}
	if message := server.received(); !strings.Contains(message, "Subject: event_hub: risk.delete - order 42") {
		t.Fatalf("the message did not carry the derived subject:\n%s", message)
	}
}

// TestExecuteAuthenticatesWithTheConfiguredAccount asserts the account from the
// environment is used, and that the password is sent as the AUTH PLAIN payload.
func TestExecuteAuthenticatesWithTheConfiguredAccount(t *testing.T) {
	server := newFakeServer(t)
	loaded := settingsFor(server)
	loaded.username = "mailer@example.test"
	loaded.password = "app-password"

	request := executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`)

	if response := handle(loaded, request); !response.Ok {
		t.Fatalf("execute failed: %s", response.Reason)
	}

	commands := server.recorded()
	auth := ""
	for _, command := range commands {
		if strings.HasPrefix(strings.ToUpper(command), "AUTH PLAIN") {
			auth = command
		}
	}
	if auth == "" {
		t.Fatalf("the session carried no AUTH command:\n%s", strings.Join(commands, "\n"))
	}

	encoded := strings.TrimSpace(strings.TrimPrefix(auth, "AUTH PLAIN "))
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("the AUTH payload is not base64: %v", err)
	}
	if !strings.Contains(string(decoded), "app-password") {
		t.Fatalf("the AUTH payload did not carry the configured password: %q", decoded)
	}
}

// TestExecuteReportsAPermanentFailureOnA5xxReply asserts a server that refuses
// the recipient marks the delivery dead, because the same message would be
// refused again.
func TestExecuteReportsAPermanentFailureOnA5xxReply(t *testing.T) {
	server := newFakeServer(t)
	server.rcptReply = "550 5.1.1 no such user"
	loaded := settingsFor(server)

	response := handle(loaded, executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`))

	if response.Ok {
		t.Fatalf("execute reported success although the recipient was refused")
	}
	if response.Retryable {
		t.Fatalf("a 5xx reply was reported retryable")
	}
	if !strings.Contains(response.Reason, "550") {
		t.Fatalf("the reason %q does not carry the server reply", response.Reason)
	}
}

// TestExecuteReportsARetryableFailureOnA4xxReply asserts a temporary refusal is
// retried, because the server may recover.
func TestExecuteReportsARetryableFailureOnA4xxReply(t *testing.T) {
	server := newFakeServer(t)
	server.dataReply = "451 4.3.0 try again later"
	loaded := settingsFor(server)

	response := handle(loaded, executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`))

	if response.Ok {
		t.Fatalf("execute reported success although the server refused the message")
	}
	if !response.Retryable {
		t.Fatalf("a 4xx reply was reported permanent")
	}
}

// TestExecuteReportsAPermanentFailureWhenTheCredentialIsRefused asserts a refused
// credential marks the delivery dead, because the account will not start
// accepting it between attempts.
func TestExecuteReportsAPermanentFailureWhenTheCredentialIsRefused(t *testing.T) {
	server := newFakeServer(t)
	server.authReply = "535 5.7.8 authentication credentials invalid"
	loaded := settingsFor(server)
	loaded.username = "mailer@example.test"
	loaded.password = "wrong-password"

	response := handle(loaded, executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`))

	if response.Ok {
		t.Fatalf("execute reported success although the credential was refused")
	}
	if response.Retryable {
		t.Fatalf("a refused credential was reported retryable")
	}
}

// TestExecuteNeverPutsThePasswordInTheReason asserts a credential never reaches
// the reason, which is stored in the delivery record and returned by the API.
func TestExecuteNeverPutsThePasswordInTheReason(t *testing.T) {
	server := newFakeServer(t)
	server.authReply = "535 5.7.8 authentication credentials invalid"
	loaded := settingsFor(server)
	loaded.username = "mailer@example.test"
	loaded.password = "super-secret-password"

	response := handle(loaded, executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`))

	if strings.Contains(response.Reason, "super-secret-password") {
		t.Fatalf("the reason leaked the password: %q", response.Reason)
	}
}

// TestScrubReplacesThePassword asserts the second line of defence removes the
// password from a diagnostic that quotes it.
func TestScrubReplacesThePassword(t *testing.T) {
	loaded := &settings{password: "super-secret-password"}

	got := scrub("server said: super-secret-password is wrong", loaded)

	if strings.Contains(got, "super-secret-password") {
		t.Fatalf("scrub() left the password in %q", got)
	}
	if !strings.Contains(got, maskedValue) {
		t.Fatalf("scrub() did not mark the removed value: %q", got)
	}
}

// TestExecuteReportsAPermanentFailureWhenStartTLSIsMissing asserts a server that
// does not offer STARTTLS marks the delivery dead, because it will not start
// offering it between attempts.
func TestExecuteReportsAPermanentFailureWhenStartTLSIsMissing(t *testing.T) {
	server := newFakeServer(t)
	loaded := settingsFor(server)
	loaded.tlsMode = TLSModeStartTLS

	response := handle(loaded, executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`))

	if response.Ok {
		t.Fatalf("execute reported success although STARTTLS was unavailable")
	}
	if response.Retryable {
		t.Fatalf("a missing STARTTLS was reported retryable")
	}
	if !strings.Contains(response.Reason, "STARTTLS") {
		t.Fatalf("the reason %q does not name STARTTLS", response.Reason)
	}
}

// TestExecuteReportsARetryableFailureWhenTheServerIsUnreachable asserts a
// connection that cannot be opened is retried, because the server may come back.
func TestExecuteReportsARetryableFailureWhenTheServerIsUnreachable(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()

	loaded := &settings{
		host:    "127.0.0.1",
		port:    port,
		from:    mustAddress("event-hub@example.test"),
		tlsMode: TLSModeNone,
	}

	response := handle(loaded, executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`))

	if response.Ok {
		t.Fatalf("execute reported success although the server was unreachable")
	}
	if !response.Retryable {
		t.Fatalf("an unreachable server was reported permanent")
	}
}

// TestExecuteHonoursTheRequestBudget asserts the attempt ends within the budget
// Event Hub allows, because that budget is what decides when the attempt ends.
func TestExecuteHonoursTheRequestBudget(t *testing.T) {
	// A listener that accepts the connection and never answers holds the session
	// until the deadline. The budget is one second, so the attempt must return
	// well before the channel's own ten-second default.
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
		}
	}()

	loaded := &settings{
		host:    "127.0.0.1",
		port:    listener.Addr().(*net.TCPAddr).Port,
		from:    mustAddress("event-hub@example.test"),
		tlsMode: TLSModeNone,
	}
	request := executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`)
	request.TimeoutMs = 1000

	started := time.Now()
	response := handle(loaded, request)
	elapsed := time.Since(started)

	if response.Ok {
		t.Fatalf("execute reported success although the server never answered")
	}
	if elapsed > 5*time.Second {
		t.Fatalf("the attempt took %s, want it bounded by the one-second budget", elapsed)
	}
}

// TestExecuteRejectsAChannelWithNoRecipient asserts an execute request for a
// channel that names no recipient fails permanently rather than sending nothing.
func TestExecuteRejectsAChannelWithNoRecipient(t *testing.T) {
	server := newFakeServer(t)
	loaded := settingsFor(server)

	response := handle(loaded, executeRequest(channelWith(""), `{"type":"risk.delete"}`))

	if response.Ok {
		t.Fatalf("execute reported success although the channel named no recipient")
	}
	if response.Retryable {
		t.Fatalf("a configuration error was reported retryable")
	}
}

// TestHandleRejectsAnUnknownAction asserts an unknown action fails permanently,
// because retrying cannot make the service ask a different question.
func TestHandleRejectsAnUnknownAction(t *testing.T) {
	loaded := &settings{host: "smtp.example.test", port: 587, from: mustAddress("event-hub@example.test"), tlsMode: TLSModeStartTLS}
	request := &protocol.Request{
		Protocol:  protocol.ProtocolVersion,
		Action:    "delete",
		RequestID: "dlv_test",
		Channel:   channelWith("oncall@example.test"),
	}

	response := handle(loaded, request)
	if response.Ok || response.Retryable {
		t.Fatalf("an unknown action was not reported as a permanent failure: %+v", response)
	}
}

// TestBuildMessageUsesCRLFAndEncodesTheSubject asserts the message uses the line
// endings SMTP requires and encodes a non-ASCII subject rather than sending raw
// bytes a server may reject.
func TestBuildMessageUsesCRLFAndEncodesTheSubject(t *testing.T) {
	loaded := &settings{from: mustAddress("event-hub@example.test")}
	channel := channelWith("oncall@example.test")
	channel.Config[ConfigKeySubject] = "风险操作"
	request := executeRequest(channel, `{"type":"risk.delete"}`)

	message, err := buildMessage(loaded, request, []string{"oncall@example.test"}, nil)
	if err != nil {
		t.Fatalf("buildMessage() failed: %v", err)
	}

	text := string(message)
	if strings.Contains(strings.ReplaceAll(text, "\r\n", ""), "\n") {
		t.Fatalf("the message carries a bare newline:\n%q", text)
	}
	if !strings.Contains(text, "Subject: =?UTF-8?") {
		t.Fatalf("the subject was not encoded:\n%s", text)
	}
	if !strings.HasSuffix(text, "\r\n") {
		t.Fatalf("the message does not end with CRLF")
	}
}

// TestNormaliseBodyBoundsAnOversizedBody asserts a body larger than the bound is
// truncated with a marker rather than sent whole.
func TestNormaliseBodyBoundsAnOversizedBody(t *testing.T) {
	body := strings.Repeat("x", maxBodyBytes*2)

	got := normaliseBody(body)

	if len(got) > maxBodyBytes+len("\r\n\r\n[truncated by event_hub email adaptor]\r\n") {
		t.Fatalf("normaliseBody() returned %d bytes, want it bounded", len(got))
	}
	if !strings.Contains(got, "truncated by event_hub email adaptor") {
		t.Fatalf("normaliseBody() did not mark the truncation")
	}
}

// TestExecuteSendsCcRecipients asserts a carbon-copy recipient reaches both the
// envelope and the header.
func TestExecuteSendsCcRecipients(t *testing.T) {
	server := newFakeServer(t)
	loaded := settingsFor(server)

	channel := channelWith("oncall@example.test")
	channel.Config[ConfigKeyCc] = "audit@example.test"
	request := executeRequest(channel, `{"type":"risk.delete"}`)

	if response := handle(loaded, request); !response.Ok {
		t.Fatalf("execute failed: %s", response.Reason)
	}

	joined := strings.Join(server.recorded(), "\n")
	if !strings.Contains(joined, "RCPT TO:<audit@example.test>") {
		t.Fatalf("the session did not carry the carbon-copy recipient:\n%s", joined)
	}
	if message := server.received(); !strings.Contains(message, "Cc: audit@example.test") {
		t.Fatalf("the message did not carry the carbon-copy header:\n%s", message)
	}
}

// TestExecuteUsesAConfiguredBody asserts a channel that names a body sends it
// verbatim rather than the rendered summary.
func TestExecuteUsesAConfiguredBody(t *testing.T) {
	server := newFakeServer(t)
	loaded := settingsFor(server)

	channel := channelWith("oncall@example.test")
	channel.Config[ConfigKeyBody] = "please check the order"
	request := executeRequest(channel, `{"type":"risk.delete"}`)

	if response := handle(loaded, request); !response.Ok {
		t.Fatalf("execute failed: %s", response.Reason)
	}
	if message := server.received(); !strings.Contains(message, "please check the order") {
		t.Fatalf("the message did not carry the configured body:\n%s", message)
	}
}

// TestExecuteRejectsAnOversizedConfiguredBody asserts a channel cannot store a
// body larger than the bound, because it would be refused by the server at
// delivery time.
func TestExecuteRejectsAnOversizedConfiguredBody(t *testing.T) {
	loaded := &settings{host: "smtp.example.test", port: 587, from: mustAddress("event-hub@example.test"), tlsMode: TLSModeStartTLS}
	channel := channelWith("oncall@example.test")
	channel.Config[ConfigKeyBody] = strings.Repeat("x", maxBodyBytes+1)

	response := handle(loaded, executeRequest(channel, `{"type":"risk.delete"}`))

	if response.Ok {
		t.Fatalf("execute accepted an oversized body")
	}
	if response.Retryable {
		t.Fatalf("a configuration error was reported retryable")
	}
}

// TestSendWithACancelledContextEndsTheAttempt asserts a cancelled context ends
// the attempt rather than leaving the session open.
func TestSendWithACancelledContextEndsTheAttempt(t *testing.T) {
	server := newFakeServer(t)
	loaded := settingsFor(server)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	response := send(ctx, loaded, "dlv_test", time.Second,
		[]string{"oncall@example.test"}, nil, []byte("From: a@b\r\n\r\nbody\r\n"))

	if response.Ok {
		t.Fatalf("send reported success with a cancelled context")
	}
}

// TestExecuteReportsTheServerReplyAsTheResult asserts a successful delivery
// reports the server's answer to the end of the message, because that reply is
// the evidence the message was accepted.
func TestExecuteReportsTheServerReplyAsTheResult(t *testing.T) {
	server := newFakeServer(t)
	loaded := settingsFor(server)

	response := handle(loaded, executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`))

	if !response.Ok {
		t.Fatalf("execute failed: %s", response.Reason)
	}
	if response.Result != "250 2.0.0 message accepted" {
		t.Fatalf("the result %q does not carry the server reply", response.Result)
	}
}

// TestExecuteReportsTheReplyInTheResultOnA4xxDataReply asserts a refusal keeps
// the server's reply in the result as well as in the reason, so the delivery
// record shows what the server said in both fields.
func TestExecuteReportsTheReplyInTheResultOnA4xxDataReply(t *testing.T) {
	server := newFakeServer(t)
	server.dataReply = "451 4.3.0 try again later"
	loaded := settingsFor(server)

	response := handle(loaded, executeRequest(channelWith("oncall@example.test"), `{"type":"risk.delete"}`))

	if response.Ok {
		t.Fatalf("execute reported success although the server refused the message")
	}
	if !strings.Contains(response.Result, "451") {
		t.Fatalf("the result %q does not carry the server reply", response.Result)
	}
	if !strings.Contains(response.Reason, "451") {
		t.Fatalf("the reason %q does not carry the server reply", response.Reason)
	}
}

// TestScrubResultReplacesThePasswordAndBounds asserts a result never carries the
// account password and is bounded without splitting a multi-byte character.
func TestScrubResultReplacesThePasswordAndBounds(t *testing.T) {
	loaded := &settings{password: "s3cret-pass"}

	if got := scrubResult("250 accepted for s3cret-pass", loaded); got != "250 accepted for ***" {
		t.Fatalf("scrubResult left the password in %q", got)
	}

	long := strings.Repeat("é", protocol.MaxResultBytes)
	got := scrubResult(long, loaded)
	if len(got) > protocol.MaxResultBytes {
		t.Fatalf("scrubResult returned %d bytes, want at most %d", len(got), protocol.MaxResultBytes)
	}
	if !utf8.ValidString(got) {
		t.Fatalf("scrubResult cut a multi-byte character")
	}
}

// TestValidateRejectsAnAccountNamingKey asserts a channel cannot choose the
// mailbox account. The account is deployment configuration, so a channel that
// carries `smtp_host`, `username`, or `password` is refused at creation rather
// than silently ignored, which would let the caller believe the account was
// chosen.
func TestValidateRejectsAnAccountNamingKey(t *testing.T) {
	loaded := &settings{host: "smtp.example.test", port: 587, from: mustAddress("event-hub@example.test"), tlsMode: TLSModeStartTLS}

	cases := map[string]string{
		"smtp_host": "smtp.attacker.test",
		"username":  "attacker",
		"password":  "s3cret-pass",
	}
	for key, value := range cases {
		channel := channelWith("oncall@example.test")
		channel.Config[key] = value
		request := &protocol.Request{
			Protocol:  protocol.ProtocolVersion,
			Action:    protocol.ActionValidate,
			RequestID: "chan_test",
			Channel:   channel,
		}

		response := handle(loaded, request)
		if response.Ok {
			t.Fatalf("validate accepted a channel naming config.%s", key)
		}
		if response.Retryable {
			t.Fatalf("validate reported config.%s as retryable", key)
		}
		if !strings.Contains(response.Reason, key) {
			t.Fatalf("the reason %q does not name config.%s", response.Reason, key)
		}
	}
}

// TestValidateRejectsAnUnknownKey asserts a key the adaptor does not read is
// refused, because it would be stored in the channel row and never used.
func TestValidateRejectsAnUnknownKey(t *testing.T) {
	loaded := &settings{host: "smtp.example.test", port: 587, from: mustAddress("event-hub@example.test"), tlsMode: TLSModeStartTLS}
	channel := channelWith("oncall@example.test")
	channel.Config["reply_to"] = "someone@example.test"
	request := &protocol.Request{
		Protocol:  protocol.ProtocolVersion,
		Action:    protocol.ActionValidate,
		RequestID: "chan_test",
		Channel:   channel,
	}

	response := handle(loaded, request)
	if response.Ok {
		t.Fatalf("validate accepted an unknown config key")
	}
	if !strings.Contains(response.Reason, "reply_to") {
		t.Fatalf("the reason %q does not name the unknown key", response.Reason)
	}
}
