package thumbnail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"strings"
	"time"

	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/drive"
)

const thumbnailCacheControl = "private, max-age=86400"

// Processor consumes S3 ObjectCreated events, generates thumbnails for allowed
// file categories, writes them to the "thumbnails/" prefix, and updates DynamoDB.
type Processor struct {
	s3             *awsclient.S3Client
	store          *drive.Store
	maxSourceBytes int64
	logger         *slog.Logger
}

func NewProcessor(s3 *awsclient.S3Client, store *drive.Store, maxSourceBytes int64, logger *slog.Logger) *Processor {
	if maxSourceBytes <= 0 {
		maxSourceBytes = 25 * 1024 * 1024
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Processor{
		s3:             s3,
		store:          store,
		maxSourceBytes: maxSourceBytes,
		logger:         logger,
	}
}

type s3NotificationEnvelope struct {
	Event   string `json:"Event"`
	Records []struct {
		EventName string `json:"eventName"`
		S3        struct {
			Bucket struct {
				Name string `json:"name"`
			} `json:"bucket"`
			Object struct {
				Key  string `json:"key"`
				Size int64  `json:"size"`
			} `json:"object"`
		} `json:"s3"`
	} `json:"Records"`
}

// ProcessSQSBody parses an S3 notification payload delivered via SQS and
// processes every eligible object creation record.
func (p *Processor) ProcessSQSBody(ctx context.Context, body string) error {
	var env s3NotificationEnvelope
	if err := json.Unmarshal([]byte(body), &env); err != nil {
		// Malformed non-S3 message: log and drop rather than looping infinitely.
		p.logger.Warn("ignoring non-S3 SQS message", "error", err)
		return nil
	}
	if env.Event == "s3:TestEvent" || len(env.Records) == 0 {
		return nil
	}

	for _, rec := range env.Records {
		if !strings.HasPrefix(rec.EventName, "ObjectCreated:") {
			continue
		}
		decodedKey, err := url.QueryUnescape(rec.S3.Object.Key)
		if err != nil {
			decodedKey = rec.S3.Object.Key
		}
		if err := p.ProcessS3Key(ctx, decodedKey); err != nil {
			return err
		}
	}
	return nil
}

// ParseUserObjectKey extracts (userSub, itemID, fileName) from S3 keys stored
// under "users/<userSub>/<itemId>/<fileName>".
func ParseUserObjectKey(s3Key string) (userSub, itemID, fileName string, ok bool) {
	trimmed := strings.TrimLeft(s3Key, "/")
	parts := strings.SplitN(trimmed, "/", 4)
	if len(parts) != 4 || parts[0] != "users" || parts[1] == "" || parts[2] == "" {
		return "", "", "", false
	}
	return parts[1], parts[2], parts[3], true
}

// ThumbnailS3Key returns the dedicated non-recursive S3 key for a file thumbnail.
func ThumbnailS3Key(userSub, itemID string) string {
	return fmt.Sprintf("thumbnails/%s/%s.jpg", userSub, itemID)
}

// ProcessS3Key generates and persists a thumbnail for a single S3 user object.
func (p *Processor) ProcessS3Key(ctx context.Context, s3Key string) error {
	userSub, itemID, keyFilename, ok := ParseUserObjectKey(s3Key)
	if !ok {
		return nil
	}

	item, found, err := p.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return fmt.Errorf("loading item %s: %w", itemID, err)
	}
	if !found || item.Type != drive.ItemTypeFile || item.Status == drive.StatusTrashed {
		return nil
	}

	// Idempotency: SQS guarantees at-least-once delivery.
	if item.ThumbnailStatus == drive.ThumbnailStatusReady && item.ThumbnailKey != "" {
		return nil
	}

	displayName := item.Name
	if displayName == "" {
		displayName = keyFilename
	}

	// Layer 1: fast pre-download allowlist gate (MIME + extension).
	if IsEligibleHint(item.MimeType, displayName) == KindNone {
		return p.markStatus(ctx, item, "", drive.ThumbnailStatusNone)
	}

	if item.Size > p.maxSourceBytes {
		return p.markStatus(ctx, item, "", drive.ThumbnailStatusNone)
	}

	// Download capped at maxSourceBytes to protect worker memory.
	data, headerMIME, err := p.s3.GetObject(ctx, s3Key, p.maxSourceBytes)
	if err != nil {
		if errors.Is(err, awsclient.ErrObjectNotFound) {
			return nil
		}
		if errors.Is(err, awsclient.ErrObjectTooLarge) {
			return p.markStatus(ctx, item, "", drive.ThumbnailStatusNone)
		}
		return fmt.Errorf("downloading %s from S3: %w", s3Key, err)
	}

	mimeHint := item.MimeType
	if mimeHint == "" || mimeHint == "application/octet-stream" {
		mimeHint = headerMIME
	}

	// Layer 2: authoritative magic-byte and container inspection.
	detected := DetectContent(data, mimeHint, displayName)
	if detected == KindNone {
		p.logger.Info("skipping thumbnail for unrecognized/spoofed file content", "itemId", itemID, "name", displayName)
		return p.markStatus(ctx, item, "", drive.ThumbnailStatusFailed)
	}

	thumbBytes, err := Render(detected, data, displayName)
	if err != nil {
		p.logger.Warn("thumbnail render failed", "itemId", itemID, "kind", detected, "error", err)
		return p.markStatus(ctx, item, "", drive.ThumbnailStatusFailed)
	}

	thumbKey := ThumbnailS3Key(userSub, itemID)
	if err := p.s3.PutObject(ctx, thumbKey, "image/jpeg", thumbnailCacheControl, thumbBytes); err != nil {
		return fmt.Errorf("uploading thumbnail %s: %w", thumbKey, err)
	}

	if err := p.markStatus(ctx, item, thumbKey, drive.ThumbnailStatusReady); err != nil {
		return err
	}

	p.logger.Info("thumbnail generated", "itemId", itemID, "kind", detected, "bytes", len(thumbBytes))
	return nil
}

