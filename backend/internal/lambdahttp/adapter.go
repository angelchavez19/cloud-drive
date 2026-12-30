package lambdahttp

import (
	"bytes"
	"context"
	"encoding/base64"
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

// FunctionURLEvent matches AWS Lambda Function URL / API Gateway HTTP API v2.0 payloads.
type FunctionURLEvent struct {
	Version         string            `json:"version"`
	RawPath         string            `json:"rawPath"`
	RawQueryString  string            `json:"rawQueryString"`
	Cookies         []string          `json:"cookies"`
	Headers         map[string]string `json:"headers"`
	Body            string            `json:"body"`
	IsBase64Encoded bool              `json:"isBase64Encoded"`
	RequestContext  struct {
		DomainName string `json:"domainName"`
		HTTP       struct {
			Method   string `json:"method"`
			Path     string `json:"path"`
			SourceIP string `json:"sourceIp"`
		} `json:"http"`
	} `json:"requestContext"`
}

// FunctionURLResponse matches the AWS Lambda Function URL v2.0 structured response format.
type FunctionURLResponse struct {
	StatusCode      int               `json:"statusCode"`
	Headers         map[string]string `json:"headers,omitempty"`
	Cookies         []string          `json:"cookies,omitempty"`
	Body            string            `json:"body"`
	IsBase64Encoded bool              `json:"isBase64Encoded"`
}

// HandleEvent adapts a Lambda Function URL v2.0 event into a standard net/http request,
// invokes handler, and translates the response (including multiple Set-Cookie headers).
func HandleEvent(ctx context.Context, handler http.Handler, event FunctionURLEvent) (FunctionURLResponse, error) {
	method := strings.TrimSpace(event.RequestContext.HTTP.Method)
	if method == "" {
		method = http.MethodGet
	}

	rawPath := event.RawPath
	if rawPath == "" {
		rawPath = event.RequestContext.HTTP.Path
	}
	if rawPath == "" {
		rawPath = "/"
	}

	target := rawPath
	if event.RawQueryString != "" {
		target += "?" + event.RawQueryString
	}

	var bodyBytes []byte
	if event.Body != "" {
		if event.IsBase64Encoded {
			decoded, err := base64.StdEncoding.DecodeString(event.Body)
			if err != nil {
				return FunctionURLResponse{}, fmt.Errorf("decoding base64 request body: %w", err)
			}
			bodyBytes = decoded
		} else {
			bodyBytes = []byte(event.Body)
		}
	}

	req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(bodyBytes))
	if err != nil {
		return FunctionURLResponse{}, fmt.Errorf("constructing http request: %w", err)
	}

	for k, v := range event.Headers {
		req.Header.Add(k, v)
	}
	if len(event.Cookies) > 0 && req.Header.Get("Cookie") == "" {
		req.Header.Set("Cookie", strings.Join(event.Cookies, "; "))
	}
	if host := req.Header.Get("Host"); host != "" {
		req.Host = host
	} else if event.RequestContext.DomainName != "" {
		req.Host = event.RequestContext.DomainName
	}
	if srcIP := strings.TrimSpace(event.RequestContext.HTTP.SourceIP); srcIP != "" {
		req.RemoteAddr = srcIP + ":0"
		if req.Header.Get("X-Forwarded-For") == "" {
			req.Header.Set("X-Forwarded-For", srcIP)
		}
	}

	rec := newResponseBuffer()
	handler.ServeHTTP(rec, req)

	respHeaders := make(map[string]string, len(rec.header))
	var cookies []string
	for k, vals := range rec.header {
		if strings.EqualFold(k, "Set-Cookie") {
			cookies = append(cookies, vals...)
			continue
		}
		if len(vals) > 0 {
			respHeaders[k] = strings.Join(vals, ", ")
		}
	}

	contentType := strings.ToLower(rec.header.Get("Content-Type"))
	isText := contentType == "" ||
		strings.HasPrefix(contentType, "text/") ||
		strings.Contains(contentType, "json") ||
		strings.Contains(contentType, "xml") ||
		strings.Contains(contentType, "javascript")

	bodyOut := rec.body.String()
	isBase64 := false
	if !isText && rec.body.Len() > 0 {
		bodyOut = base64.StdEncoding.EncodeToString(rec.body.Bytes())
		isBase64 = true
	}

	return FunctionURLResponse{
		StatusCode:      rec.statusCode(),
		Headers:         respHeaders,
		Cookies:         cookies,
		Body:            bodyOut,
		IsBase64Encoded: isBase64,
	}, nil
}

