// Command event-hub-adaptor-email delivers an action as an email message.
//
// It is an independent program. Event Hub never links it and never runs a
// caller-supplied program: the deployment manifest names this binary, and Event
// Hub starts it once per action, writes one JSON request to its stdin, and reads
// one JSON response from its stdout.
//
// The adaptor owns everything kind-specific. It decides which configuration keys
// an email channel needs, how the message is rendered, and which failures are
// worth retrying. Event Hub owns only the child lifecycle, the timeout, and the
// outcome classification.
//
// The mailbox account is deployment configuration, not caller configuration. A
// channel that could name an SMTP host, a username, or a password would let any
// caller with channel-create permission send mail through an account of its
// choosing and would store the credential in a row the API returns. The account
// therefore comes from the process environment, read once at startup, and a
// channel may only choose who receives the message and what it says.
package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net"
	"net/mail"
	"net/smtp"
	"net/textproto"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"eventhub/adaptorprotocol/protocol"
)

// Config keys this adaptor reads from the channel configuration.
const (
	// ConfigKeyTo names the recipients. It is required and is a comma-separated
	// list of addresses.
	ConfigKeyTo = "to"

	// ConfigKeyCc names optional carbon-copy recipients, in the same form.
	ConfigKeyCc = "cc"

	// ConfigKeySubject names the message subject. It is optional; the event type
	// is used when it is absent.
	ConfigKeySubject = "subject"

	// ConfigKeyBody names the message body. It is optional; a readable summary of
	// the delivery is rendered when it is absent.
	ConfigKeyBody = "body"

	// ConfigKeyTimeoutSeconds names an optional per-channel timeout override.
	ConfigKeyTimeoutSeconds = "timeout_seconds"
)

// Environment variables that hold the mailbox account.
//
// They are read once at startup and converted into an explicit value, so the rest
// of the adaptor never reads process environment. A channel cannot set any of
// them: the account belongs to the deployment, and a credential in a channel row
// would be stored in the database and returned by the API.
const (
	// SMTPHostEnv names the SMTP server host.
	SMTPHostEnv = "EVENT_HUB_EMAIL_SMTP_HOST"

	// SMTPPortEnv names the SMTP server port. It defaults to 587, the submission
	// port that starts in plaintext and upgrades with STARTTLS.
	SMTPPortEnv = "EVENT_HUB_EMAIL_SMTP_PORT"

	// SMTPUsernameEnv names the account used to authenticate. An empty value
	// selects an unauthenticated relay.
	SMTPUsernameEnv = "EVENT_HUB_EMAIL_USERNAME"

	// SMTPPasswordEnv names the password or authorization code of the account.
	// It is never logged and never placed in a response reason.
	SMTPPasswordEnv = "EVENT_HUB_EMAIL_PASSWORD"

	// FromEnv names the sender address.
	FromEnv = "EVENT_HUB_EMAIL_FROM"

	// TLSModeEnv selects how the connection is protected. Accepted values are
	// `starttls`, `tls`, and `none`.
	TLSModeEnv = "EVENT_HUB_EMAIL_TLS"
)

// TLS modes accepted by TLSModeEnv.
const (
	// TLSModeStartTLS connects in plaintext and upgrades with STARTTLS. It is the
	// default because it is what a submission port offers.
	TLSModeStartTLS = "starttls"

	// TLSModeTLS connects over TLS from the first byte, which is what port 465
	// expects.
	TLSModeTLS = "tls"

	// TLSModeNone sends in plaintext. It is accepted only for a loopback server,
	// because a credential sent in plaintext to another host is readable by
	// anything on the path.
	TLSModeNone = "none"
)

