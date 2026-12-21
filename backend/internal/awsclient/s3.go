package awsclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const s3ServiceName = "s3"

var ErrObjectNotFound = errors.New("s3 object not found")

type S3Config struct {
	Region         string
	Bucket         string
	Endpoint       string
	PublicEndpoint string
	ForcePathStyle bool
	Credentials    Credentials
}

type S3ObjectMetadata struct {
	ContentLength int64
	ContentType   string
	ETag          string
}

type S3Client struct {
	cfg        S3Config
	httpClient *http.Client
	nowFunc    func() time.Time
}

func NewS3Client(cfg S3Config, httpClient *http.Client) *S3Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 15 * time.Second}
	}
	if cfg.PublicEndpoint == "" {
		cfg.PublicEndpoint = cfg.Endpoint
	}
	return &S3Client{
		cfg:        cfg,
		httpClient: httpClient,
		nowFunc:    time.Now,
	}
}

func (c *S3Client) objectURL(key string, public bool) string {
	cleanKey := strings.TrimLeft(key, "/")
	endpoint := c.cfg.Endpoint
	if public {
		endpoint = c.cfg.PublicEndpoint
	}

	if endpoint != "" {
		base := strings.TrimRight(endpoint, "/")
		if c.cfg.ForcePathStyle {
			return fmt.Sprintf("%s/%s/%s", base, c.cfg.Bucket, cleanKey)
		}
		if parsed, err := url.Parse(base); err == nil {
			return fmt.Sprintf("%s://%s.%s/%s", parsed.Scheme, c.cfg.Bucket, parsed.Host, cleanKey)
		}
		return fmt.Sprintf("%s/%s/%s", base, c.cfg.Bucket, cleanKey)
	}

	if c.cfg.ForcePathStyle {
		return fmt.Sprintf("https://s3.%s.amazonaws.com/%s/%s", c.cfg.Region, c.cfg.Bucket, cleanKey)
	}
	return fmt.Sprintf("https://%s.s3.%s.amazonaws.com/%s", c.cfg.Bucket, c.cfg.Region, cleanKey)
}

func (c *S3Client) PresignPutObject(key, contentType string, contentLength int64, expires time.Duration) (string, error) {
	if !c.cfg.Credentials.Valid() {
		return "", errors.New("AWS credentials are required to sign S3 URLs")
	}
	if c.cfg.Bucket == "" {
		return "", errors.New("S3 bucket name is not configured")
	}

	headers := map[string]string{}
	if strings.TrimSpace(contentType) != "" {
		headers["content-type"] = strings.TrimSpace(contentType)
	}
	if contentLength > 0 {
		headers["content-length"] = strconv.FormatInt(contentLength, 10)
	}

	return PresignURL(
		http.MethodPut,
		c.objectURL(key, true),
		nil,
		headers,
		c.cfg.Region,
		s3ServiceName,
		c.cfg.Credentials,
		c.nowFunc(),
		expires,
	)
}

func (c *S3Client) PresignGetObject(key, responseDisposition, responseContentType string, expires time.Duration) (string, error) {
	if !c.cfg.Credentials.Valid() {
		return "", errors.New("AWS credentials are required to sign S3 URLs")
	}
	if c.cfg.Bucket == "" {
		return "", errors.New("S3 bucket name is not configured")
	}

	extra := url.Values{}
	if strings.TrimSpace(responseDisposition) != "" {
		extra.Set("response-content-disposition", responseDisposition)
	}
	if strings.TrimSpace(responseContentType) != "" {
		extra.Set("response-content-type", responseContentType)
	}

	return PresignURL(
		http.MethodGet,
		c.objectURL(key, true),
		extra,
		nil,
		c.cfg.Region,
		s3ServiceName,
		c.cfg.Credentials,
		c.nowFunc(),
		expires,
	)
}

func (c *S3Client) HeadObject(ctx context.Context, key string) (*S3ObjectMetadata, error) {
	if !c.cfg.Credentials.Valid() {
		return nil, errors.New("AWS credentials are required for S3 HeadObject")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.objectURL(key, false), nil)
	if err != nil {
		return nil, err
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, c.cfg.Credentials, c.nowFunc(), true)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("S3 HeadObject: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, ErrObjectNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("S3 HeadObject returned status %d", resp.StatusCode)
	}

	length := resp.ContentLength
	if length < 0 {
		if raw := resp.Header.Get("Content-Length"); raw != "" {
			if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil {
				length = parsed
			}
		}
	}

	return &S3ObjectMetadata{
		ContentLength: length,
		ContentType:   resp.Header.Get("Content-Type"),
		ETag:          strings.Trim(resp.Header.Get("ETag"), `"`),
	}, nil
}

func (c *S3Client) DeleteObject(ctx context.Context, key string) error {
	if !c.cfg.Credentials.Valid() {
		return errors.New("AWS credentials are required for S3 DeleteObject")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.objectURL(key, false), nil)
	if err != nil {
		return err
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, c.cfg.Credentials, c.nowFunc(), true)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("S3 DeleteObject: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("S3 DeleteObject returned status %d", resp.StatusCode)
}
