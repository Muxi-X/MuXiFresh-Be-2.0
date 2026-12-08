package email

import (
	"bufio"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"net/textproto"
	"strings"
	"sync"
	"testing"

	jordanemail "github.com/jordan-wright/email"
)

func TestSendUsesImplicitTLS(t *testing.T) {
	previousInfo := eInfo
	previousSendWithTLS := sendWithTLS
	t.Cleanup(func() {
		eInfo = previousInfo
		sendWithTLS = previousSendWithTLS
	})

	eInfo = EmailInfo{
		Host:     "smtp.example.com",
		Port:     "465",
		UserName: "sender@example.com",
		Password: "secret",
	}

	expectedError := errors.New("stop before delivery")
	var capturedAddress string
	var capturedConfig *tls.Config
	sendWithTLS = func(message *jordanemail.Email, address string, auth smtp.Auth, config *tls.Config) error {
		if message.From != eInfo.UserName {
			t.Fatalf("unexpected sender: %q", message.From)
		}
		if len(message.To) != 1 || message.To[0] != "recipient@example.com" {
			t.Fatalf("unexpected recipients: %v", message.To)
		}
		if auth == nil {
			t.Fatal("SMTP auth must be configured")
		}
		capturedAddress = address
		capturedConfig = config
		return expectedError
	}

	err := Send("recipient@example.com", "set_password", "ABC123")
	if !errors.Is(err, expectedError) {
		t.Fatalf("expected send error %v, got %v", expectedError, err)
	}
	if capturedAddress != "smtp.example.com:465" {
		t.Fatalf("unexpected SMTP address: %q", capturedAddress)
	}
	if capturedConfig == nil {
		t.Fatal("TLS config must be provided")
	}
	if capturedConfig.ServerName != "smtp.example.com" {
		t.Fatalf("unexpected TLS server name: %q", capturedConfig.ServerName)
	}
	if capturedConfig.MinVersion != tls.VersionTLS12 {
		t.Fatalf("unexpected minimum TLS version: %d", capturedConfig.MinVersion)
	}
	if capturedConfig.InsecureSkipVerify {
		t.Fatal("TLS certificate verification must remain enabled")
	}
}

func TestSendEmbedsProvidedCode(t *testing.T) {
	previousInfo := eInfo
	previousSendWithTLS := sendWithTLS
	t.Cleanup(func() {
		eInfo = previousInfo
		sendWithTLS = previousSendWithTLS
	})

	eInfo = EmailInfo{
		Host:     "smtp.example.com",
		Port:     "465",
		UserName: "sender@example.com",
		Password: "secret",
	}

	const randCode = "CODE42"
	var capturedBody string
	sendWithTLS = func(message *jordanemail.Email, address string, auth smtp.Auth, config *tls.Config) error {
		capturedBody = string(message.HTML)
		return nil
	}

	if err := Send("recipient@example.com", "set_password", randCode); err != nil {
		t.Fatalf("unexpected send error: %v", err)
	}
	if !strings.Contains(capturedBody, randCode) {
		t.Fatal("delivered email must contain the provided verification code")
	}
}

func TestSendRejectsInvalidType(t *testing.T) {
	previousInfo := eInfo
	t.Cleanup(func() { eInfo = previousInfo })

	eInfo = EmailInfo{Host: "smtp.example.com", Port: "465"}

	err := Send("recipient@example.com", "unknown_type", "CODE42")
	if !errors.Is(err, ErrInvalidEmailType) {
		t.Fatalf("expected %v, got %v", ErrInvalidEmailType, err)
	}
}

func TestSendRejectsMissingCode(t *testing.T) {
	previousInfo := eInfo
	t.Cleanup(func() { eInfo = previousInfo })

	eInfo = EmailInfo{Host: "smtp.example.com", Port: "465"}

	err := Send("recipient@example.com", "set_password", "")
	if !errors.Is(err, ErrMissingEmailCode) {
		t.Fatalf("expected %v, got %v", ErrMissingEmailCode, err)
	}
}

func TestIsPermanent(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"invalid type", ErrInvalidEmailType, true},
		{"missing code", ErrMissingEmailCode, true},
		{"smtp 550 recipient", &textproto.Error{Code: 550, Msg: "mailbox unavailable"}, true},
		{"smtp 550 wrapped", fmt.Errorf("send: %w", &textproto.Error{Code: 550, Msg: "mailbox unavailable"}), true},
		{"smtp 552 policy", &textproto.Error{Code: 552, Msg: "over quota"}, true},
		{"smtp 421 transient", &textproto.Error{Code: 421, Msg: "service unavailable"}, false},
		{"smtp 451 transient", &textproto.Error{Code: 451, Msg: "try later"}, false},
		{"transport error", errors.New("connection reset by peer"), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := IsPermanent(tc.err); got != tc.want {
				t.Fatalf("IsPermanent(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

// fakeSMTPServer 按行回放一个最小 SMTP 会话，quitReply=false 时在 QUIT 直接断开，
// 用来验证「DATA 已成功但 QUIT 失败」不会把投递判成失败。
type commandLog struct {
	mu    sync.Mutex
	lines []string
	body  []string
}

func (c *commandLog) addBody(line string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.body = append(c.body, line)
}

func (c *commandLog) bodySnapshot() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return strings.Join(c.body, "")
}

func (c *commandLog) add(line string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lines = append(c.lines, line)
}

func (c *commandLog) snapshot() []string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return append([]string(nil), c.lines...)
}

func fakeSMTPServer(t *testing.T, conn net.Conn, rcptReply string, quitReply bool, commands *commandLog, done chan struct{}) {
	t.Helper()
	defer close(done)
	defer conn.Close()

	reader := bufio.NewReader(conn)
	writer := bufio.NewWriter(conn)
	send := func(line string) {
		if _, err := writer.WriteString(line + "\r\n"); err != nil {
			return
		}
		_ = writer.Flush()
	}

	send("220 fake ESMTP")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if commands != nil {
			commands.add(line)
		}

		switch {
		case strings.HasPrefix(line, "EHLO"), strings.HasPrefix(line, "HELO"):
			send("250-fake")
			send("250 OK")
		case strings.HasPrefix(line, "MAIL FROM"):
			send("250 OK")
		case strings.HasPrefix(line, "RCPT TO"):
			send(rcptReply)
		case line == "DATA":
			send("354 End data with <CR><LF>.<CR><LF>")
			for {
				body, err := reader.ReadString('\n')
				if err != nil {
					return
				}
				body = strings.TrimRight(body, "\r\n")
				if body == "." {
					break
				}
				commands.addBody(body + "\n")
			}
			send("250 OK: queued")
		case strings.HasPrefix(line, "QUIT"):
			if !quitReply {
				return
			}
			send("221 Bye")
			return
		default:
			send("250 OK")
		}
	}
}

