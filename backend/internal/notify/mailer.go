package notify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/smtp"
	"strings"

	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/config"
)

// ShareEmail describes an invitation email sent when a file or folder is shared.
type ShareEmail struct {
	RecipientEmail string
	OwnerEmail     string
	ItemName       string
	ItemType       string // "FILE" or "FOLDER"
	Role           string // "viewer" or "editor"
	ShareURL       string
	Message        string
}

// DeliveryResult summarizes what happened when sending a share notification.
type DeliveryResult struct {
	Provider  string
	MessageID string
	Simulated bool
}

// ShareMailer delivers share invitation emails.
type ShareMailer interface {
	SendShareEmail(ctx context.Context, email ShareEmail) (DeliveryResult, error)
}

// Mailer dispatches share invitation emails via Amazon SES, SMTP, or structured dev logs.
type Mailer struct {
	ses      *awsclient.SESClient
	smtpCfg  smtpConfig
	logger   *slog.Logger
	sendSMTP func(addr string, auth smtp.Auth, from string, to []string, msg []byte) error
}

type smtpConfig struct {
	host     string
	port     string
	username string
	password string
	from     string
}

func (s smtpConfig) enabled() bool {
	return s.host != "" && s.from != ""
}

func NewMailer(cfg config.Config, credProvider awsclient.CredentialProvider, httpClient *http.Client, logger *slog.Logger) *Mailer {
	if logger == nil {
		logger = slog.Default()
	}
	var sesClient *awsclient.SESClient
	if cfg.SESFromEmail != "" {
		sesClient = awsclient.NewSESClient(awsclient.SESConfig{
			Region:             cfg.AWSRegion,
			FromEmail:          cfg.SESFromEmail,
			Endpoint:           cfg.SESEndpoint,
			CredentialProvider: credProvider,
		}, httpClient)
	}
	smtpFrom := cfg.SMTPFromEmail
	if smtpFrom == "" {
		smtpFrom = cfg.SESFromEmail
	}
	return &Mailer{
		ses: sesClient,
		smtpCfg: smtpConfig{
			host:     cfg.SMTPHost,
			port:     cfg.SMTPPort,
			username: cfg.SMTPUsername,
			password: cfg.SMTPPassword,
			from:     smtpFrom,
		},
		logger:   logger,
		sendSMTP: smtp.SendMail,
	}
}

func (m *Mailer) SendShareEmail(ctx context.Context, email ShareEmail) (DeliveryResult, error) {
	subject, textBody, htmlBody := BuildShareEmailContent(email)

	if m.ses != nil && m.ses.Enabled() {
		var replyTo []string
		if owner := sanitizeHeaderValue(email.OwnerEmail); owner != "" {
			replyTo = []string{owner}
		}
		msgID, err := m.ses.SendEmail(ctx, awsclient.SendEmailInput{
			To:       []string{sanitizeHeaderValue(email.RecipientEmail)},
			ReplyTo:  replyTo,
			Subject:  subject,
			TextBody: textBody,
			HTMLBody: htmlBody,
		})
		if err != nil {
			return DeliveryResult{Provider: "ses"}, err
		}
		m.logger.Info("share_email_sent",
			"provider", "ses",
			"recipient", email.RecipientEmail,
			"item", email.ItemName,
			"message_id", msgID,
		)
		return DeliveryResult{Provider: "ses", MessageID: msgID}, nil
	}

	if m.smtpCfg.enabled() {
		if err := m.deliverSMTP(email, subject, textBody, htmlBody); err != nil {
			return DeliveryResult{Provider: "smtp"}, err
		}
		m.logger.Info("share_email_sent",
			"provider", "smtp",
			"recipient", email.RecipientEmail,
			"item", email.ItemName,
		)
		return DeliveryResult{Provider: "smtp"}, nil
	}

	// Local development fallback when neither SES nor SMTP is configured.
	m.logger.Info("share_email_simulated",
		"provider", "log",
		"recipient", email.RecipientEmail,
		"owner", email.OwnerEmail,
		"item", email.ItemName,
		"item_type", email.ItemType,
		"role", email.Role,
		"share_url", email.ShareURL,
	)
	return DeliveryResult{Provider: "log", Simulated: true}, nil
}

