package notify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cloud-drive/backend/internal/awsclient"
)

type stubMailer struct {
	mu           sync.Mutex
	calls        int
	failAttempts int
	received     []ShareEmail
	done         chan struct{}
}

func (s *stubMailer) SendShareEmail(_ context.Context, email ShareEmail) (DeliveryResult, error) {
	s.mu.Lock()
	s.calls++
	attempt := s.calls
	fail := attempt <= s.failAttempts
	if !fail {
		s.received = append(s.received, email)
	}
	s.mu.Unlock()
	if fail {
		return DeliveryResult{Provider: "smtp"}, errors.New("temporary SMTP error")
	}
	if s.done != nil {
		select {
		case s.done <- struct{}{}:
		default:
		}
	}
	return DeliveryResult{Provider: "smtp"}, nil
}

func TestAsyncDispatcherInMemoryQueuesRetriesAndDrains(t *testing.T) {
	stub := &stubMailer{failAttempts: 1, done: make(chan struct{}, 1)}
	dispatcher := NewAsyncDispatcher(stub, "smtp", nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	dispatcher.retryBaseDelay = time.Millisecond

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	dispatcher.Start(ctx)

	res, err := dispatcher.SendShareEmail(context.Background(), ShareEmail{
		RecipientEmail: "friend@example.com",
		OwnerEmail:     "owner@example.com",
		ItemName:       "deck.pdf",
		ItemType:       "FILE",
		Role:           "viewer",
		ShareURL:       "http://localhost:3000/drive?view=shared&owner=u1&item=f1",
	})
	if err != nil {
		t.Fatalf("expected enqueue success, got %v", err)
	}
	if !res.Queued || res.Provider != "smtp" {
		t.Fatalf("expected queued smtp result, got %+v", res)
	}

	select {
	case <-stub.done:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for async delivery after retry")
	}

	drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer drainCancel()
	dispatcher.Shutdown(drainCtx)

	stub.mu.Lock()
	defer stub.mu.Unlock()
	if stub.calls != 2 || len(stub.received) != 1 {
		t.Fatalf("expected 1 retry + 1 success (2 calls, 1 received), got calls=%d received=%d", stub.calls, len(stub.received))
	}
}

func TestAsyncDispatcherSQSEnqueueAndWorkerDelivery(t *testing.T) {
	var sentBody atomic.Value
	var deletedHandle atomic.Value
	var receiveCount atomic.Int32

	sqsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		action := r.Form.Get("Action")
		w.Header().Set("Content-Type", "text/xml")
		switch action {
		case "SendMessage":
			sentBody.Store(r.Form.Get("MessageBody"))
			_, _ = w.Write([]byte(`<SendMessageResponse><SendMessageResult><MessageId>sqs-1</MessageId></SendMessageResult></SendMessageResponse>`))
		case "ReceiveMessage":
			if receiveCount.Add(1) == 1 {
				body, _ := sentBody.Load().(string)
				if body != "" {
					_, _ = fmt.Fprintf(w, `<ReceiveMessageResponse><ReceiveMessageResult><Message><MessageId>sqs-1</MessageId><ReceiptHandle>rh-1</ReceiptHandle><Body>%s</Body></Message></ReceiveMessageResult></ReceiveMessageResponse>`, xmlEscapeTest(body))
					return
				}
			}
			_, _ = w.Write([]byte(`<ReceiveMessageResponse><ReceiveMessageResult></ReceiveMessageResult></ReceiveMessageResponse>`))
		case "DeleteMessage":
			deletedHandle.Store(r.Form.Get("ReceiptHandle"))
			_, _ = w.Write([]byte(`<DeleteMessageResponse/>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer sqsServer.Close()

	sqsClient := awsclient.NewSQSClient(awsclient.SQSConfig{
		Region:      "us-east-1",
		QueueURL:    sqsServer.URL,
		Credentials: awsclient.Credentials{AccessKeyID: "test", SecretAccessKey: "test"},
	}, sqsServer.Client())

	stub := &stubMailer{done: make(chan struct{}, 1)}
	dispatcher := NewAsyncDispatcher(stub, "ses", sqsClient, slog.New(slog.NewTextHandler(io.Discard, nil)))

	email := ShareEmail{
		RecipientEmail: "collab@example.com",
		OwnerEmail:     "owner@example.com",
		ItemName:       "Finance",
		ItemType:       "FOLDER",
		Role:           "editor",
		ShareURL:       "https://drive.example.com/drive?view=shared&owner=u1&folder=fld1",
	}

	res, err := dispatcher.SendShareEmail(context.Background(), email)
	if err != nil {
		t.Fatalf("SQS SendShareEmail failed: %v", err)
	}
	if !res.Queued || res.Provider != "ses" {
		t.Fatalf("expected queued ses result, got %+v", res)
	}

	raw, _ := sentBody.Load().(string)
	var decoded ShareEmail
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil || decoded.RecipientEmail != "collab@example.com" {
		t.Fatalf("unexpected SQS message payload: %q (err=%v)", raw, err)
	}

	workerCtx, stopWorker := context.WithCancel(context.Background())
	dispatcher.Start(workerCtx)

	select {
	case <-stub.done:
	case <-time.After(2 * time.Second):
		stopWorker()
		t.Fatal("timed out waiting for SQS worker to process email")
	}

	stopWorker()
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer drainCancel()
	dispatcher.Shutdown(drainCtx)

	if got, _ := deletedHandle.Load().(string); got != "rh-1" {
		t.Fatalf("expected SQS message rh-1 to be deleted after delivery, got %q", got)
	}
}

func xmlEscapeTest(s string) string {
	out := ""
	for _, r := range s {
		switch r {
		case '&':
			out += "&amp;"
		case '<':
			out += "&lt;"
		case '>':
			out += "&gt;"
		case '"':
			out += "&quot;"
		default:
			out += string(r)
		}
	}
	return out
}