// Defaults and bounds.
const (
	// defaultPort is the submission port, which starts in plaintext and upgrades.
	defaultPort = 587

	// defaultTLSMode is the mode used when the deployment names none.
	defaultTLSMode = TLSModeStartTLS

	// defaultTimeout is the send timeout when the channel names none.
	defaultTimeout = 10 * time.Second

	// maxTimeout is the largest per-channel timeout this adaptor will honour.
	maxTimeout = 5 * time.Minute

	// maxRecipients bounds how many addresses one channel may name, so a stored
	// channel cannot turn one event into an unbounded fan-out.
	maxRecipients = 20

	// maxAddressBytes bounds one address, so a stored channel cannot carry an
	// unbounded value into a protocol command.
	maxAddressBytes = 320

	// maxSubjectBytes bounds the subject line.
	maxSubjectBytes = 512

	// maxBodyBytes bounds the message body. A payload large enough to fill a
	// mailbox is truncated with a marker rather than sent whole.
	maxBodyBytes = 64 * 1024

	// maxReasonBytes bounds the diagnostic attached to a failure reason. The
	// protocol reason is bounded too, and a chatty server must not grow the
	// adaptor's memory without limit.
	maxReasonBytes = 512

	// maskedValue replaces a credential in a diagnostic. A fixed marker makes the
	// masking visible; an empty string would be indistinguishable from a value the
	// server genuinely did not send.
	maskedValue = "***"
)

// settings holds the deployment configuration this adaptor reads at startup.
//
// It exists so the process environment is read exactly once, at the boundary, and
// converted into an explicit value that the rest of the adaptor receives as a
// parameter. Nothing below main reads the environment.
type settings struct {
	// host is the SMTP server host.
	host string
	// port is the SMTP server port.
	port int
	// username is the account used to authenticate, or empty for a relay that
	// needs no authentication.
	username string
	// password is the password or authorization code of the account.
	password string
	// from is the sender address, already parsed.
	from *mail.Address
	// tlsMode is one of the TLS mode constants.
	tlsMode string
}

// loadSettings reads the deployment configuration once.
//
// A missing or malformed value refuses startup rather than defaulting, because a
// mail sender that starts with a wrong account fails at the first delivery, when
// the notification that mattered is already late. The message names the variable
// so an operator can fix it without reading this source.
func loadSettings() (*settings, error) {
	host := strings.TrimSpace(os.Getenv(SMTPHostEnv))
	if host == "" {
		return nil, fmt.Errorf("%s is required", SMTPHostEnv)
	}
	if strings.ContainsAny(host, "\r\n") {
		return nil, fmt.Errorf("%s must not contain a line break", SMTPHostEnv)
	}

	port := defaultPort
	if raw := strings.TrimSpace(os.Getenv(SMTPPortEnv)); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return nil, fmt.Errorf("%s must be a whole number, got %q", SMTPPortEnv, raw)
		}
		if parsed < 1 || parsed > 65535 {
			return nil, fmt.Errorf("%s must be between 1 and 65535, got %d", SMTPPortEnv, parsed)
		}
		port = parsed
	}

	from, err := parseSender(os.Getenv(FromEnv))
	if err != nil {
		return nil, err
	}

	tlsMode := strings.ToLower(strings.TrimSpace(os.Getenv(TLSModeEnv)))
	if tlsMode == "" {
		tlsMode = defaultTLSMode
	}
	switch tlsMode {
	case TLSModeStartTLS, TLSModeTLS, TLSModeNone:
	default:
		return nil, fmt.Errorf("%s must be one of %s, %s, %s, got %q",
			TLSModeEnv, TLSModeStartTLS, TLSModeTLS, TLSModeNone, tlsMode)
	}
	// A plaintext connection is accepted only to a loopback server. Sending a
	// password, or a message, in plaintext to another host exposes both to
	// anything on the path, and an operator who needs that can terminate TLS on a
	// local relay instead.
	if tlsMode == TLSModeNone && !isLoopbackHost(host) {
		return nil, fmt.Errorf("%s=%s is accepted only for a loopback host, got %q",
			TLSModeEnv, TLSModeNone, host)
	}

	username := strings.TrimSpace(os.Getenv(SMTPUsernameEnv))
	password := os.Getenv(SMTPPasswordEnv)
	if username != "" && password == "" {
		return nil, fmt.Errorf("%s is set but %s is empty", SMTPUsernameEnv, SMTPPasswordEnv)
	}
	if username == "" && password != "" {
		return nil, fmt.Errorf("%s is set but %s is empty", SMTPPasswordEnv, SMTPUsernameEnv)
	}

	return &settings{
		host:     host,
		port:     port,
		username: username,
		password: password,
		from:     from,
		tlsMode:  tlsMode,
	}, nil
}