func (p *Processor) markStatus(ctx context.Context, item drive.Item, thumbKey, status string) error {
	// Re-read the latest item state right before saving so we never overwrite a
	// concurrent PENDING -> ACTIVE transition or rename performed by the API handler.
	latest, found, err := p.store.GetItem(ctx, item.OwnerSub, item.ID)
	if err != nil || !found {
		return err
	}
	latest.ThumbnailKey = thumbKey
	latest.ThumbnailStatus = status
	return p.store.PutItem(ctx, latest)
}

// Worker continuously long-polls SQS for S3 upload notifications and runs Processor.
type Worker struct {
	sqs       *awsclient.SQSClient
	processor *Processor
	logger    *slog.Logger
}

func NewWorker(sqs *awsclient.SQSClient, processor *Processor, logger *slog.Logger) *Worker {
	if logger == nil {
		logger = slog.Default()
	}
	return &Worker{
		sqs:       sqs,
		processor: processor,
		logger:    logger,
	}
}

func (w *Worker) Run(ctx context.Context) {
	if !w.sqs.Enabled() {
		return
	}
	w.logger.Info("starting SQS thumbnail worker")

	for {
		if ctx.Err() != nil {
			w.logger.Info("stopping SQS thumbnail worker")
			return
		}

		messages, err := w.sqs.ReceiveMessages(ctx, 5, 10)
		if err != nil {
			if ctx.Err() != nil {
				return
			}
			w.logger.Warn("SQS receive failed; retrying", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(3 * time.Second):
			}
			continue
		}

		for _, msg := range messages {
			if err := w.processor.ProcessSQSBody(ctx, msg.Body); err != nil {
				// Leave message un-deleted so SQS retries and eventually routes to DLQ.
				w.logger.Error("thumbnail SQS message failed", "messageId", msg.MessageID, "error", err)
				continue
			}
			if err := w.sqs.DeleteMessage(ctx, msg.ReceiptHandle); err != nil {
				w.logger.Warn("failed deleting processed SQS message", "messageId", msg.MessageID, "error", err)
			}
		}
	}
}
