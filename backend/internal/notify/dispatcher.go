package notify

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"cloud-drive/backend/internal/awsclient"
)

const (
	defaultInMemoryQueueSize = 128
	defaultInMemoryWorkers   = 2
	defaultMaxRetryAttempts  = 3
	defaultDeliveryTimeout   = 20 * time.Second
)

// AsyncDispatcher decouples HTTP share requests from outbound email latency.
// When an SQS queue is configured (AWS / LocalStack), emails are durably enqueued
// to SQS and delivered by a long-polling worker (with DLQ support). Otherwise,
// it falls back to a bounded in-memory worker pool with retries and graceful drain.
type AsyncDispatcher struct {
	mailer         ShareMailer
	providerName   string
	sqs            *awsclient.SQSClient
	logger         *slog.Logger
	retryBaseDelay time.Duration

	mu      sync.RWMutex
	started bool
	closed  bool
	jobs    chan ShareEmail
	wg      sync.WaitGroup
}

func NewAsyncDispatcher(mailer ShareMailer, providerName string, sqsClient *awsclient.SQSClient, logger *slog.Logger) *AsyncDispatcher {
	if logger == nil {
		logger = slog.Default()
	}
	if providerName == "" {
		providerName = "log"
	}
	return &AsyncDispatcher{
		mailer:         mailer,
		providerName:   providerName,
		sqs:            sqsClient,
		logger:         logger,
		retryBaseDelay: 250 * time.Millisecond,
		jobs:           make(chan ShareEmail, defaultInMemoryQueueSize),
	}
}

// Start launches either the SQS long-polling worker or the bounded in-memory worker pool.
func (d *AsyncDispatcher) Start(ctx context.Context) {
	d.mu.Lock()
	if d.started || d.closed {
		d.mu.Unlock()
		return
	}
	d.started = true
	d.mu.Unlock()

	if d.sqs != nil && d.sqs.Enabled() {
		d.logger.Info("starting SQS email notification worker", "provider", d.providerName)
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.runSQSWorker(ctx)
		}()
		return
	}

	d.logger.Info("starting in-memory async email worker pool",
		"provider", d.providerName,
		"workers", defaultInMemoryWorkers,
	)
	for range defaultInMemoryWorkers {
		d.wg.Add(1)
		go func() {
			defer d.wg.Done()
			d.runInMemoryWorker()
		}()
	}
}

// Shutdown stops accepting new in-memory jobs and waits for in-flight deliveries
// until all workers finish or ctx expires.
func (d *AsyncDispatcher) Shutdown(ctx context.Context) {
	d.mu.Lock()
	if !d.closed {
		d.closed = true
		close(d.jobs)
	}
	d.mu.Unlock()

	done := make(chan struct{})
	go func() {
		d.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
		d.logger.Warn("timed out waiting for async email workers to drain")
	}
}

// SendShareEmail enqueues the email asynchronously (or logs immediately when unconfigured).
func (d *AsyncDispatcher) SendShareEmail(ctx context.Context, email ShareEmail) (DeliveryResult, error) {
	if d.providerName == "log" {
		return d.mailer.SendShareEmail(ctx, email)
	}

	if d.sqs != nil && d.sqs.Enabled() {
		payload, err := json.Marshal(email)
		if err != nil {
			return DeliveryResult{Provider: d.providerName}, err
		}
		if err := d.sqs.SendMessage(ctx, string(payload)); err != nil {
			d.logger.Warn("failed to enqueue share email to SQS",
				"recipient", email.RecipientEmail,
				"error", err,
			)
			return DeliveryResult{Provider: d.providerName}, err
		}
		return DeliveryResult{Provider: d.providerName, Queued: true}, nil
	}

	d.mu.RLock()
	defer d.mu.RUnlock()
	if d.closed {
		return DeliveryResult{Provider: d.providerName}, errors.New("email dispatcher is shutting down")
	}
	select {
	case d.jobs <- email:
		return DeliveryResult{Provider: d.providerName, Queued: true}, nil
	default:
		return DeliveryResult{Provider: d.providerName}, errors.New("email notification queue is full")
	}
}

func (d *AsyncDispatcher) runInMemoryWorker() {
	for email := range d.jobs {
		d.deliverWithRetries(email)
	}
}

func (d *AsyncDispatcher) deliverWithRetries(email ShareEmail) {
	var lastErr error
	for attempt := 1; attempt <= defaultMaxRetryAttempts; attempt++ {
		sendCtx, cancel := context.WithTimeout(context.Background(), defaultDeliveryTimeout)
		_, err := d.mailer.SendShareEmail(sendCtx, email)
		cancel()
		if err == nil {
			return
		}
		lastErr = err
		d.logger.Warn("async share email delivery attempt failed",
			"attempt", attempt,
			"max_attempts", defaultMaxRetryAttempts,
			"recipient", email.RecipientEmail,
			"error", err,
		)
		if attempt < defaultMaxRetryAttempts && d.retryBaseDelay > 0 {
			time.Sleep(d.retryBaseDelay * time.Duration(1<<(attempt-1)))
		}
	}
	d.logger.Error("async share email permanently failed after retries",
		"recipient", email.RecipientEmail,
		"item", email.ItemName,
		"error", lastErr,
	)
}

func (d *AsyncDispatcher) runSQSWorker(ctx context.Context) {
	for {
		if ctx.Err() != nil {
			return
		}
		messages, err := d.sqs.ReceiveMessages(ctx, 5, 10)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			d.logger.Warn("SQS email receive failed", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}
		for _, msg := range messages {
			d.handleSQSMessage(ctx, msg)
		}
	}
}

func (d *AsyncDispatcher) handleSQSMessage(ctx context.Context, msg awsclient.SQSMessage) {
	var email ShareEmail
	if err := json.Unmarshal([]byte(msg.Body), &email); err != nil {
		d.logger.Warn("discarding malformed SQS email message", "message_id", msg.MessageID, "error", err)
		_ = d.sqs.DeleteMessage(ctx, msg.ReceiptHandle)
		return
	}

	sendCtx, cancel := context.WithTimeout(ctx, defaultDeliveryTimeout)
	_, err := d.mailer.SendShareEmail(sendCtx, email)
	cancel()
	if err != nil {
		d.logger.Warn("SQS share email delivery failed; leaving message for retry/DLQ",
			"message_id", msg.MessageID,
			"recipient", email.RecipientEmail,
			"error", err,
		)
		return
	}

	delCtx, delCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer delCancel()
	if err := d.sqs.DeleteMessage(delCtx, msg.ReceiptHandle); err != nil {
		d.logger.Warn("failed to delete processed SQS email message",
			"message_id", msg.MessageID,
			"error", err,
		)
	}
}