// parseSender reads and checks the sender address.
//
// The address is parsed rather than taken literally, because it becomes a header
// and an SMTP envelope command: a value carrying a line break would let a
// deployment inject a header, and a value that is not an address would be refused
// by the server at the first delivery instead of at startup.
func parseSender(raw string) (*mail.Address, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%s is required", FromEnv)
	}
	if strings.ContainsAny(trimmed, "\r\n") {
		return nil, fmt.Errorf("%s must not contain a line break", FromEnv)
	}
	parsed, err := mail.ParseAddress(trimmed)
	if err != nil {
		return nil, fmt.Errorf("%s is not a valid address: %v", FromEnv, err)
	}
	return parsed, nil
}

// formatAddress renders an address for a header.
//
// mail.Address.String wraps a bare address in angle brackets, which is valid but
// noisy in a From header; the bare form is what a reader expects when the
// deployment configured no display name.
func formatAddress(address *mail.Address) string {
	if address.Name == "" {
		return address.Address
	}
	return address.String()
}

// isLoopbackHost reports whether the host names this machine.
//
// `localhost` and any loopback address qualify. A name that resolves to a
// loopback address is not resolved here: a DNS lookup at startup would make the
// adaptor depend on the resolver, and the check is a safety guard rather than a
// security boundary.
func isLoopbackHost(host string) bool {
	trimmed := strings.Trim(strings.ToLower(strings.TrimSpace(host)), "[]")
	if trimmed == "localhost" {
		return true
	}
	ip := net.ParseIP(trimmed)
	return ip != nil && ip.IsLoopback()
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
		fmt.Fprintf(os.Stderr, "email adaptor: %v\n", err)
		os.Exit(1)
	}

	request, err := protocol.ReadRequest()
	if err != nil {
		fmt.Fprintf(os.Stderr, "email adaptor: %v\n", err)
		os.Exit(1)
	}

	response := handle(loaded, request)
	if err := protocol.WriteResponse(response); err != nil {
		fmt.Fprintf(os.Stderr, "email adaptor: %v\n", err)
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

// validate checks that the channel configuration can produce a working message.
//
// It runs at channel create and update, so a malformed recipient is caught while
// an operator is looking at the configuration rather than during an incident when
// the action that mattered is already lost. It makes no network call: a channel
// that is valid on one host must not be rejected because the mail server is down
// while the operator configures it.
func validate(loaded *settings, request *protocol.Request) *protocol.Response {
	if err := rejectUnknownKeys(request.Channel); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := recipients(request.Channel, ConfigKeyTo, true); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := recipients(request.Channel, ConfigKeyCc, false); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := subjectLine(request.Channel); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := messageBody(loaded, request); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	if _, err := requestTimeout(request.Channel); err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	return protocol.Ok(request.RequestID)
}

// rejectUnknownKeys refuses a channel configuration that names a key this
// adaptor does not read.
//
// The mailbox account is deployment configuration, so a channel that carries
// `smtp_host`, `username`, or `password` is not merely ignored: it is a caller
// trying to choose the account that sends the mail. Ignoring the key would let
// the channel be created and the caller believe the account was chosen, so the
// key is refused with the reason naming it. A key this adaptor does not know is
// refused for the same reason: it would be stored in the channel row and never
// read, which is a configuration mistake that looks like it works.
func rejectUnknownKeys(channel protocol.ChannelRef) error {
	allowed := map[string]bool{
		ConfigKeyTo:             true,
		ConfigKeyCc:             true,
		ConfigKeySubject:        true,
		ConfigKeyBody:           true,
		ConfigKeyTimeoutSeconds: true,
	}
	keys := make([]string, 0, len(channel.Config))
	for key := range channel.Config {
		if !allowed[key] {
			keys = append(keys, key)
		}
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	return fmt.Errorf("config.%s is not a key the email adaptor reads; the mailbox account is deployment configuration, not channel configuration",
		strings.Join(keys, ", config."))
}

// execute performs one delivery attempt.
func execute(loaded *settings, request *protocol.Request) *protocol.Response {
	to, err := recipients(request.Channel, ConfigKeyTo, true)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}
	cc, err := recipients(request.Channel, ConfigKeyCc, false)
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

	message, err := buildMessage(loaded, request, to, cc)
	if err != nil {
		return protocol.Fail(request.RequestID, err.Error(), false)
	}

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	return send(ctx, loaded, request.RequestID, timeout, to, cc, message)
}

// send performs one SMTP conversation and classifies its result.
//
// The connection carries a deadline rather than relying on the context alone,
// because net/smtp has no context support: a server that accepts the connection
// and then stops answering would otherwise hold the attempt until Event Hub killed
// the process, and the reason would say only that the adaptor timed out.
func send(ctx context.Context, loaded *settings, requestID string, timeout time.Duration,
	to, cc []string, message []byte) *protocol.Response {
	address := net.JoinHostPort(loaded.host, strconv.Itoa(loaded.port))

	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(timeout)
	}

	dialer := &net.Dialer{Timeout: timeout}
	conn, err := dial(ctx, dialer, loaded, address, timeout)
	if err != nil {
		return classify(requestID, loaded, fmt.Errorf("connect to %s: %w", address, err))
	}
	defer func() {
		// The SMTP client closes the connection itself when the session ends, so
		// a second close reports the connection as already closed. That is the
		// expected outcome, not a failure worth a diagnostic.
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			fmt.Fprintf(os.Stderr, "email adaptor: close connection: %v\n", err)
		}
	}()
	if err := conn.SetDeadline(deadline); err != nil {
		return classify(requestID, loaded, fmt.Errorf("set connection deadline: %w", err))
	}

	client, err := smtp.NewClient(conn, loaded.host)
	if err != nil {
		return classify(requestID, loaded, fmt.Errorf("start SMTP session: %w", err))
	}
	defer func() {
		// Quit is best effort: the message has already been accepted or refused,
		// and a failure to say goodbye does not change that outcome.
		_ = client.Close()
	}()

	if loaded.tlsMode == TLSModeStartTLS {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			// A server that does not offer STARTTLS will not start offering it
			// between attempts, so the delivery is marked dead and the reason
			// names the actual condition.
			return protocol.Fail(requestID,
				fmt.Sprintf("SMTP server %s does not offer STARTTLS; set %s=tls or %s=none for a loopback relay",
					address, TLSModeEnv, TLSModeEnv), false)
		}
		if err := client.StartTLS(tlsConfig(loaded)); err != nil {
			return classify(requestID, loaded, fmt.Errorf("start TLS: %w", err))
		}
	}

	if loaded.username != "" {
		auth := smtp.PlainAuth("", loaded.username, loaded.password, loaded.host)
		if err := client.Auth(auth); err != nil {
			return classify(requestID, loaded, fmt.Errorf("authenticate as %s: %w", loaded.username, err))
		}
	}

	if err := client.Mail(loaded.from.Address); err != nil {
		return classify(requestID, loaded, fmt.Errorf("sender %s refused: %w", loaded.from.Address, err))
	}
	for _, recipient := range append(append([]string{}, to...), cc...) {
		if err := client.Rcpt(recipient); err != nil {
			return classify(requestID, loaded, fmt.Errorf("recipient %s refused: %w", recipient, err))
		}
	}

	response := finishData(client, requestID, loaded, message)

	// Quit is attempted explicitly so the server's answer to the end of the
	// session is observed; a failure here is not a delivery failure, because the
	// message has already been accepted or refused.
	if err := client.Quit(); err != nil {
		fmt.Fprintf(os.Stderr, "email adaptor: quit SMTP session: %v\n", err)
	}
	return response
}

