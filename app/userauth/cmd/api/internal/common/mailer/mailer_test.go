package mailer

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/textproto"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/email"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/config"

	"github.com/alicebob/miniredis/v2"
	"github.com/zeromicro/go-zero/core/logx"
	"github.com/zeromicro/go-zero/core/stores/redis"
)

// newTestMailer 构造一个不处理队列的 Mailer，用于直接测 deliver。
func newTestMailer(t *testing.T, sender Sender) *Mailer {
	t.Helper()

	m := NewWithSender(1, 1, sender)
	t.Cleanup(m.Close)

	return m
}

// stubSleep 跳过重试退避，避免用例真实等待。
func stubSleep(t *testing.T) {
	t.Helper()
	previous := sleep
	sleep = func(time.Duration) {}
	t.Cleanup(func() { sleep = previous })
}

func TestDeliverRetriesTransientFailureThenSucceeds(t *testing.T) {
	stubSleep(t)

	attempts := 0
	sender := func(mailbox, typ, code string, expireMinutes int) error {
		attempts++
		if attempts < maxSendAttempts {
			return errors.New("temporary smtp failure")
		}
		return nil
	}

	newTestMailer(t, sender).deliverQueued(queuedMessage{Message: Message{Email: "a@b.com", Type: "set_password", RandCode: "ABC123"}, enqueuedAt: time.Now()})

	if attempts != maxSendAttempts {
		t.Fatalf("expected %d attempts, got %d", maxSendAttempts, attempts)
	}
}

func TestDeliverStopsAfterExhaustingRetries(t *testing.T) {
	stubSleep(t)

	attempts := 0
	sender := func(mailbox, typ, code string, expireMinutes int) error {
		attempts++
		return errors.New("smtp down")
	}

	newTestMailer(t, sender).deliverQueued(queuedMessage{Message: Message{Email: "a@b.com", Type: "set_password", RandCode: "ABC123"}, enqueuedAt: time.Now()})

	if attempts != maxSendAttempts {
		t.Fatalf("expected %d attempts, got %d", maxSendAttempts, attempts)
	}
}

func TestDeliverDoesNotRetryPermanentFailure(t *testing.T) {
	stubSleep(t)

	attempts := 0
	sender := func(mailbox, typ, code string, expireMinutes int) error {
		attempts++
		return email.ErrInvalidEmailType
	}

	newTestMailer(t, sender).deliverQueued(queuedMessage{Message: Message{Email: "a@b.com", Type: "bogus", RandCode: "ABC123"}, enqueuedAt: time.Now()})

	if attempts != 1 {
		t.Fatalf("permanent failure must not be retried, got %d attempts", attempts)
	}
}

func TestDeliverDoesNotRetrySMTP5xx(t *testing.T) {
	stubSleep(t)

	attempts := 0
	sender := func(mailbox, typ, code string, expireMinutes int) error {
		attempts++
		return &textproto.Error{Code: 550, Msg: "mailbox unavailable"}
	}

	newTestMailer(t, sender).deliverQueued(queuedMessage{Message: Message{Email: "a@b.com", Type: "set_password", RandCode: "ABC123"}, enqueuedAt: time.Now()})

	if attempts != 1 {
		t.Fatalf("SMTP 5xx must not be retried, got %d attempts", attempts)
	}
}

func TestDeliverPassesCodeThrough(t *testing.T) {
	var gotCode string
	sender := func(mailbox, typ, code string, expireMinutes int) error {
		gotCode = code
		return nil
	}

	newTestMailer(t, sender).deliverQueued(queuedMessage{Message: Message{Email: "a@b.com", Type: "set_password", RandCode: "XYZ789"}, enqueuedAt: time.Now()})

	if gotCode != "XYZ789" {
		t.Fatalf("expected code XYZ789, got %q", gotCode)
	}
}