// Run serves an http.Handler on AWS Lambda's provided.al2023 custom runtime loop
// (Function URL / HTTP API v2.0 events) using Go stdlib only.
func Run(ctx context.Context, runtimeAPI string, handler http.Handler, logger *slog.Logger) error {
	runtimeAPI = strings.TrimSpace(runtimeAPI)
	if runtimeAPI == "" {
		return errors.New("AWS_LAMBDA_RUNTIME_API is empty")
	}
	if logger == nil {
		logger = slog.Default()
	}

	baseURL := "http://" + strings.TrimPrefix(strings.TrimPrefix(runtimeAPI, "http://"), "https://") + "/2018-06-01/runtime"
	pollClient := &http.Client{}
	replyClient := &http.Client{Timeout: 10 * time.Second}

	logger.Info("starting AWS Lambda HTTP custom runtime", "runtime_api", runtimeAPI)

	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := serveNextInvocation(ctx, baseURL, pollClient, replyClient, handler, logger); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
}

func serveNextInvocation(
	ctx context.Context,
	baseURL string,
	pollClient *http.Client,
	replyClient *http.Client,
	handler http.Handler,
	logger *slog.Logger,
) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/invocation/next", nil)
	if err != nil {
		return fmt.Errorf("creating lambda next request: %w", err)
	}
	resp, err := pollClient.Do(req)
	if err != nil {
		return fmt.Errorf("polling lambda next invocation: %w", err)
	}
	payload, readErr := io.ReadAll(resp.Body)
	resp.Body.Close()
	if readErr != nil {
		return fmt.Errorf("reading lambda payload: %w", readErr)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("lambda /invocation/next returned status %d", resp.StatusCode)
	}

	requestID := strings.TrimSpace(resp.Header.Get("Lambda-Runtime-Aws-Request-Id"))
	if requestID == "" {
		return errors.New("lambda invocation missing Lambda-Runtime-Aws-Request-Id")
	}

	invCtx := ctx
	var cancel context.CancelFunc
	if raw := strings.TrimSpace(resp.Header.Get("Lambda-Runtime-Deadline-Ms")); raw != "" {
		if ms, parseErr := strconv.ParseInt(raw, 10, 64); parseErr == nil && ms > 0 {
			invCtx, cancel = context.WithDeadline(ctx, time.UnixMilli(ms))
			defer cancel()
		}
	}

	var event FunctionURLEvent
	if err := json.Unmarshal(payload, &event); err != nil {
		logger.Error("invalid Lambda Function URL event", "request_id", requestID, "error", err)
		return postError(ctx, replyClient, baseURL, requestID, "InvalidEvent", err.Error())
	}

	result, err := HandleEvent(invCtx, handler, event)
	if err != nil {
		logger.Error("lambda HTTP handler error", "request_id", requestID, "error", err)
		return postError(ctx, replyClient, baseURL, requestID, "HandlerError", err.Error())
	}

	encoded, err := json.Marshal(result)
	if err != nil {
		return postError(ctx, replyClient, baseURL, requestID, "MarshalError", err.Error())
	}
	return postResponse(ctx, replyClient, baseURL, requestID, encoded)
}

func postResponse(ctx context.Context, client *http.Client, baseURL, requestID string, body []byte) error {
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		fmt.Sprintf("%s/invocation/%s/response", baseURL, requestID),
		bytes.NewReader(body),
	)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("lambda response endpoint returned status %d", resp.StatusCode)
	}
	return nil
}

func postError(ctx context.Context, client *http.Client, baseURL, requestID, errType, errMsg string) error {
	body, _ := json.Marshal(map[string]string{
		"errorMessage": errMsg,
		"errorType":    errType,
	})
	req, err := http.NewRequestWithContext(
		ctx,
		http.MethodPost,
		fmt.Sprintf("%s/invocation/%s/error", baseURL, requestID),
		bytes.NewReader(body),
	)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Lambda-Runtime-Function-Error-Type", errType)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("lambda error endpoint returned status %d", resp.StatusCode)
	}
	return nil
}

type responseBuffer struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func newResponseBuffer() *responseBuffer {
	return &responseBuffer{header: make(http.Header)}
}

func (r *responseBuffer) Header() http.Header {
	return r.header
}

func (r *responseBuffer) WriteHeader(code int) {
	if r.status == 0 {
		r.status = code
	}
}

func (r *responseBuffer) Write(p []byte) (int, error) {
	if r.status == 0 {
		r.status = http.StatusOK
	}
	return r.body.Write(p)
}

func (r *responseBuffer) statusCode() int {
	if r.status == 0 {
		return http.StatusOK
	}
	return r.status
}
