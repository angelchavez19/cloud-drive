package notify

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	mail "github.com/wneessen/go-mail"

	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/config"
)

func TestBuildShareEmailContentEscapesHTMLAndSanitizesHeaders(t *testing.T) {
	subject, textBody, htmlBody := BuildShareEmailContent(ShareEmail{
		RecipientEmail: "friend@example.com",
		OwnerEmail:     "owner@example.com\r\nBcc: evil@example.com",
		ItemName:       "<Report>\nQ1",
		ItemType:       "FOLDER",
		Role:           "editor",
		ShareURL:       "https://drive.example.com/drive?view=shared&owner=sub-1&folder=fld-9",
		Message:        "Please review <script>alert(1)</script>",
	})

	if strings.ContainsAny(subject, "\r\n") {
		t.Fatalf("subject must not contain CRLF: %q", subject)
	}
	if !strings.Contains(subject, "folder") || !strings.Contains(subject, "<Report>") {
		t.Fatalf("unexpected subject: %q", subject)
	}
	if !strings.Contains(textBody, "https://drive.example.com/drive?view=shared&owner=sub-1&folder=fld-9") {
		t.Fatalf("text body missing share URL: %s", textBody)
	}
	if strings.Contains(htmlBody, "<script>") {
		t.Fatalf("HTML body did not escape script tag: %s", htmlBody)
	}
	if !strings.Contains(htmlBody, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("HTML body missing escaped note: %s", htmlBody)
	}
}

func TestMailerSendsViaSESv2(t *testing.T) {
	var capturedPath string
	var capturedAuth string
	var capturedPayload map[string]any

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedPath = r.URL.Path
		capturedAuth = r.Header.Get("Authorization")
		body, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(body, &capturedPayload)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"MessageId":"ses-msg-123"}`))
	}))
	defer server.Close()

	cfg := config.Config{
		AWSRegion:    "us-east-1",
		SESFromEmail: "no-reply@clouddrive.test",
		SESEndpoint:  server.URL,
	}
	creds := awsclient.NewStaticCredentialsProvider(awsclient.Credentials{
		AccessKeyID:     "test",
		SecretAccessKey: "test",
	})
	mailer := NewMailer(cfg, creds, server.Client(), slog.New(slog.NewTextHandler(io.Discard, nil)))

	res, err := mailer.SendShareEmail(context.Background(), ShareEmail{
		RecipientEmail: "teammate@example.com",
		OwnerEmail:     "owner@example.com",
		ItemName:       "roadmap.pdf",
		ItemType:       "FILE",
		Role:           "viewer",
		ShareURL:       "http://localhost:3000/drive?view=shared&owner=u1&item=f1",
	})
	if err != nil {
		t.Fatalf("SendShareEmail failed: %v", err)
	}
	if res.Provider != "ses" || res.MessageID != "ses-msg-123" || res.Simulated {
		t.Fatalf("unexpected delivery result: %+v", res)
	}
	if capturedPath != "/v2/email/outbound-emails" {
		t.Fatalf("unexpected SES path: %s", capturedPath)
	}
	if !strings.Contains(capturedAuth, "AWS4-HMAC-SHA256") || !strings.Contains(capturedAuth, "/ses/aws4_request") {
		t.Fatalf("missing SES SigV4 authorization header: %s", capturedAuth)
	}
	if capturedPayload["FromEmailAddress"] != "no-reply@clouddrive.test" {
		t.Fatalf("unexpected FromEmailAddress: %v", capturedPayload["FromEmailAddress"])
	}
}

func TestMailerSendsViaGoMailSMTP(t *testing.T) {
	cfg := config.Config{
		SMTPHost:      "smtp.example.com",
		SMTPPort:      "465",
		SMTPUsername:  "user",
		SMTPPassword:  "pass",
		SMTPFromEmail: "drive@example.com",
		SMTPTLSPolicy: "auto",
	}
	mailer := NewMailer(cfg, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	var gotHost string
	var gotRawMIME string
	var gotClientOpts int
	mailer.sendGoMail = func(_ context.Context, host string, opts []mail.Option, msg *mail.Msg) error {
		gotHost = host
		gotClientOpts = len(opts)
		// Validate that go-mail accepts all generated options cleanly.
		if _, err := mail.NewClient(host, opts...); err != nil {
			return err
		}
		var buf bytes.Buffer
		if _, err := msg.WriteTo(&buf); err != nil {
			return err
		}
		gotRawMIME = buf.String()
		return nil
	}

	res, err := mailer.SendShareEmail(context.Background(), ShareEmail{
		RecipientEmail: "teammate@example.com",
		OwnerEmail:     "owner@example.com",
		ItemName:       "design.fig",
		ItemType:       "FILE",
		Role:           "editor",
		ShareURL:       "http://localhost:3000/drive?view=shared&owner=u1&item=f2",
		Message:        "Take a look!",
	})
	if err != nil {
		t.Fatalf("SMTP SendShareEmail failed: %v", err)
	}
	if res.Provider != "smtp" || res.Simulated {
		t.Fatalf("unexpected SMTP result: %+v", res)
	}
	if gotHost != "smtp.example.com" || gotClientOpts == 0 {
		t.Fatalf("unexpected go-mail host/opts: host=%s opts=%d", gotHost, gotClientOpts)
	}
	for _, want := range []string{
		"From: <drive@example.com>",
		"To: <teammate@example.com>",
		"Reply-To: <owner@example.com>",
		"multipart/alternative",
		"http://localhost:3000/drive?view=3Dshared&owner=3Du1&item=3Df2",
		"Take a look!",
	} {
		if !strings.Contains(gotRawMIME, want) {
			t.Fatalf("go-mail MIME missing %q:\n%s", want, gotRawMIME)
		}
	}
}

func TestMailerFallsBackToSimulatedLogWhenUnconfigured(t *testing.T) {
	mailer := NewMailer(config.Config{}, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if mailer.HasRealProvider() {
		t.Fatalf("expected HasRealProvider=false when unconfigured")
	}
	res, err := mailer.SendShareEmail(context.Background(), ShareEmail{
		RecipientEmail: "teammate@example.com",
		OwnerEmail:     "owner@example.com",
		ItemName:       "notes.txt",
		ItemType:       "FILE",
		Role:           "viewer",
		ShareURL:       "http://localhost:3000/drive?view=shared&owner=u1&item=f3",
	})
	if err != nil {
		t.Fatalf("fallback failed: %v", err)
	}
	if res.Provider != "log" || !res.Simulated {
		t.Fatalf("expected simulated log delivery, got: %+v", res)
	}
}