func withFakeSMTP(t *testing.T, rcptReply string, quitReply bool) (*commandLog, <-chan struct{}) {
	t.Helper()

	clientConn, serverConn := net.Pipe()
	commands := &commandLog{}
	done := make(chan struct{})

	previousDial := dial
	dial = func(address string, config *tls.Config) (net.Conn, error) {
		return clientConn, nil
	}
	t.Cleanup(func() {
		dial = previousDial
		_ = serverConn.Close()
	})

	go fakeSMTPServer(t, serverConn, rcptReply, quitReply, commands, done)

	return commands, done
}

func testEmail() *jordanemail.Email {
	return &jordanemail.Email{
		From:    "sender@example.com",
		To:      []string{"recipient@example.com"},
		Subject: "code",
		Text:    []byte("ABC123"),
	}
}

func TestSendWithTimeoutIgnoresQuitFailure(t *testing.T) {
	commands, done := withFakeSMTP(t, "250 OK", false)

	err := sendWithTimeout(testEmail(), "smtp.example.com:465", nil,
		&tls.Config{ServerName: "smtp.example.com"})
	if err != nil {
		t.Fatalf("delivery succeeded, QUIT failure must not surface: %v", err)
	}

	// 等 fake server 退出，确保快照包含完整会话。
	<-done

	assertCommandOrder(t, commands.snapshot(),
		"MAIL FROM:<sender@example.com>", "RCPT TO:<recipient@example.com>", "DATA", "QUIT")

	if body := commands.bodySnapshot(); !strings.Contains(body, "ABC123") {
		t.Fatalf("message body was not sent, got %q", body)
	}
}

func assertCommandOrder(t *testing.T, commands []string, wants ...string) {
	t.Helper()

	position := -1
	for _, want := range wants {
		found := -1
		for i := position + 1; i < len(commands); i++ {
			if strings.HasPrefix(commands[i], want) {
				found = i
				break
			}
		}
		if found == -1 {
			t.Fatalf("command %q not found after index %d, got %v", want, position, commands)
		}
		position = found
	}
}

func TestSendWithTimeoutReturnsPermanentRcptError(t *testing.T) {
	withFakeSMTP(t, "550 5.1.1 no such user", true)

	err := sendWithTimeout(testEmail(), "smtp.example.com:465", nil,
		&tls.Config{ServerName: "smtp.example.com"})
	if err == nil {
		t.Fatal("expected an error for a rejected recipient")
	}
	if !IsPermanent(err) {
		t.Fatalf("550 reply must stay permanent, got %v", err)
	}
}

func TestSendWithTimeoutRejectsInvalidFromBeforeDial(t *testing.T) {
	dialCalled := false
	previousDial := dial
	dial = func(address string, config *tls.Config) (net.Conn, error) {
		dialCalled = true
		return nil, errors.New("must not dial")
	}
	t.Cleanup(func() { dial = previousDial })

	message := testEmail()
	message.From = "not-an-address"

	if err := sendWithTimeout(message, "smtp.example.com:465", nil,
		&tls.Config{ServerName: "smtp.example.com"}); err == nil {
		t.Fatal("expected a parse error")
	}
	if dialCalled {
		t.Fatal("dial must not happen before local validation")
	}
}

func TestSenderAddress(t *testing.T) {
	for _, tc := range []struct {
		name string
		from string
		want string
	}{
		{"plain", "sender@example.com", "sender@example.com"},
		{"display name", "木犀团队 <sender@example.com>", "sender@example.com"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := senderAddress(&jordanemail.Email{From: tc.from})
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	if _, err := senderAddress(&jordanemail.Email{}); err == nil {
		t.Fatal("empty From must not parse")
	}
}

func TestRecipientAddressesMergesToCcBcc(t *testing.T) {
	got, err := recipientAddresses(&jordanemail.Email{
		To:  []string{"a@example.com", "B <b@example.com>"},
		Cc:  []string{"c@example.com"},
		Bcc: []string{"d@example.com"},
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	want := []string{"a@example.com", "b@example.com", "c@example.com", "d@example.com"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("got %v, want %v", got, want)
	}

	if _, err := recipientAddresses(&jordanemail.Email{To: []string{"bad address"}}); err == nil {
		t.Fatal("invalid recipient must not parse")
	}
}