func TestEnqueueDeliversMessage(t *testing.T) {
	received := make(chan Message, 1)
	sender := func(mailbox, typ, code string, expireMinutes int) error {
		received <- Message{Email: mailbox, Type: typ, RandCode: code}
		return nil
	}

	m := NewWithSender(1, 1, sender)
	defer m.Close()

	want := Message{Email: "a@b.com", Type: "set_password", RandCode: "XYZ789"}
	if err := m.Enqueue(want); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	select {
	case got := <-received:
		if got != want {
			t.Fatalf("unexpected message: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("message was not delivered")
	}
}

func TestEnqueueReturnsErrQueueFull(t *testing.T) {
	started := make(chan struct{}, 1)
	block := make(chan struct{})
	sender := func(mailbox, typ, code string, expireMinutes int) error {
		started <- struct{}{}
		<-block
		return nil
	}

	m := NewWithSender(1, 1, sender)
	defer m.Close()

	if err := m.Enqueue(Message{Email: "first@b.com", Type: "register", RandCode: "A"}); err != nil {
		t.Fatalf("first enqueue failed: %v", err)
	}
	// 等 worker 取走第一条，此时队列空、容量 1 可再放一条。
	<-started

	if err := m.Enqueue(Message{Email: "second@b.com", Type: "register", RandCode: "B"}); err != nil {
		t.Fatalf("second enqueue failed: %v", err)
	}
	if err := m.Enqueue(Message{Email: "third@b.com", Type: "register", RandCode: "C"}); !errors.Is(err, ErrQueueFull) {
		t.Fatalf("expected ErrQueueFull, got %v", err)
	}

	close(block)
}

func TestEnqueueAfterCloseReturnsErrClosed(t *testing.T) {
	m := NewWithSender(1, 1, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	m.Close()

	if err := m.Enqueue(Message{Email: "a@b.com", Type: "register", RandCode: "A"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed, got %v", err)
	}
}

func TestCloseDrainsQueuedMessages(t *testing.T) {
	delivered := make(chan string, 2)
	sender := func(mailbox, typ, code string, expireMinutes int) error {
		delivered <- mailbox
		return nil
	}

	m := NewWithSender(2, 1, sender)
	if err := m.Enqueue(Message{Email: "one@b.com", Type: "register", RandCode: "A"}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}
	if err := m.Enqueue(Message{Email: "two@b.com", Type: "register", RandCode: "B"}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	m.Close()

	for _, want := range []string{"one@b.com", "two@b.com"} {
		select {
		case got := <-delivered:
			if got != want {
				t.Fatalf("expected %s delivered, got %s", want, got)
			}
		default:
			t.Fatalf("%s was not delivered before Close returned", want)
		}
	}
}

func TestNewWithRejectsInvalidValues(t *testing.T) {
	sender := func(mailbox, typ, code string, expireMinutes int) error { return nil }

	for _, tc := range []struct {
		name      string
		capacity  int
		workers   int
		sender    Sender
		expectPan bool
	}{
		{"zero capacity", 0, 1, sender, true},
		{"zero workers", 1, 0, sender, true},
		{"negative", -1, -1, sender, true},
		{"nil sender", 1, 1, nil, true},
		{"valid", 1, 1, sender, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.expectPan {
				defer func() {
					if recover() == nil {
						t.Fatal("expected panic")
					}
				}()
			}
			m := NewWithSender(tc.capacity, tc.workers, tc.sender)
			if m != nil {
				m.Close()
			}
		})
	}
}

func TestCloseGivesUpAfterTimeout(t *testing.T) {
	block := make(chan struct{})
	m := NewWithSender(1, 1, func(mailbox, typ, code string, expireMinutes int) error {
		<-block
		return nil
	})

	previousTimeout := closeTimeout
	closeTimeout = 50 * time.Millisecond
	t.Cleanup(func() { closeTimeout = previousTimeout })

	if err := m.Enqueue(Message{Email: "a@b.com", Type: "register", RandCode: "A"}); err != nil {
		t.Fatalf("enqueue failed: %v", err)
	}

	started := time.Now()
	m.Close()

	if elapsed := time.Since(started); elapsed < closeTimeout {
		t.Fatalf("Close returned after %v, expected to wait at least %v", elapsed, closeTimeout)
	}

	// 释放 worker，再关一次等它真正退出，避免 goroutine 泄漏到后续用例。
	close(block)
	m.Close()
}

func TestCloseIsIdempotent(t *testing.T) {
	m := NewWithSender(1, 1, func(mailbox, typ, code string, expireMinutes int) error { return nil })
	m.Close()
	m.Close()

	if err := m.Enqueue(Message{Email: "a@b.com", Type: "register", RandCode: "A"}); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed, got %v", err)
	}
}

func TestConcurrentEnqueueAndClose(t *testing.T) {
	m := NewWithSender(16, 4, func(mailbox, typ, code string, expireMinutes int) error { return nil })

	const writers = 8
	// started 只表示 writer 已进入循环；真正的重叠由两点保证：
	// 每次入队前 runtime.Gosched() 让出时间片，writer 循环到观察到 ErrClosed
	// 才退出。这样在 GOMAXPROCS=1 的 CI 容器里也能与 Close 交替执行。
	started := make(chan struct{}, writers)
	var rejected atomic.Int32
	var wg sync.WaitGroup

	for i := 0; i < writers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			started <- struct{}{}
			for j := 0; j < 5000; j++ {
				runtime.Gosched()
				err := m.Enqueue(Message{Email: "a@b.com", Type: "register", RandCode: "A"})
				switch {
				case err == nil:
				case errors.Is(err, ErrQueueFull):
				case errors.Is(err, ErrClosed):
					rejected.Add(1)
					return
				default:
					t.Errorf("unexpected enqueue error: %v", err)
					return
				}
			}
		}()
	}

	for i := 0; i < writers; i++ {
		<-started
	}
	m.Close()
	wg.Wait()

	if rejected.Load() == 0 {
		t.Fatal("expected at least one Enqueue to observe ErrClosed while Close was running")
	}
}

func TestNewPanicsBeforeEmailLoad(t *testing.T) {
	if email.Ready() {
		t.Skip("SMTP config already loaded in this process")
	}

	defer func() {
		if recover() == nil {
			t.Fatal("expected panic when email.Load has not run")
		}
	}()

	New()
}

func TestQueuedExpiredAndSupersededCodeSkipped(t *testing.T) {
	server := miniredis.RunT(t)
	code.Load(config.Config{EmailCodeExpired: 10, CaptchaConf: &config.CaptchaConf{}}, redis.MustNewRedis(redis.RedisConf{Host: server.Addr(), Type: "node"}))
	t.Cleanup(code.CloseEmailRedis)
	started := make(chan struct{})
	unblock := make(chan struct{})
	delivered := make(chan string, 6)
	m := newWithSenderAndChecker(6, 1, func(mailbox, typ, value string, expireMinutes int) error {
		if mailbox == "blocking@example.com" {
			close(started)
			<-unblock
		}
		delivered <- value
		return nil
	}, code.IsEmailCodeCurrent)
	var once sync.Once
	release := func() { once.Do(func() { close(unblock) }) }
	t.Cleanup(func() { release(); m.Close() })
	enqueue := func(mailbox, value string) {
		t.Helper()
		generation, err := code.SetEmailCode("register", mailbox, value)
		if err != nil {
			t.Fatal(err)
		}
		if err := m.Enqueue(Message{Email: mailbox, Type: "register", RandCode: value, Generation: generation, ExpireMinutes: 10}); err != nil {
			t.Fatal(err)
		}
	}
	enqueue("blocking@example.com", "blocking")
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("worker did not start")
	}
	enqueue("superseded@example.com", "old")
	enqueue("expired@example.com", "expired")
	server.SetTTL("registerexpired@example.com", time.Second)
	server.FastForward(2 * time.Second)
	enqueue("superseded@example.com", "latest")
	// Two different issuance generations intentionally share one short code.
	enqueue("collision@example.com", "collision")
	enqueue("collision@example.com", "collision")
	release()
	m.Close()
	close(delivered)
	var got []string
	for value := range delivered {
		got = append(got, value)
	}
	if strings.Join(got, ",") != "blocking,latest,collision" {
		t.Fatalf("unexpected SMTP calls: %v", got)
	}
	if ok, err := code.ConsumeEmailCode("register", "superseded@example.com", "latest"); err != nil || !ok {
		t.Fatal("delivery consumed most recent code")
	}
}

