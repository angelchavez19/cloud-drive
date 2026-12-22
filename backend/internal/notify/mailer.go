package notify

import (
	"context"
	"fmt"
	"html"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	mail "github.com/wneessen/go-mail"

	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/config"
)

// ShareEmail describes an invitation email sent when a file or folder is shared.
type ShareEmail struct {
	RecipientEmail string `json:"recipientEmail"`
	OwnerEmail     string `json:"ownerEmail"`
	ItemName       string `json:"itemName"`
	ItemType       string `json:"itemType"` // "FILE" or "FOLDER"
	Role           string `json:"role"`     // "viewer" or "editor"
	ShareURL       string `json:"shareUrl"`
	Message        string `json:"message,omitempty"`
}

// DeliveryResult summarizes what happened when sending or enqueueing a share notification.
type DeliveryResult struct {
	Provider  string
	MessageID string
	Queued    bool
	Simulated bool
}

// ShareMailer delivers (or enqueues) share invitation emails.
type ShareMailer interface {
	SendShareEmail(ctx context.Context, email ShareEmail) (DeliveryResult, error)
}

// Mailer delivers share invitation emails synchronously via Amazon SES v2,
// wneessen/go-mail (SMTP), or structured dev logs when no provider is configured.
type Mailer struct {
	ses        *awsclient.SESClient
	smtpCfg    smtpConfig
	logger     *slog.Logger
	sendGoMail func(ctx context.Context, host string, opts []mail.Option, msg *mail.Msg) error
}

type smtpConfig struct {
	host      string
	port      string
	username  string
	password  string
	from      string
	tlsPolicy string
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
	tlsPolicy := strings.ToLower(strings.TrimSpace(cfg.SMTPTLSPolicy))
	if tlsPolicy == "" {
		tlsPolicy = "auto"
	}
	return &Mailer{
		ses: sesClient,
		smtpCfg: smtpConfig{
			host:      cfg.SMTPHost,
			port:      cfg.SMTPPort,
			username:  cfg.SMTPUsername,
			password:  cfg.SMTPPassword,
			from:      smtpFrom,
			tlsPolicy: tlsPolicy,
		},
		logger:     logger,
		sendGoMail: defaultSendGoMail,
	}
}

// ProviderName reports which outbound provider will handle emails ("ses", "smtp", or "log").
func (m *Mailer) ProviderName() string {
	if m.ses != nil && m.ses.Enabled() {
		return "ses"
	}
	if m.smtpCfg.enabled() {
		return "smtp"
	}
	return "log"
}

// HasRealProvider reports whether SES or SMTP is configured for actual email delivery.
func (m *Mailer) HasRealProvider() bool {
	return m.ProviderName() != "log"
}

func defaultSendGoMail(ctx context.Context, host string, opts []mail.Option, msg *mail.Msg) error {
	client, err := mail.NewClient(host, opts...)
	if err != nil {
		return fmt.Errorf("creating go-mail SMTP client: %w", err)
	}
	if err := client.DialAndSendWithContext(ctx, msg); err != nil {
		return fmt.Errorf("sending email via go-mail SMTP: %w", err)
	}
	return nil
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
		if err := m.deliverSMTP(ctx, email, subject, textBody, htmlBody); err != nil {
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

func (m *Mailer) deliverSMTP(ctx context.Context, email ShareEmail, subject, textBody, htmlBody string) error {
	msg, err := buildGoMailMessage(m.smtpCfg.from, email, subject, textBody, htmlBody)
	if err != nil {
		return err
	}
	opts, err := buildGoMailOptions(m.smtpCfg)
	if err != nil {
		return err
	}
	return m.sendGoMail(ctx, m.smtpCfg.host, opts, msg)
}

func buildGoMailMessage(from string, email ShareEmail, subject, textBody, htmlBody string) (*mail.Msg, error) {
	msg := mail.NewMsg()
	if err := msg.From(sanitizeHeaderValue(from)); err != nil {
		return nil, fmt.Errorf("invalid SMTP sender address: %w", err)
	}
	if err := msg.To(sanitizeHeaderValue(email.RecipientEmail)); err != nil {
		return nil, fmt.Errorf("invalid recipient address: %w", err)
	}
	if replyTo := sanitizeHeaderValue(email.OwnerEmail); replyTo != "" {
		if err := msg.ReplyTo(replyTo); err != nil {
			return nil, fmt.Errorf("invalid reply-to address: %w", err)
		}
	}
	msg.Subject(sanitizeHeaderValue(subject))
	msg.SetBodyString(mail.TypeTextPlain, textBody)
	msg.AddAlternativeString(mail.TypeTextHTML, htmlBody)
	return msg, nil
}

func buildGoMailOptions(cfg smtpConfig) ([]mail.Option, error) {
	port := 587
	if rawPort := strings.TrimSpace(cfg.port); rawPort != "" {
		parsed, err := strconv.Atoi(rawPort)
		if err != nil || parsed <= 0 || parsed > 65535 {
			return nil, fmt.Errorf("invalid SMTP_PORT %q", cfg.port)
		}
		port = parsed
	}

	opts := []mail.Option{
		mail.WithPort(port),
		mail.WithTimeout(15 * time.Second),
	}

	if cfg.username != "" || cfg.password != "" {
		opts = append(opts,
			mail.WithSMTPAuth(mail.SMTPAuthAutoDiscover),
			mail.WithUsername(cfg.username),
			mail.WithPassword(cfg.password),
		)
	}

	switch strings.ToLower(strings.TrimSpace(cfg.tlsPolicy)) {
	case "none":
		opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
	case "mandatory":
		if port == 465 {
			opts = append(opts, mail.WithSSLPort(false))
		} else {
			opts = append(opts, mail.WithTLSPolicy(mail.TLSMandatory))
		}
	case "opportunistic":
		opts = append(opts, mail.WithTLSPolicy(mail.TLSOpportunistic))
	default: // "auto"
		if port == 465 {
			opts = append(opts, mail.WithSSLPort(false))
		} else if isLocalSMTPHost(cfg.host) && port == 1025 {
			opts = append(opts, mail.WithTLSPolicy(mail.NoTLS))
		} else {
			opts = append(opts, mail.WithTLSPolicy(mail.TLSOpportunistic))
		}
	}

	return opts, nil
}

func isLocalSMTPHost(host string) bool {
	lower := strings.ToLower(strings.TrimSpace(host))
	return lower == "localhost" || lower == "127.0.0.1" || lower == "::1" || lower == "mailpit" || lower == "mailhog"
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