// finishData sends the message body and reads the server's answer to it.
//
// net/smtp's Data writer reads the reply to the end of the message and discards
// it, so the DATA exchange is driven through the exported textproto connection
// instead. The reply is the evidence that the message was accepted, which is
// what the delivery result reports; a refusal carries the same reply in the
// reason, so an operator sees the server's own words in both outcomes.
func finishData(client *smtp.Client, requestID string, loaded *settings, message []byte) *protocol.Response {
	id, err := client.Text.Cmd("DATA")
	if err != nil {
		return classify(requestID, loaded, fmt.Errorf("start message data: %w", err))
	}
	client.Text.StartResponse(id)
	_, _, err = client.Text.ReadResponse(354)
	client.Text.EndResponse(id)
	if err != nil {
		return classify(requestID, loaded, fmt.Errorf("start message data: %w", err))
	}

	writer := client.Text.DotWriter()
	if _, err := writer.Write(message); err != nil {
		_ = writer.Close()
		return classify(requestID, loaded, fmt.Errorf("write message data: %w", err))
	}
	if err := writer.Close(); err != nil {
		return classify(requestID, loaded, fmt.Errorf("finish message data: %w", err))
	}

	code, reply, err := client.Text.ReadResponse(250)
	result := scrubResult(smtpReply(code, reply), loaded)
	if err != nil {
		response := classify(requestID, loaded, fmt.Errorf("finish message data: %w", err))
		response.Result = result
		return response
	}
	response := protocol.Ok(requestID)
	response.Result = result
	return response
}