func TestDeliverRechecksAfterSMTPFailure(t *testing.T) {
	stubSleep(t)
	checks, sends := 0, 0
	m := newWithSenderAndChecker(1, 1, func(mailbox, typ, value string, expireMinutes int) error {
		sends++
		return errors.New("transient")
	}, func(ctx context.Context, typ, mailbox, value, generation string) (bool, error) {
		checks++
		return checks == 1, nil
	})
	t.Cleanup(m.Close)
	m.deliverQueued(queuedMessage{Message: Message{Email: "a@b.com", Type: "register", RandCode: "ABC123"}, enqueuedAt: time.Now()})
	if checks != 2 || sends != 1 {
		t.Fatalf("checks=%d sends=%d; stale retry was not stopped", checks, sends)
	}
}

func TestDeliverRetriesCodeCheckButNeverSendsOnUnknownState(t *testing.T) {
	stubSleep(t)
	for _, recoverCheck := range []bool{false, true} {
		checks, sends := 0, 0
		m := newWithSenderAndChecker(1, 1, func(mailbox, typ, value string, expireMinutes int) error {
			sends++
			return nil
		}, func(ctx context.Context, typ, mailbox, value, generation string) (bool, error) {
			checks++
			if _, ok := ctx.Deadline(); !ok {
				t.Error("missing code check deadline")
			}
			if recoverCheck && checks == 2 {
				return true, nil
			}
			return false, errors.New("redis unavailable")
		})
		m.deliverQueued(queuedMessage{Message: Message{Email: "a@b.com", Type: "register", RandCode: "ABC123"}, enqueuedAt: time.Now()})
		m.Close()
		if recoverCheck {
			if checks != 2 || sends != 1 {
				t.Fatalf("recovered: checks=%d sends=%d", checks, sends)
			}
		} else if checks != maxSendAttempts || sends != 0 {
			t.Fatalf("unavailable: checks=%d sends=%d", checks, sends)
		}
	}
}

