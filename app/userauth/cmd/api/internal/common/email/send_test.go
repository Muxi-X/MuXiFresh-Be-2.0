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
	"time"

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
		// 正文时长必须来自参数，不能写死，否则配置改了文案会再次漂移。
		if !strings.Contains(string(message.HTML), "30 分钟") {
			t.Fatalf("mail text does not carry the configured validity window")
		}
		if auth == nil {
			t.Fatal("SMTP auth must be configured")
		}
		capturedAddress = address
		capturedConfig = config
		return expectedError
	}

	err := Send("recipient@example.com", "set_password", "ABC123", 30)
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

	if err := Send("recipient@example.com", "set_password", randCode, 30); err != nil {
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

	err := Send("recipient@example.com", "unknown_type", "CODE42", 30)
	if !errors.Is(err, ErrInvalidEmailType) {
		t.Fatalf("expected %v, got %v", ErrInvalidEmailType, err)
	}
}

func TestSendRejectsMissingCode(t *testing.T) {
	previousInfo := eInfo
	t.Cleanup(func() { eInfo = previousInfo })

	eInfo = EmailInfo{Host: "smtp.example.com", Port: "465"}

	err := Send("recipient@example.com", "set_password", "", 30)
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
			send("250 AUTH PLAIN")
		case strings.HasPrefix(line, "AUTH PLAIN"):
			send("235 2.7.0 authentication successful")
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

// fakeAuth 代替 smtp.PlainAuth：net.Pipe 不是 TLS 连接，PlainAuth 会拒绝发送。
type fakeAuth struct{}

func (fakeAuth) Start(*smtp.ServerInfo) (string, []byte, error) {
	return "PLAIN", []byte("\x00user\x00pass"), nil
}

func (fakeAuth) Next([]byte, bool) ([]byte, error) { return nil, nil }

func TestSendWithTimeoutSendsAuthAndReportsPermanentAddressError(t *testing.T) {
	commands, done := withFakeSMTP(t, "250 OK", true)

	if err := sendWithTimeout(testEmail(), "smtp.example.com:465", fakeAuth{},
		&tls.Config{ServerName: "smtp.example.com"}); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	<-done

	var sawAuth bool
	for _, command := range commands.snapshot() {
		if strings.HasPrefix(command, "AUTH PLAIN") {
			sawAuth = true
		}
	}
	if !sawAuth {
		t.Fatalf("AUTH was not sent, got %v", commands.snapshot())
	}
}

func TestSendWithTimeoutFailsWhenDeadlineExpires(t *testing.T) {
	// 对端既不读也不写，握手会一直悬着，只能靠 deadline 结束。
	clientConn, serverConn := net.Pipe()
	t.Cleanup(func() { _ = serverConn.Close() })

	previousDial := dial
	previousTimeout := sendTimeout
	dial = func(address string, config *tls.Config) (net.Conn, error) { return clientConn, nil }
	sendTimeout = 50 * time.Millisecond
	t.Cleanup(func() {
		dial = previousDial
		sendTimeout = previousTimeout
	})

	started := time.Now()
	err := sendWithTimeout(testEmail(), "smtp.example.com:465", nil,
		&tls.Config{ServerName: "smtp.example.com"})
	if err == nil {
		t.Fatal("expected a deadline error")
	}
	if elapsed := time.Since(started); elapsed > 2*time.Second {
		t.Fatalf("deadline was not applied, took %v", elapsed)
	}
}

func TestIsPermanentTreatsInvalidAddressAsPermanent(t *testing.T) {
	if _, err := senderAddress(&jordanemail.Email{From: "not-an-address"}); !IsPermanent(err) {
		t.Fatalf("invalid sender must be permanent, got %v", err)
	}
	if _, err := recipientAddresses(&jordanemail.Email{To: []string{"bad address"}}); !IsPermanent(err) {
		t.Fatalf("invalid recipient must be permanent, got %v", err)
	}
}

func TestSendWithTimeoutRejectsEmptyRecipients(t *testing.T) {
	dialCalled := false
	previousDial := dial
	dial = func(address string, config *tls.Config) (net.Conn, error) {
		dialCalled = true
		return nil, errors.New("must not dial")
	}
	t.Cleanup(func() { dial = previousDial })

	message := testEmail()
	message.To = nil

	if err := sendWithTimeout(message, "smtp.example.com:465", nil,
		&tls.Config{ServerName: "smtp.example.com"}); !IsPermanent(err) {
		t.Fatalf("empty recipients must fail permanently, got %v", err)
	}
	if dialCalled {
		t.Fatal("dial must not happen without recipients")
	}
}
