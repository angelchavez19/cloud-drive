package thumbnail

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type stubBodyProcessor struct {
	fn func(ctx context.Context, body string) error
}

func (s stubBodyProcessor) ProcessSQSBody(ctx context.Context, body string) error {
	return s.fn(ctx, body)
}

func TestHandleLambdaSQSEvent_PartialBatchFailures(t *testing.T) {
	var processed []string
	proc := stubBodyProcessor{
		fn: func(_ context.Context, body string) error {
			processed = append(processed, body)
			if strings.Contains(body, "bad") {
				return errors.New("transient s3 error")
			}
			return nil
		},
	}

	resp := HandleLambdaSQSEvent(context.Background(), proc, LambdaSQSEvent{
		Records: []LambdaSQSRecord{
			{MessageID: "msg-1", Body: "good-1"},
			{MessageID: "msg-2", Body: "bad-2"},
			{MessageID: "msg-3", Body: "good-3"},
		},
	}, nil)

	if len(processed) != 3 {
		t.Fatalf("expected all 3 records to be attempted, got %d", len(processed))
	}
	if len(resp.BatchItemFailures) != 1 || resp.BatchItemFailures[0].ItemIdentifier != "msg-2" {
		t.Fatalf("unexpected batchItemFailures: %+v", resp.BatchItemFailures)
	}
}

func TestRunLambdaRuntime_ProcessesBatchAndPropagatesDeadline(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu              sync.Mutex
		responseBody    []byte
		invocations     int
		observedHasDead bool
	)

	deadlineMs := time.Now().Add(30 * time.Second).UnixMilli()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/2018-06-01/runtime/invocation/next":
			mu.Lock()
			invocations++
			count := invocations
			mu.Unlock()
			if count > 1 {
				cancel()
				<-r.Context().Done()
				return
			}
			w.Header().Set("Lambda-Runtime-Aws-Request-Id", "req-abc-123")
			w.Header().Set("Lambda-Runtime-Deadline-Ms", strconv.FormatInt(deadlineMs, 10))
			_ = json.NewEncoder(w).Encode(LambdaSQSEvent{
				Records: []LambdaSQSRecord{
					{MessageID: "m-ok", Body: "ok"},
					{MessageID: "m-fail", Body: "fail"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/2018-06-01/runtime/invocation/req-abc-123/response":
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			responseBody = body
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		default:
			t.Errorf("unexpected runtime request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	proc := stubBodyProcessor{
		fn: func(invCtx context.Context, body string) error {
			if _, ok := invCtx.Deadline(); ok {
				mu.Lock()
				observedHasDead = true
				mu.Unlock()
			}
			if body == "fail" {
				return errors.New("boom")
			}
			return nil
		},
	}

	runtimeAPI := strings.TrimPrefix(srv.URL, "http://")
	err := RunLambdaRuntime(ctx, runtimeAPI, proc, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled on shutdown, got %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if !observedHasDead {
		t.Fatal("expected Lambda-Runtime-Deadline-Ms to propagate deadline into invocation context")
	}

	var parsed LambdaSQSBatchResponse
	if err := json.Unmarshal(responseBody, &parsed); err != nil {
		t.Fatalf("failed unmarshaling lambda response %q: %v", string(responseBody), err)
	}
	if len(parsed.BatchItemFailures) != 1 || parsed.BatchItemFailures[0].ItemIdentifier != "m-fail" {
		t.Fatalf("unexpected lambda batch response: %+v", parsed)
	}
}

func TestRunLambdaRuntime_PostsErrorOnMalformedEvent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu         sync.Mutex
		errorType  string
		errorBody  string
		invCount   int
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/2018-06-01/runtime/invocation/next":
			mu.Lock()
			invCount++
			c := invCount
			mu.Unlock()
			if c > 1 {
				cancel()
				<-r.Context().Done()
				return
			}
			w.Header().Set("Lambda-Runtime-Aws-Request-Id", "req-bad-json")
			_, _ = w.Write([]byte("{not-json"))
		case r.Method == http.MethodPost && r.URL.Path == "/2018-06-01/runtime/invocation/req-bad-json/error":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			errorType = r.Header.Get("Lambda-Runtime-Function-Error-Type")
			errorBody = string(b)
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	proc := stubBodyProcessor{fn: func(context.Context, string) error { return nil }}
	err := RunLambdaRuntime(ctx, strings.TrimPrefix(srv.URL, "http://"), proc, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if errorType != "InvalidEvent" || !strings.Contains(errorBody, "InvalidEvent") {
		t.Fatalf("expected InvalidEvent error post, got type=%q body=%q", errorType, errorBody)
	}
}
