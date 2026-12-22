package awsclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const sesServiceName = "ses"

type SESConfig struct {
	Region             string
	FromEmail          string
	Endpoint           string
	Credentials        Credentials
	CredentialProvider CredentialProvider
}

type SESClient struct {
	cfg        SESConfig
	httpClient *http.Client
	nowFunc    func() time.Time
}

type SendEmailInput struct {
	From     string
	To       []string
	ReplyTo  []string
	Subject  string
	TextBody string
	HTMLBody string
}

func NewSESClient(cfg SESConfig, httpClient *http.Client) *SESClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	if cfg.CredentialProvider == nil {
		cfg.CredentialProvider = NewStaticCredentialsProvider(cfg.Credentials)
	}
	return &SESClient{
		cfg:        cfg,
		httpClient: httpClient,
		nowFunc:    time.Now,
	}
}

func (c *SESClient) Enabled() bool {
	return strings.TrimSpace(c.cfg.FromEmail) != "" &&
		strings.TrimSpace(c.cfg.Region) != "" &&
		c.cfg.CredentialProvider != nil &&
		c.cfg.CredentialProvider.Available()
}

func (c *SESClient) endpointURL() string {
	if ep := strings.TrimRight(strings.TrimSpace(c.cfg.Endpoint), "/"); ep != "" {
		return ep + "/v2/email/outbound-emails"
	}
	return fmt.Sprintf("https://email.%s.amazonaws.com/v2/email/outbound-emails", c.cfg.Region)
}

// SendEmail sends a simple UTF-8 text+HTML email via the Amazon SES v2 API.
func (c *SESClient) SendEmail(ctx context.Context, input SendEmailInput) (string, error) {
	if !c.Enabled() {
		return "", errors.New("SES sender email or AWS credentials are not configured")
	}
	from := strings.TrimSpace(input.From)
	if from == "" {
		from = strings.TrimSpace(c.cfg.FromEmail)
	}
	if from == "" || len(input.To) == 0 {
		return "", errors.New("sender and at least one recipient are required")
	}

	creds, err := c.cfg.CredentialProvider.Resolve(ctx)
	if err != nil {
		return "", fmt.Errorf("resolving AWS credentials for SES: %w", err)
	}

	bodyContent := map[string]any{
		"Text": map[string]string{
			"Data":    input.TextBody,
			"Charset": "UTF-8",
		},
	}
	if strings.TrimSpace(input.HTMLBody) != "" {
		bodyContent["Html"] = map[string]string{
			"Data":    input.HTMLBody,
			"Charset": "UTF-8",
		}
	}

	reqBody := map[string]any{
		"FromEmailAddress": from,
		"Destination": map[string]any{
			"ToAddresses": input.To,
		},
		"Content": map[string]any{
			"Simple": map[string]any{
				"Subject": map[string]string{
					"Data":    input.Subject,
					"Charset": "UTF-8",
				},
				"Body": bodyContent,
			},
		},
	}
	if len(input.ReplyTo) > 0 {
		reqBody["ReplyToAddresses"] = input.ReplyTo
	}

	payload, err := json.Marshal(reqBody)
	if err != nil {
		return "", fmt.Errorf("marshaling SES payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpointURL(), bytes.NewReader(payload))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	SignRequest(req, payload, c.cfg.Region, sesServiceName, creds, c.nowFunc(), false)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("calling SES SendEmail: %w", err)
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("reading SES response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("SES SendEmail returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}

	var parsed struct {
		MessageID string `json:"MessageId"`
	}
	_ = json.Unmarshal(respBytes, &parsed)
	return parsed.MessageID, nil
}
