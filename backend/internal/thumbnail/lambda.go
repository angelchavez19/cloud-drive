package thumbnail

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// LambdaSQSEvent matches the AWS Lambda SQS event source payload.
type LambdaSQSEvent struct {
	Records []LambdaSQSRecord `json:"Records"`
}

// LambdaSQSRecord represents a single SQS message delivered to Lambda.
type LambdaSQSRecord struct {
	MessageID string `json:"messageId"`
	Body      string `json:"body"`
}

// LambdaSQSBatchResponse implements AWS Lambda SQS Partial Batch Response
// (ReportBatchItemFailures) so only failed messages are retried / sent to DLQ.
type LambdaSQSBatchResponse struct {
	BatchItemFailures []LambdaBatchItemFailure `json:"batchItemFailures"`
}

// LambdaBatchItemFailure identifies a single failed SQS message in a batch.
type LambdaBatchItemFailure struct {
	ItemIdentifier string `json:"itemIdentifier"`
}

// SQSBodyProcessor processes a single SQS message body (satisfied by *Processor).
type SQSBodyProcessor interface {
	ProcessSQSBody(ctx context.Context, body string) error
}

// HandleLambdaSQSEvent processes every SQS record in a Lambda batch and returns
// partial batch item failures so healthy records are deleted immediately.
func HandleLambdaSQSEvent(
	ctx context.Context,
	processor SQSBodyProcessor,
	event LambdaSQSEvent,
	logger *slog.Logger,
) LambdaSQSBatchResponse {
	if logger == nil {
		logger = slog.Default()
	}
	failures := make([]LambdaBatchItemFailure, 0)
	for _, rec := range event.Records {
		if err := processor.ProcessSQSBody(ctx, rec.Body); err != nil {
			logger.Error("lambda thumbnail record failed",
				"message_id", rec.MessageID,
				"error", err,
			)
			if rec.MessageID != "" {
				failures = append(failures, LambdaBatchItemFailure{
					ItemIdentifier: rec.MessageID,
				})
			}
		}
	}
	return LambdaSQSBatchResponse{BatchItemFailures: failures}
}

// RunLambdaRuntime runs a pure-Go AWS Lambda custom runtime (provided.al2023)
// loop against AWS_LAMBDA_RUNTIME_API without external SDK dependencies.
func RunLambdaRuntime(
	ctx context.Context,
	runtimeAPI string,
	processor SQSBodyProcessor,
	logger *slog.Logger,
) error {
	runtimeAPI = strings.TrimSpace(runtimeAPI)
	if runtimeAPI == "" {
		return errors.New("AWS_LAMBDA_RUNTIME_API is empty")
	}
	if logger == nil {
		logger = slog.Default()
	}

	baseURL := "http://" + strings.TrimPrefix(strings.TrimPrefix(runtimeAPI, "http://"), "https://") + "/2018-06-01/runtime"
	// Lambda freezes the execution environment while waiting on /invocation/next,
	// so the polling client must NOT set a global request timeout.
	pollClient := &http.Client{}
	replyClient := &http.Client{Timeout: 10 * time.Second}

	logger.Info("starting AWS Lambda thumbnail custom runtime", "runtime_api", runtimeAPI)

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := processNextLambdaInvocation(ctx, baseURL, pollClient, replyClient, processor, logger); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
}

func processNextLambdaInvocation(
	ctx context.Context,
	baseURL string,
	pollClient *http.Client,
	replyClient *http.Client,
	processor SQSBodyProcessor,
	logger *slog.Logger,
) error {
	nextReq, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/invocation/next", nil)
	if err != nil {
		return fmt.Errorf("creating lambda next request: %w", err)
	}

	resp, err := pollClient.Do(nextReq)
	if err != nil {
		return fmt.Errorf("polling lambda next invocation: %w", err)
	}
	payload, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		return fmt.Errorf("reading lambda invocation payload: %w", readErr)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("lambda /invocation/next returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(payload)))
	}

	requestID := strings.TrimSpace(resp.Header.Get("Lambda-Runtime-Aws-Request-Id"))
	if requestID == "" {
		return errors.New("lambda invocation response missing Lambda-Runtime-Aws-Request-Id header")
	}

	invCtx := ctx
	var cancel context.CancelFunc
	if deadlineRaw := strings.TrimSpace(resp.Header.Get("Lambda-Runtime-Deadline-Ms")); deadlineRaw != "" {
		if deadlineMs, parseErr := strconv.ParseInt(deadlineRaw, 10, 64); parseErr == nil && deadlineMs > 0 {
			invCtx, cancel = context.WithDeadline(ctx, time.UnixMilli(deadlineMs))
			defer cancel()
		}
	}

	var event LambdaSQSEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		logger.Error("invalid Lambda SQS event payload", "request_id", requestID, "error", err)
		return postLambdaError(ctx, replyClient, baseURL, requestID, "InvalidEvent", err.Error())
	}

	result := HandleLambdaSQSEvent(invCtx, processor, event, logger)
	resultBytes, err := json.Marshal(result)
	if err != nil {
		return postLambdaError(ctx, replyClient, baseURL, requestID, "MarshalError", err.Error())
	}

	return postLambdaResponse(ctx, replyClient, baseURL, requestID, resultBytes)
}

func postLambdaResponse(ctx context.Context, client *http.Client, baseURL, requestID string, body []byte) error {
	url := fmt.Sprintf("%s/invocation/%s/response", baseURL, requestID)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("creating lambda response request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("posting lambda response: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("lambda response endpoint returned status %d", resp.StatusCode)
	}
	return nil
}

func postLambdaError(ctx context.Context, client *http.Client, baseURL, requestID, errType, errMsg string) error {
	url := fmt.Sprintf("%s/invocation/%s/error", baseURL, requestID)
	body, _ := json.Marshal(map[string]string{
		"errorMessage": errMsg,
		"errorType":    errType,
	})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("creating lambda error request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Lambda-Runtime-Function-Error-Type", errType)

	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("posting lambda error: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("lambda error endpoint returned status %d", resp.StatusCode)
	}
	return nil
}