func TestDeliveryLogsCorrelateAttemptsWithoutRecipientOrCode(t *testing.T) {
	stubSleep(t)
	var output bytes.Buffer
	previous := logx.Reset()
	logx.SetWriter(logx.NewWriter(&output))
	t.Cleanup(func() {
		logx.Reset()
		if previous != nil {
			logx.SetWriter(previous)
		}
	})
	const mailbox, value = "private@example.com", "SECRET123"
	attempts := 0
	m := NewWithSender(1, 1, func(mailbox, typ, value string, expireMinutes int) error {
		attempts++
		if attempts == 1 {
			return &textproto.Error{Code: 451, Msg: mailbox + " " + value}
		}
		return nil
	})
	if err := m.Enqueue(Message{Email: mailbox, Type: "register", RandCode: value}); err != nil {
		t.Fatal(err)
	}
	m.Close()
	logs := output.String()
	if strings.Contains(logs, mailbox) || strings.Contains(logs, value) {
		t.Fatal("delivery logs leaked recipient or code")
	}
	var jobID string
	events := map[string]map[string]any{}
	for _, line := range strings.Split(logs, "\n") {
		if !strings.Contains(line, "email_delivery_") {
			continue
		}
		var event map[string]any
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatalf("parse log event: %v", err)
		}
		id, ok := event["job_id"].(string)
		if !ok || id == "" {
			t.Fatal("delivery event missing job ID")
		}
		if jobID == "" {
			jobID = id
		} else if jobID != id {
			t.Fatal("inconsistent job IDs")
		}
		name, ok := event["content"].(string)
		if !ok {
			t.Fatal("missing log content")
		}
		events[name] = event
	}
	for _, marker := range []string{"email_delivery_enqueued", "email_delivery_started", "email_delivery_attempt_failed", "email_delivery_accepted"} {
		if events[marker] == nil {
			t.Errorf("missing event %s", marker)
		}
	}
	accepted := events["email_delivery_accepted"]
	for _, field := range []string{"queue_wait_ms", "smtp_ms", "elapsed_ms"} {
		if v, ok := accepted[field].(float64); !ok || v < 0 {
			t.Errorf("missing/invalid metric %s", field)
		}
	}
	if accepted["attempt"] != float64(2) || events["email_delivery_attempt_failed"]["smtp_status"] != float64(451) {
		t.Error("missing SMTP retry status")
	}
}

func TestCodeCheckLogsDoNotLeakRedisError(t *testing.T) {
	stubSleep(t)
	var output bytes.Buffer
	previous := logx.Reset()
	logx.SetWriter(logx.NewWriter(&output))
	t.Cleanup(func() {
		logx.Reset()
		if previous != nil {
			logx.SetWriter(previous)
		}
	})
	const mailbox, value = "private@example.com", "SECRET123"
	m := newWithSenderAndChecker(1, 1, func(mailbox, typ, value string, expireMinutes int) error {
		t.Error("must not send when code validity is unknown")
		return nil
	}, func(ctx context.Context, typ, mailbox, value, generation string) (bool, error) {
		return false, errors.New(mailbox + " " + value)
	})
	t.Cleanup(m.Close)
	m.deliverQueued(queuedMessage{Message: Message{Email: mailbox, Type: "register", RandCode: value}, enqueuedAt: time.Now()})
	logs := output.String()
	if strings.Contains(logs, mailbox) || strings.Contains(logs, value) {
		t.Fatal("code check logs leaked recipient or code")
	}
	if !strings.Contains(logs, "code_check") || !strings.Contains(logs, "email_delivery_attempt_failed") {
		t.Fatal("code check failure was not logged")
	}
}
