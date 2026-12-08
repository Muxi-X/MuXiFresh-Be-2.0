// Package mailer 负责验证码邮件的进程内投递。
//
// 这一层此前由 Kafka 承担：生产者和消费者都在 user-auth 进程内，
// 消息体只是一封待发的验证码邮件，而验证码本身已由 API 同步写入 Redis。
// 投递语义是 best effort（失败只记日志，不重投），因此跨进程持久化与
// 消费组能力都用不上，改成有界内存队列即可，同时省掉一个外部依赖。
package mailer

import (
	"errors"
	"sync"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/email"

	"github.com/zeromicro/go-zero/core/logx"
)

const (
	// DefaultCapacity 是待投递消息的上限。验证码接口是低频写操作，
	// 256 足以吸收 SMTP 抖动，同时保证内存占用有界。
	DefaultCapacity = 256
	// DefaultWorkers 是并发投递的 goroutine 数，与 go-queue 默认的
	// Processors: 8 对齐，保持与原 Kafka 消费者相同的发送并发。
	DefaultWorkers = 8

	// 一次初始投递，失败后再最多重试 maxSendRetries 次。
	maxSendRetries  = 3
	maxSendAttempts = maxSendRetries + 1
	sendRetryDelay  = 500 * time.Millisecond
)

// closeTimeout 是退出时等待在途投递的上限。go-zero 的退出预算是固定的 5.5s：
// core/proc 收到信号后立刻让 wrapUp 监听器并发执行（http Shutdown 在这一层），
// 1s 后通知 shutdown 监听器，再睡 4.5s 直接给自己发 SIGTERM。Start() 要等
// Shutdown 返回，因此本函数拿到的剩余预算一定少于 5.5s。留余量后取 3s；
// 变量形式便于测试超时分支。
var closeTimeout = 3 * time.Second

// Message 是一条待投递的验证码邮件。
type Message struct {
	Email         string
	Type          string
	RandCode      string
	ExpireMinutes int
}

var (
	// ErrQueueFull 表示队列已满，调用方应回滚刚写入的验证码。
	ErrQueueFull = errors.New("email queue is full")
	// ErrClosed 表示投递队列已关闭（进程退出中）。
	ErrClosed = errors.New("email queue is closed")
)

// Sender 投递一条邮件。生产用 email.Send，测试可注入替身，
// 避免用例依赖真实 SMTP。expireMinutes 是验证码的实际有效期，
// 由调用方从配置里取，用于渲染邮件正文。
type Sender func(mailbox, typ, code string, expireMinutes int) error

// sleep 可在测试中替换，跳过重试退避。
var sleep = time.Sleep

// Mailer 是进程内有界投递队列。
type Mailer struct {
	mu     sync.RWMutex
	queue  chan Message
	sender Sender
	closed bool
	done   chan struct{}
	wg     sync.WaitGroup
}

// New 用默认容量与并发度创建投递队列。调用前必须先完成 email.Load，
// 否则 worker 会用空的 SMTP 配置持续发信失败，这里直接 fail fast。
func New() *Mailer {
	if !email.Ready() {
		panic("mailer started with unusable email config: email.Load not called, or SMTP Host/Port/UserName/Password incomplete")
	}

	return NewWith(DefaultCapacity, DefaultWorkers)
}

// NewWith 允许调用方指定容量与并发度。非正值直接 panic：
// 容量或并发度为 0 时投递会静默失效，必须在启动阶段暴露。
func NewWith(capacity, workers int) *Mailer {
	return NewWithSender(capacity, workers, email.Send)
}

// NewWithSender 与 NewWith 相同，但由调用方决定投递实现。
func NewWithSender(capacity, workers int, sender Sender) *Mailer {
	if capacity <= 0 || workers <= 0 {
		panic("mailer capacity and workers must be positive")
	}
	if sender == nil {
		panic("mailer sender must not be nil")
	}

	m := &Mailer{
		queue:  make(chan Message, capacity),
		sender: sender,
		done:   make(chan struct{}),
	}
	m.wg.Add(workers)
	for i := 0; i < workers; i++ {
		go func() {
			defer m.wg.Done()
			for msg := range m.queue {
				// 单条消息的 panic 只能丢这一条：worker 挂掉会让队列提前
				// 排空、Close 误报成功，Enqueue 却继续接受消息。
				func() {
					defer func() {
						if r := recover(); r != nil {
							logx.Errorf("panic while delivering email to %s: %v", msg.Email, r)
						}
					}()
					m.deliver(msg)
				}()
			}
		}()
	}
	// done 在 worker 全部退出后关闭，让所有 Close 调用方等同一个结局。
	go func() {
		m.wg.Wait()
		close(m.done)
	}()

	return m
}

// Enqueue 非阻塞提交一条消息。队列满或已关闭都返回错误，由调用方回滚
// 验证码，与原 Kafka push 失败时的处理保持一致。
func (m *Mailer) Enqueue(msg Message) error {
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return ErrClosed
	}

	select {
	case m.queue <- msg:
		m.mu.RUnlock()
		return nil
	default:
	}
	m.mu.RUnlock()

	// 日志放在锁外：sink 变慢时不该拖住 Close 需要的写锁。
	// 队列满意味着 worker 全被占住（通常是 SMTP 不可用），不打日志就只能
	// 从用户反馈里发现，这是替代原 Kafka lag 指标的观察点。
	logx.Errorf("email queue is full: %d/%d pending, rejecting message", len(m.queue), cap(m.queue))

	return ErrQueueFull
}

// Close 停止接收新消息并等待在途投递完成。超过 closeTimeout 后放弃剩余
// 消息：这些验证码仍在 Redis 有效期内，用户可以重发。可重复调用，多次
// 调用会等同一个排空结果。
func (m *Mailer) Close() {
	m.mu.Lock()
	if !m.closed {
		m.closed = true
		close(m.queue)
	}
	m.mu.Unlock()

	select {
	case <-m.done:
	case <-time.After(closeTimeout):
		logx.Errorf("mailer closed with %d message(s) still pending", len(m.queue))
	}
}

// deliver 投递一条消息。语义与原 Kafka 消费者一致：best effort，
// 验证码已由 API 同步写入 Redis，投递结果只记日志，不阻塞后续消息。
// 失败日志带队列水位：SMTP 半死时队列会慢慢涨满，这是过程里唯一的信号。
func (m *Mailer) deliver(msg Message) {
	var lastErr error
	for attempt := 0; attempt < maxSendAttempts; attempt++ {
		if attempt > 0 {
			sleep(time.Duration(attempt) * sendRetryDelay)
		}

		lastErr = m.sender(msg.Email, msg.Type, msg.RandCode, msg.ExpireMinutes)
		if lastErr == nil {
			return
		}
		if email.IsPermanent(lastErr) {
			logx.Errorf("drop undeliverable email to %s: %v (%d/%d pending)",
				msg.Email, lastErr, len(m.queue), cap(m.queue))

			return
		}
	}

	logx.Errorf("send email to %s failed after %d attempts: %v (%d/%d pending)",
		msg.Email, maxSendAttempts, lastErr, len(m.queue), cap(m.queue))
}
