package mailer

import (
	"errors"
	"net/textproto"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/email"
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

	newTestMailer(t, sender).deliver(Message{Email: "a@b.com", Type: "set_password", RandCode: "ABC123"})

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

	newTestMailer(t, sender).deliver(Message{Email: "a@b.com", Type: "set_password", RandCode: "ABC123"})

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

	newTestMailer(t, sender).deliver(Message{Email: "a@b.com", Type: "bogus", RandCode: "ABC123"})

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

	newTestMailer(t, sender).deliver(Message{Email: "a@b.com", Type: "set_password", RandCode: "ABC123"})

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

	newTestMailer(t, sender).deliver(Message{Email: "a@b.com", Type: "set_password", RandCode: "XYZ789"})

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
