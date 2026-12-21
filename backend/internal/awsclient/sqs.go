package awsclient

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const sqsServiceName = "sqs"

type SQSConfig struct {
	Region             string
	QueueURL           string
	Credentials        Credentials
	CredentialProvider CredentialProvider
}

type SQSMessage struct {
	MessageID     string `xml:"MessageId"`
	ReceiptHandle string `xml:"ReceiptHandle"`
	Body          string `xml:"Body"`
}

type SQSClient struct {
	cfg        SQSConfig
	httpClient *http.Client
	nowFunc    func() time.Time
}

func NewSQSClient(cfg SQSConfig, httpClient *http.Client) *SQSClient {
	if httpClient == nil {
		// Allow enough timeout for 20-second SQS long polling.
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	if cfg.CredentialProvider == nil {
		cfg.CredentialProvider = NewStaticCredentialsProvider(cfg.Credentials)
	}
	return &SQSClient{
		cfg:        cfg,
		httpClient: httpClient,
		nowFunc:    time.Now,
	}
}

func (c *SQSClient) Enabled() bool {
	return strings.TrimSpace(c.cfg.QueueURL) != "" && c.cfg.CredentialProvider != nil && c.cfg.CredentialProvider.Available()
}

func (c *SQSClient) call(ctx context.Context, form url.Values, xmlResp any) error {
	if !c.Enabled() {
		return errors.New("SQS queue URL or AWS credentials are not configured")
	}
	creds, err := c.cfg.CredentialProvider.Resolve(ctx)
	if err != nil {
		return fmt.Errorf("resolving AWS credentials for SQS: %w", err)
	}

	form.Set("Version", "2012-11-05")
	payload := []byte(form.Encode())

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.cfg.QueueURL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded; charset=utf-8")
	SignRequest(req, payload, c.cfg.Region, sqsServiceName, creds, c.nowFunc(), false)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("calling SQS %s: %w", form.Get("Action"), err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading SQS %s response: %w", form.Get("Action"), err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("SQS %s returned status %d: %s", form.Get("Action"), resp.StatusCode, strings.TrimSpace(string(body)))
	}

	if xmlResp != nil && len(bytes.TrimSpace(body)) > 0 {
		if err := xml.Unmarshal(body, xmlResp); err != nil {
			return fmt.Errorf("decoding SQS %s XML: %w", form.Get("Action"), err)
		}
	}
	return nil
}

func (c *SQSClient) ReceiveMessages(ctx context.Context, maxMessages, waitTimeSeconds int) ([]SQSMessage, error) {
	if maxMessages <= 0 {
		maxMessages = 5
	}
	if maxMessages > 10 {
		maxMessages = 10
	}
	if waitTimeSeconds < 0 {
		waitTimeSeconds = 0
	}
	if waitTimeSeconds > 20 {
		waitTimeSeconds = 20
	}

	form := url.Values{}
	form.Set("Action", "ReceiveMessage")
	form.Set("MaxNumberOfMessages", strconv.Itoa(maxMessages))
	form.Set("WaitTimeSeconds", strconv.Itoa(waitTimeSeconds))

	var parsed struct {
		Messages []SQSMessage `xml:"ReceiveMessageResult>Message"`
	}
	if err := c.call(ctx, form, &parsed); err != nil {
		return nil, err
	}
	return parsed.Messages, nil
}

func (c *SQSClient) DeleteMessage(ctx context.Context, receiptHandle string) error {
	if strings.TrimSpace(receiptHandle) == "" {
		return nil
	}
	form := url.Values{}
	form.Set("Action", "DeleteMessage")
	form.Set("ReceiptHandle", receiptHandle)
	return c.call(ctx, form, nil)
}

func (c *SQSClient) SendMessage(ctx context.Context, messageBody string) error {
	form := url.Values{}
	form.Set("Action", "SendMessage")
	form.Set("MessageBody", messageBody)
	return c.call(ctx, form, nil)
}
