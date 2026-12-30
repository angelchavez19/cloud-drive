package lambdahttp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestHandleEvent_ForwardsCookiesHeadersQueryAndMultipleSetCookies(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /auth/test", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("mode") != "pkce" {
			t.Errorf("unexpected query param mode=%q", r.URL.Query().Get("mode"))
		}
		c, err := r.Cookie("cd_session")
		if err != nil || c.Value != "tok-123" {
			t.Errorf("missing expected cookie cd_session: %v", err)
		}
		body, _ := io.ReadAll(r.Body)
		if string(body) != `{"ok":true}` {
			t.Errorf("unexpected body %q", string(body))
		}
		http.SetCookie(w, &http.Cookie{Name: "a", Value: "1", HttpOnly: true})
		http.SetCookie(w, &http.Cookie{Name: "b", Value: "2", HttpOnly: true})
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"status":"created"}`))
	})

	event := FunctionURLEvent{
		Version:         "2.0",
		RawPath:         "/auth/test",
		RawQueryString:  "mode=pkce",
		Cookies:         []string{"cd_session=tok-123"},
		Headers:         map[string]string{"content-type": "application/json"},
		Body:            base64.StdEncoding.EncodeToString([]byte(`{"ok":true}`)),
		IsBase64Encoded: true,
	}
	event.RequestContext.HTTP.Method = http.MethodPost
	event.RequestContext.HTTP.SourceIP = "203.0.113.10"

	resp, err := HandleEvent(context.Background(), mux, event)
	if err != nil {
		t.Fatalf("HandleEvent failed: %v", err)
	}
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201, got %d", resp.StatusCode)
	}
	if resp.Body != `{"status":"created"}` || resp.IsBase64Encoded {
		t.Fatalf("unexpected response body=%q base64=%v", resp.Body, resp.IsBase64Encoded)
	}
	if len(resp.Cookies) != 2 {
		t.Fatalf("expected 2 Set-Cookie entries, got %v", resp.Cookies)
	}
}

func TestRun_ServesRuntimeLoop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var (
		mu       sync.Mutex
		invCount int
		gotResp  []byte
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
			w.Header().Set("Lambda-Runtime-Aws-Request-Id", "req-http-1")
			ev := FunctionURLEvent{RawPath: "/health"}
			ev.RequestContext.HTTP.Method = http.MethodGet
			_ = json.NewEncoder(w).Encode(ev)
		case r.Method == http.MethodPost && r.URL.Path == "/2018-06-01/runtime/invocation/req-http-1/response":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			gotResp = b
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	handler := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok"}`))
	})

	err := Run(ctx, strings.TrimPrefix(srv.URL, "http://"), handler, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	var parsed FunctionURLResponse
	if err := json.Unmarshal(gotResp, &parsed); err != nil {
		t.Fatalf("unmarshal response failed: %v", err)
	}
	if parsed.StatusCode != http.StatusOK || parsed.Body != `{"status":"ok"}` {
		t.Fatalf("unexpected lambda HTTP response: %+v", parsed)
	}
}