// smtpReply renders a server reply as the delivery result.
//
// The code is kept because it is what makes the reply self-describing: "250
// 2.0.0 message accepted" says the message was accepted, while the message text
// alone could be a line from any stage of the session.
func smtpReply(code int, message string) string {
	trimmed := strings.TrimSpace(message)
	switch {
	case code == 0:
		return trimmed
	case trimmed == "":
		return strconv.Itoa(code)
	default:
		return fmt.Sprintf("%d %s", code, trimmed)
	}
}

// scrubResult removes the account password from a result and bounds it.
//
// The result is stored in the delivery record and returned by the API, so a
// credential must never reach it. The bound is rune-safe because the stored
// column is text: a cut inside a multi-byte character would leave invalid UTF-8
// that PostgreSQL refuses to store.
func scrubResult(value string, loaded *settings) string {
	if loaded != nil && loaded.password != "" {
		value = strings.ReplaceAll(value, loaded.password, maskedValue)
	}
	if len(value) <= protocol.MaxResultBytes {
		return value
	}
	cut := protocol.MaxResultBytes
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return value[:cut]
}

// dial opens the connection, using TLS from the first byte when the deployment
// selected the implicit-TLS mode.
func dial(ctx context.Context, dialer *net.Dialer, loaded *settings, address string, timeout time.Duration) (net.Conn, error) {
	if loaded.tlsMode != TLSModeTLS {
		return dialer.DialContext(ctx, "tcp", address)
	}

	tlsDialer := &tls.Dialer{NetDialer: dialer, Config: tlsConfig(loaded)}
	return tlsDialer.DialContext(ctx, "tcp", address)
}

