// Package mailer 负责验证码邮件的进程内投递。
//
// 这一层此前由 Kafka 承担：生产者和消费者都在 user-auth 进程内，
// 消息体只是一封待发的验证码邮件，而验证码本身已由 API 同步写入 Redis。
// 投递语义是 best effort（有限重试，最终失败只记日志），因此跨进程持久化与
// 消费组能力都用不上，改成有界内存队列即可，同时省掉一个外部依赖。
package mailer

import (
	"context"
	"errors"
	"fmt"
	"net/textproto"
	"sync"
	"time"

	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/code"
	"MuXiFresh-Be-2.0/app/userauth/cmd/api/internal/common/email"

	"github.com/google/uuid"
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
	maxSendRetries   = 3
	maxSendAttempts  = maxSendRetries + 1
	sendRetryDelay   = 500 * time.Millisecond
	codeCheckTimeout = 2 * time.Second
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
	Generation    string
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

// CodeChecker 在每次 SMTP 尝试前确认此验证码仍是 Redis 中的有效码。
type CodeChecker func(ctx context.Context, typ, mailbox, code, generation string) (bool, error)

type queuedMessage struct {
	Message
	id         string
	enqueuedAt time.Time
}

func (msg queuedMessage) field() logx.LogField {
	return logx.Field("job_id", msg.id)
}

func (msg queuedMessage) elapsed() logx.LogField {
	return logx.Field("elapsed_ms", time.Since(msg.enqueuedAt).Milliseconds())
}

// sleep 可在测试中替换，跳过重试退避。
var sleep = time.Sleep

// Mailer 是进程内有界投递队列。
type Mailer struct {
	mu     sync.RWMutex
	queue  chan queuedMessage
	sender Sender
	check  CodeChecker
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
	return newWithSenderAndChecker(capacity, workers, email.Send, code.IsEmailCodeCurrent)
}

// NewWithSender 用于隔离 SMTP/Redis 的队列测试；生产使用 New 或 NewWith。
func NewWithSender(capacity, workers int, sender Sender) *Mailer {
	return newWithSenderAndChecker(capacity, workers, sender, nil)
}

// newWithSenderAndChecker 注入真实/测试投递及校验实现。生产 NewWith 总会提供校验器。
func newWithSenderAndChecker(capacity, workers int, sender Sender, check CodeChecker) *Mailer {
	if capacity <= 0 || workers <= 0 {
		panic("mailer capacity and workers must be positive")
	}
	if sender == nil {
		panic("mailer sender must not be nil")
	}

	m := &Mailer{
		queue:  make(chan queuedMessage, capacity),
		check:  check,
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
							logx.Errorw("email_delivery_panic", msg.field(), msg.elapsed(), logx.Field("panic_type", fmt.Sprintf("%T", r)))
						}
					}()
					m.deliverQueued(msg)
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
	return m.EnqueueContext(context.Background(), msg)
}

// EnqueueContext 仅使用请求上下文关联入队日志；worker 不继承请求的取消信号。
func (m *Mailer) EnqueueContext(ctx context.Context, msg Message) error {
	logger := logx.WithContext(ctx)
	job := queuedMessage{Message: msg, id: uuid.NewString(), enqueuedAt: time.Now()}
	m.mu.RLock()
	if m.closed {
		m.mu.RUnlock()
		return ErrClosed
	}

	select {
	case m.queue <- job:
		depth := len(m.queue)
		m.mu.RUnlock()
		logger.Infow("email_delivery_enqueued", logx.Field("job_id", job.id), logx.Field("queue_depth", depth), logx.Field("queue_capacity", cap(m.queue)))
		return nil
	default:
	}
	m.mu.RUnlock()

	// 日志放在锁外：sink 变慢时不该拖住 Close 需要的写锁。
	// 队列满意味着 worker 全被占住（通常是 SMTP 不可用），不打日志就只能
	// 从用户反馈里发现，这是替代原 Kafka lag 指标的观察点。
	logger.Errorw("email_delivery_queue_full", logx.Field("job_id", job.id), logx.Field("queue_depth", len(m.queue)), logx.Field("queue_capacity", cap(m.queue)))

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

// deliverQueued 投递一条消息。结果仅记录，不阻塞 API，也不消费验证码或延长 TTL。
// SMTP 接收成功仅表示上游服务器确认 DATA，不代表最终进入收件箱。
// 每次重试前重新检查 Redis；已开始的 SMTP 会话无法被后续重发撤回。
func (m *Mailer) deliverQueued(msg queuedMessage) {
	queueWait := time.Since(msg.enqueuedAt).Milliseconds()
	logx.Infow("email_delivery_started", msg.field(), logx.Field("queue_wait_ms", queueWait), logx.Field("queue_depth", len(m.queue)), logx.Field("queue_capacity", cap(m.queue)))
	lastStage := "smtp"
	for attempt := 1; attempt <= maxSendAttempts; attempt++ {
		if attempt > 1 {
			sleep(time.Duration(attempt-1) * sendRetryDelay)
		}

		if m.check != nil {
			ctx, cancel := context.WithTimeout(context.Background(), codeCheckTimeout)
			current, err := m.check(ctx, msg.Type, msg.Email, msg.RandCode, msg.Generation)
			cancel()
			if err != nil {
				lastStage = "code_check"
				// Redis 不确定时不发送可能已失效的码，消耗一次重试预算。
				logx.Errorw("email_delivery_attempt_failed", msg.field(), msg.elapsed(), logx.Field("stage", "code_check"), logx.Field("attempt", attempt), logx.Field("error_type", fmt.Sprintf("%T", err)))
				continue
			}
			if !current {
				logx.Infow("email_delivery_dropped", msg.field(), msg.elapsed(), logx.Field("reason", "code_not_current"), logx.Field("attempt", attempt))
				return
			}
		}

		lastStage = "smtp"
		start := time.Now()
		err := m.sender(msg.Email, msg.Type, msg.RandCode, msg.ExpireMinutes)
		smtpMs := time.Since(start).Milliseconds()
		if err == nil {
			logx.Infow("email_delivery_accepted", msg.field(), msg.elapsed(), logx.Field("queue_wait_ms", queueWait), logx.Field("smtp_ms", smtpMs), logx.Field("attempt", attempt))
			return
		}

		// SMTP 响应原文可能含收件人地址；只记录错误类型和状态码。
		var smtpErr *textproto.Error
		status := 0
		if errors.As(err, &smtpErr) {
			status = smtpErr.Code
		}
		permanent := email.IsPermanent(err)
		logx.Errorw("email_delivery_attempt_failed", msg.field(), msg.elapsed(), logx.Field("stage", "smtp"), logx.Field("attempt", attempt), logx.Field("smtp_ms", smtpMs), logx.Field("error_type", fmt.Sprintf("%T", err)), logx.Field("smtp_status", status), logx.Field("permanent", permanent))
		if permanent {
			logx.Errorw("email_delivery_dropped", msg.field(), msg.elapsed(), logx.Field("reason", "permanent_smtp_error"), logx.Field("attempt", attempt))
			return
		}
	}
	logx.Errorw("email_delivery_exhausted", msg.field(), msg.elapsed(), logx.Field("attempts", maxSendAttempts), logx.Field("last_stage", lastStage), logx.Field("queue_depth", len(m.queue)), logx.Field("queue_capacity", cap(m.queue)))
}