func (m *Mailer) deliverSMTP(email ShareEmail, subject, textBody, htmlBody string) error {
	boundary := randomBoundary()
	from := sanitizeHeaderValue(m.smtpCfg.from)
	to := sanitizeHeaderValue(email.RecipientEmail)
	replyTo := sanitizeHeaderValue(email.OwnerEmail)
	cleanSubject := sanitizeHeaderValue(subject)

	var headers strings.Builder
	fmt.Fprintf(&headers, "From: %s\r\n", from)
	fmt.Fprintf(&headers, "To: %s\r\n", to)
	if replyTo != "" {
		fmt.Fprintf(&headers, "Reply-To: %s\r\n", replyTo)
	}
	fmt.Fprintf(&headers, "Subject: %s\r\n", cleanSubject)
	headers.WriteString("MIME-Version: 1.0\r\n")
	fmt.Fprintf(&headers, "Content-Type: multipart/alternative; boundary=%q\r\n\r\n", boundary)

	fmt.Fprintf(&headers, "--%s\r\nContent-Type: text/plain; charset=UTF-8\r\n\r\n%s\r\n", boundary, textBody)
	fmt.Fprintf(&headers, "--%s\r\nContent-Type: text/html; charset=UTF-8\r\n\r\n%s\r\n", boundary, htmlBody)
	fmt.Fprintf(&headers, "--%s--\r\n", boundary)

	var auth smtp.Auth
	if m.smtpCfg.username != "" || m.smtpCfg.password != "" {
		auth = smtp.PlainAuth("", m.smtpCfg.username, m.smtpCfg.password, m.smtpCfg.host)
	}
	addr := net.JoinHostPort(m.smtpCfg.host, m.smtpCfg.port)
	return m.sendSMTP(addr, auth, from, []string{to}, []byte(headers.String()))
}

// BuildShareEmailContent generates the subject, plain-text body, and escaped HTML body.
func BuildShareEmailContent(email ShareEmail) (subject, textBody, htmlBody string) {
	itemKind := "file"
	if strings.EqualFold(email.ItemType, "FOLDER") {
		itemKind = "folder"
	}
	sender := strings.TrimSpace(email.OwnerEmail)
	if sender == "" {
		sender = "Someone"
	}
	itemName := sanitizeHeaderValue(email.ItemName)
	roleLabel := "Viewer (can view and download)"
	if strings.EqualFold(email.Role, "editor") {
		roleLabel = "Editor (can view, download, and rename)"
	}

	subject = fmt.Sprintf(`%s shared the %s "%s" with you on CloudDrive`, sanitizeHeaderValue(sender), itemKind, itemName)

	trimmedMsg := strings.TrimSpace(email.Message)
	var text strings.Builder
	fmt.Fprintf(&text, "%s shared the %s \"%s\" with you on CloudDrive.\n\n", sender, itemKind, itemName)
	fmt.Fprintf(&text, "Access level: %s\n", roleLabel)
	if trimmedMsg != "" {
		fmt.Fprintf(&text, "\nMessage from %s:\n%s\n", sender, trimmedMsg)
	}
	fmt.Fprintf(&text, "\nOpen in CloudDrive:\n%s\n", email.ShareURL)

	escSender := html.EscapeString(sender)
	escItem := html.EscapeString(itemName)
	escRole := html.EscapeString(roleLabel)
	escURL := html.EscapeString(email.ShareURL)

	var noteHTML string
	if trimmedMsg != "" {
		noteHTML = fmt.Sprintf(
			`<blockquote style="margin:16px 0;padding:12px 14px;border-left:3px solid #2563eb;background:#f8fafc;color:#334155;font-size:14px;white-space:pre-line;">%s</blockquote>`,
			html.EscapeString(trimmedMsg),
		)
	}

	htmlBody = fmt.Sprintf(`<!doctype html>
<html>
<body style="font-family:ui-sans-serif,system-ui,-apple-system,sans-serif;background:#f8fafc;color:#0f172a;padding:24px;">
  <div style="max-width:520px;margin:0 auto;background:#ffffff;border:1px solid #e2e8f0;border-radius:12px;padding:24px;">
    <p style="margin:0 0 12px;font-size:15px;"><strong>%s</strong> shared the %s <strong>&ldquo;%s&rdquo;</strong> with you on CloudDrive.</p>
    <p style="margin:0 0 16px;font-size:13px;color:#475569;">Access level: %s</p>
    %s
    <p style="margin:20px 0;">
      <a href="%s" style="display:inline-block;background:#0f172a;color:#ffffff;text-decoration:none;padding:10px 18px;border-radius:8px;font-size:14px;font-weight:600;">Open in CloudDrive</a>
    </p>
    <p style="margin:0;font-size:12px;color:#64748b;word-break:break-all;">Or copy this link: <a href="%s" style="color:#2563eb;">%s</a></p>
  </div>
</body>
</html>`, escSender, itemKind, escItem, escRole, noteHTML, escURL, escURL, escURL)

	return subject, text.String(), htmlBody
}

func sanitizeHeaderValue(raw string) string {
	cleaned := strings.ReplaceAll(raw, "\r", " ")
	cleaned = strings.ReplaceAll(cleaned, "\n", " ")
	return strings.TrimSpace(cleaned)
}

func randomBoundary() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "clouddrive-boundary-fallback"
	}
	return "clouddrive-" + hex.EncodeToString(b[:])
}