// tlsConfig builds the TLS configuration for the connection.
//
// The server name is the configured host, so certificate verification checks the
// name the operator wrote rather than whatever the resolver returned. Verification
// is never disabled: a switch that turns it off would be a switch that turns a
// mail credential into plaintext on any network that can intercept the connection.
func tlsConfig(loaded *settings) *tls.Config {
	return &tls.Config{ServerName: loaded.host, MinVersion: tls.VersionTLS12}
}

// classify turns an SMTP or transport failure into an outcome.
//
// A 5xx reply is the server's decision: the same message would be refused again,
// so the delivery is marked dead and the reason carries the reply. A 4xx reply, a
// timeout, and a transport failure are conditions that may pass, so the delivery
// is retried. A certificate that does not verify is permanent, because the
// certificate will not change between attempts.
func classify(requestID string, loaded *settings, err error) *protocol.Response {
	if err == nil {
		return protocol.Ok(requestID)
	}

	reason := scrub(err.Error(), loaded)

	var reply *textproto.Error
	if errors.As(err, &reply) {
		// textproto.Error quotes the server's words; the result field renders the
		// same reply unquoted, so the reason uses that form too and an operator
		// reads the server's own words the same way in both fields.
		reason = scrub(strings.Replace(err.Error(), reply.Error(), smtpReply(reply.Code, reply.Msg), 1), loaded)
		if reply.Code >= 500 {
			return protocol.Fail(requestID, reason, false)
		}
		return protocol.Fail(requestID, reason, true)
	}

	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return protocol.Fail(requestID, reason, true)
	}

	if isCertificateFailure(err) {
		return protocol.Fail(requestID, reason, false)
	}

	return protocol.Fail(requestID, reason, true)
}

// isCertificateFailure reports whether the error is a certificate that did not
// verify, which no retry can repair.
func isCertificateFailure(err error) bool {
	var unknownAuthority x509.UnknownAuthorityError
	if errors.As(err, &unknownAuthority) {
		return true
	}
	var hostname x509.HostnameError
	if errors.As(err, &hostname) {
		return true
	}
	var invalid x509.CertificateInvalidError
	if errors.As(err, &invalid) {
		return true
	}
	return false
}

// scrub removes the account password from a diagnostic.
//
// The protocol reason is stored in the delivery record and returned by the API, so
// a credential must never reach it. net/smtp does not echo the password, and this
// is the second line of defence for a server that quotes the command it received.
func scrub(reason string, loaded *settings) string {
	if loaded != nil && loaded.password != "" {
		reason = strings.ReplaceAll(reason, loaded.password, maskedValue)
	}
	if len(reason) > maxReasonBytes {
		reason = reason[:maxReasonBytes]
	}
	return reason
}

// recipients reads and checks one recipient list from the channel configuration.
//
// The value is a comma-separated list of addresses. Each entry is parsed rather
// than taken literally, because it becomes an SMTP envelope command and a header:
// a value carrying a line break would let a caller inject a header, and a value
// that is not an address would be refused by the server at delivery time instead
// of at channel creation.
func recipients(channel protocol.ChannelRef, key string, required bool) ([]string, error) {
	raw := strings.TrimSpace(channel.Config[key])
	if raw == "" {
		if required {
			return nil, fmt.Errorf("config.%s is required", key)
		}
		return nil, nil
	}
	if strings.ContainsAny(raw, "\r\n") {
		return nil, fmt.Errorf("config.%s must not contain a line break", key)
	}

	parts := strings.Split(raw, ",")
	addresses := make([]string, 0, len(parts))
	for _, part := range parts {
		trimmed := strings.TrimSpace(part)
		if trimmed == "" {
			continue
		}
		if len(trimmed) > maxAddressBytes {
			return nil, fmt.Errorf("config.%s entry must not exceed %d bytes", key, maxAddressBytes)
		}
		parsed, err := mail.ParseAddress(trimmed)
		if err != nil {
			return nil, fmt.Errorf("config.%s entry %q is not a valid address", key, trimmed)
		}
		addresses = append(addresses, parsed.Address)
	}
	if len(addresses) == 0 {
		if required {
			return nil, fmt.Errorf("config.%s is required", key)
		}
		return nil, nil
	}
	if len(addresses) > maxRecipients {
		return nil, fmt.Errorf("config.%s must not exceed %d recipients", key, maxRecipients)
	}
	return addresses, nil
}

// subjectLine returns the subject the message carries.
//
// A configured subject is used verbatim. When the channel names none, the event
// type is the subject and the event's own subject is appended, so a reader can
// tell two events of the same type apart without opening the message.
func subjectLine(channel protocol.ChannelRef) (string, error) {
	configured := strings.TrimSpace(channel.Config[ConfigKeySubject])
	if strings.ContainsAny(configured, "\r\n") {
		return "", fmt.Errorf("config.%s must not contain a line break", ConfigKeySubject)
	}
	if len(configured) > maxSubjectBytes {
		return "", fmt.Errorf("config.%s must not exceed %d bytes", ConfigKeySubject, maxSubjectBytes)
	}
	return configured, nil
}

// messageBody returns the body the message carries.
//
// A configured body is used verbatim. When the channel names none, a readable
// summary of the delivery is rendered, because a mail that says only "an event
// happened" makes the reader open the API to find out what.
func messageBody(loaded *settings, request *protocol.Request) (string, error) {
	configured := request.Channel.Config[ConfigKeyBody]
	if configured != "" {
		if len(configured) > maxBodyBytes {
			return "", fmt.Errorf("config.%s must not exceed %d bytes", ConfigKeyBody, maxBodyBytes)
		}
		return configured, nil
	}
	return renderBody(request), nil
}

// renderBody builds the default body from the delivery payload.
//
// The body carries the fields a reader needs to act: where the event came from,
// what it was, which labels it carries, and the payload itself. The payload is
// bounded, because a payload large enough to fill a mailbox is unreadable and
// would be refused by the server.
func renderBody(request *protocol.Request) string {
	var payload struct {
		DeliveryID   string `json:"delivery_id"`
		EventID      string `json:"event_id"`
		ActionRuleID string `json:"action_rule_id"`
		ChannelID    string `json:"channel_id"`
		Attempt      int    `json:"attempt"`
		Source       string `json:"source"`
		Type         string `json:"type"`
		IntakePath   string `json:"intake_path"`
		Subject      string `json:"subject"`
		Data         string `json:"data"`
		Labels       []struct {
			Key   string `json:"key"`
			Value string `json:"value"`
		} `json:"labels"`
		CreateAtMs int64 `json:"create_at_ms"`
	}
	if len(request.Payload) > 0 {
		// A payload that cannot be decoded still produces a body naming the
		// delivery, so the reader knows something arrived rather than receiving an
		// empty message.
		_ = json.Unmarshal(request.Payload, &payload)
	}

	var builder strings.Builder
	builder.WriteString("event_hub delivery\n\n")
	writeField(&builder, "delivery_id", payload.DeliveryID)
	writeField(&builder, "event_id", payload.EventID)
	writeField(&builder, "action_rule_id", payload.ActionRuleID)
	writeField(&builder, "channel_id", payload.ChannelID)
	writeField(&builder, "attempt", strconv.Itoa(payload.Attempt))
	writeField(&builder, "source", payload.Source)
	writeField(&builder, "type", payload.Type)
	writeField(&builder, "intake_path", payload.IntakePath)
	writeField(&builder, "subject", payload.Subject)
	if payload.CreateAtMs > 0 {
		writeField(&builder, "create_at_ms", strconv.FormatInt(payload.CreateAtMs, 10))
	}

	if len(payload.Labels) > 0 {
		builder.WriteString("\nlabels:\n")
		for _, label := range payload.Labels {
			builder.WriteString("  " + label.Key + "=" + label.Value + "\n")
		}
	}
	if strings.TrimSpace(payload.Data) != "" {
		builder.WriteString("\ndata:\n")
		builder.WriteString(payload.Data)
		builder.WriteString("\n")
	}
	return builder.String()
}

// writeField appends one labelled line when the value is present.
func writeField(builder *strings.Builder, name, value string) {
	if strings.TrimSpace(value) == "" {
		return
	}
	builder.WriteString(name + ": " + value + "\n")
}

// buildMessage renders the RFC 5322 message the SMTP session carries.
//
// The headers are written here rather than by a library so the exact bytes are
// visible: every value that reaches a header is checked for a line break first,
// which is what keeps a caller-supplied subject from injecting a header of its
// own.
func buildMessage(loaded *settings, request *protocol.Request, to, cc []string) ([]byte, error) {
	subject, err := subjectLine(request.Channel)
	if err != nil {
		return nil, err
	}
	if subject == "" {
		subject = defaultSubject(request)
	}
	body, err := messageBody(loaded, request)
	if err != nil {
		return nil, err
	}

	var builder strings.Builder
	builder.WriteString("From: " + formatAddress(loaded.from) + "\r\n")
	builder.WriteString("To: " + strings.Join(to, ", ") + "\r\n")
	if len(cc) > 0 {
		builder.WriteString("Cc: " + strings.Join(cc, ", ") + "\r\n")
	}
	builder.WriteString("Subject: " + mime.QEncoding.Encode("UTF-8", subject) + "\r\n")
	builder.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	builder.WriteString("Message-ID: " + messageID(loaded, request.RequestID) + "\r\n")
	builder.WriteString("MIME-Version: 1.0\r\n")
	builder.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	builder.WriteString("Content-Transfer-Encoding: 8bit\r\n")
	builder.WriteString("\r\n")
	builder.WriteString(normaliseBody(body))
	return []byte(builder.String()), nil
}

// defaultSubject derives the subject from the event when the channel names none.
func defaultSubject(request *protocol.Request) string {
	var payload struct {
		Type    string `json:"type"`
		Subject string `json:"subject"`
	}
	if len(request.Payload) > 0 {
		_ = json.Unmarshal(request.Payload, &payload)
	}

	eventType := strings.TrimSpace(payload.Type)
	if eventType == "" {
		eventType = "event"
	}
	eventSubject := strings.TrimSpace(payload.Subject)
	if eventSubject == "" {
		return "event_hub: " + eventType
	}
	return "event_hub: " + eventType + " - " + eventSubject
}

// messageID builds a stable identifier for the message.
//
// The delivery identifier is used so a reader can correlate the mail with the
// delivery record, and the sender's domain is used because a message identifier
// must carry one.
func messageID(loaded *settings, requestID string) string {
	domain := "event-hub.local"
	if loaded != nil && loaded.from != nil {
		if at := strings.LastIndex(loaded.from.Address, "@"); at >= 0 && at+1 < len(loaded.from.Address) {
			domain = loaded.from.Address[at+1:]
		}
	}
	identifier := strings.TrimSpace(requestID)
	if identifier == "" {
		identifier = "unknown"
	}
	return "<" + identifier + "@" + domain + ">"
}

// normaliseBody converts the body to CRLF line endings and bounds its size.
//
// SMTP requires CRLF, and a body that ends without one would be glued to the
// terminator the server expects. The bound is applied after normalisation so the
// marker is the last thing a reader sees.
func normaliseBody(body string) string {
	normalised := strings.ReplaceAll(body, "\r\n", "\n")
	normalised = strings.ReplaceAll(normalised, "\r", "\n")
	normalised = strings.ReplaceAll(normalised, "\n", "\r\n")

	if len(normalised) > maxBodyBytes {
		normalised = normalised[:maxBodyBytes] + "\r\n\r\n[truncated by event_hub email adaptor]\r\n"
	}
	if !strings.HasSuffix(normalised, "\r\n") {
		normalised += "\r\n"
	}
	return normalised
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
