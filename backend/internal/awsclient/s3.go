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
	"sort"
	"strconv"
	"strings"
	"time"
)

const s3ServiceName = "s3"

var (
	ErrObjectNotFound = errors.New("s3 object not found")
	ErrObjectTooLarge = errors.New("s3 object exceeds maximum allowed size")
)

type S3Config struct {
	Region             string
	Bucket             string
	Endpoint           string
	PublicEndpoint     string
	ForcePathStyle     bool
	Credentials        Credentials
	CredentialProvider CredentialProvider
}

type S3ObjectMetadata struct {
	ContentLength int64
	ContentType   string
	ETag          string
	VersionID     string
}

type S3ObjectVersion struct {
	VersionID    string
	LastModified string
	Size         int64
	ETag         string
	IsLatest     bool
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
	if cfg.CredentialProvider == nil {
		cfg.CredentialProvider = NewStaticCredentialsProvider(cfg.Credentials)
	}
	return &S3Client{
		cfg:        cfg,
		httpClient: httpClient,
		nowFunc:    time.Now,
	}
}

func (c *S3Client) resolveCreds(ctx context.Context) (Credentials, error) {
	if c.cfg.CredentialProvider != nil {
		return c.cfg.CredentialProvider.Resolve(ctx)
	}
	if c.cfg.Credentials.Valid() {
		return c.cfg.Credentials, nil
	}
	return Credentials{}, errors.New("AWS credentials are not configured")
}

func (c *S3Client) bucketURL(public bool) string {
	endpoint := c.cfg.Endpoint
	if public {
		endpoint = c.cfg.PublicEndpoint
	}

	if endpoint != "" {
		base := strings.TrimRight(endpoint, "/")
		if c.cfg.ForcePathStyle {
			return fmt.Sprintf("%s/%s", base, c.cfg.Bucket)
		}
		if parsed, err := url.Parse(base); err == nil {
			return fmt.Sprintf("%s://%s.%s", parsed.Scheme, c.cfg.Bucket, parsed.Host)
		}
		return fmt.Sprintf("%s/%s", base, c.cfg.Bucket)
	}

	if c.cfg.ForcePathStyle {
		return fmt.Sprintf("https://s3.%s.amazonaws.com/%s", c.cfg.Region, c.cfg.Bucket)
	}
	return fmt.Sprintf("https://%s.s3.%s.amazonaws.com", c.cfg.Bucket, c.cfg.Region)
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
	creds, err := c.resolveCreds(context.Background())
	if err != nil {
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
		creds,
		c.nowFunc(),
		expires,
	)
}

func (c *S3Client) PresignGetObject(key, responseDisposition, responseContentType string, expires time.Duration) (string, error) {
	return c.PresignGetObjectVersion(key, "", responseDisposition, responseContentType, expires)
}

func (c *S3Client) PresignGetObjectVersion(key, versionID, responseDisposition, responseContentType string, expires time.Duration) (string, error) {
	creds, err := c.resolveCreds(context.Background())
	if err != nil {
		return "", errors.New("AWS credentials are required to sign S3 URLs")
	}
	if c.cfg.Bucket == "" {
		return "", errors.New("S3 bucket name is not configured")
	}

	extra := url.Values{}
	if strings.TrimSpace(versionID) != "" {
		extra.Set("versionId", strings.TrimSpace(versionID))
	}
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
		creds,
		c.nowFunc(),
		expires,
	)
}

func (c *S3Client) HeadObject(ctx context.Context, key string) (*S3ObjectMetadata, error) {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return nil, errors.New("AWS credentials are required for S3 HeadObject")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodHead, c.objectURL(key, false), nil)
	if err != nil {
		return nil, err
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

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
		VersionID:     strings.TrimSpace(resp.Header.Get("x-amz-version-id")),
	}, nil
}

type listVersionsEntry struct {
	Key          string `xml:"Key"`
	VersionID    string `xml:"VersionId"`
	IsLatest     bool   `xml:"IsLatest"`
	LastModified string `xml:"LastModified"`
	ETag         string `xml:"ETag"`
	Size         int64  `xml:"Size"`
}

func (c *S3Client) listRawVersions(ctx context.Context, key string) ([]listVersionsEntry, []listVersionsEntry, error) {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return nil, nil, errors.New("AWS credentials are required for S3 ListObjectVersions")
	}
	if c.cfg.Bucket == "" {
		return nil, nil, errors.New("S3 bucket name is not configured")
	}

	cleanKey := strings.TrimLeft(key, "/")
	q := url.Values{}
	q.Set("prefix", cleanKey)
	q.Set("versions", "")
	rawURL := c.bucketURL(false) + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, nil, fmt.Errorf("S3 ListObjectVersions: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("reading S3 ListObjectVersions response: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf("S3 ListObjectVersions returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		Versions      []listVersionsEntry `xml:"Version"`
		DeleteMarkers []listVersionsEntry `xml:"DeleteMarker"`
	}
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return nil, nil, fmt.Errorf("decoding S3 ListObjectVersions XML: %w", err)
	}

	var versions []listVersionsEntry
	for _, v := range parsed.Versions {
		if strings.TrimLeft(v.Key, "/") == cleanKey {
			versions = append(versions, v)
		}
	}
	var markers []listVersionsEntry
	for _, m := range parsed.DeleteMarkers {
		if strings.TrimLeft(m.Key, "/") == cleanKey {
			markers = append(markers, m)
		}
	}
	return versions, markers, nil
}

func (c *S3Client) ListObjectVersions(ctx context.Context, key string) ([]S3ObjectVersion, error) {
	rawVersions, _, err := c.listRawVersions(ctx, key)
	if err != nil {
		return nil, err
	}
	out := make([]S3ObjectVersion, 0, len(rawVersions))
	for _, v := range rawVersions {
		out = append(out, S3ObjectVersion{
			VersionID:    v.VersionID,
			LastModified: v.LastModified,
			Size:         v.Size,
			ETag:         strings.Trim(v.ETag, `"`),
			IsLatest:     v.IsLatest,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].IsLatest != out[j].IsLatest {
			return out[i].IsLatest
		}
		return out[i].LastModified > out[j].LastModified
	})
	return out, nil
}

func (c *S3Client) CopyObjectVersion(ctx context.Context, key, sourceVersionID, contentType string) (string, error) {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return "", errors.New("AWS credentials are required for S3 CopyObject")
	}
	if c.cfg.Bucket == "" || strings.TrimSpace(sourceVersionID) == "" {
		return "", errors.New("bucket and sourceVersionID are required for CopyObjectVersion")
	}

	cleanKey := strings.TrimLeft(key, "/")
	escapedKey := escapeS3Path(cleanKey)
	copySource := fmt.Sprintf("/%s/%s?versionId=%s", c.cfg.Bucket, escapedKey, url.QueryEscape(strings.TrimSpace(sourceVersionID)))

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.objectURL(cleanKey, false), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("x-amz-copy-source", copySource)
	if strings.TrimSpace(contentType) != "" {
		req.Header.Set("x-amz-metadata-directive", "REPLACE")
		req.Header.Set("Content-Type", strings.TrimSpace(contentType))
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("S3 CopyObjectVersion: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("reading S3 CopyObjectVersion response: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound {
		return "", ErrObjectNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("S3 CopyObjectVersion returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	return strings.TrimSpace(resp.Header.Get("x-amz-version-id")), nil
}

func escapeS3Path(key string) string {
	parts := strings.Split(key, "/")
	for i, part := range parts {
		parts[i] = url.PathEscape(part)
	}
	return strings.Join(parts, "/")
}

func (c *S3Client) DeleteObjectVersion(ctx context.Context, key, versionID string) error {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return errors.New("AWS credentials are required for S3 DeleteObject")
	}

	rawURL := c.objectURL(key, false)
	if strings.TrimSpace(versionID) != "" {
		q := url.Values{}
		q.Set("versionId", strings.TrimSpace(versionID))
		rawURL += "?" + q.Encode()
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, rawURL, nil)
	if err != nil {
		return err
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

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

// DeleteAllObjectVersions permanently purges every version and delete marker
// for a key on versioned buckets, falling back to DeleteObject if unversioned.
func (c *S3Client) DeleteAllObjectVersions(ctx context.Context, key string) error {
	versions, markers, err := c.listRawVersions(ctx, key)
	if err != nil || (len(versions) == 0 && len(markers) == 0) {
		return c.DeleteObject(ctx, key)
	}
	for _, v := range versions {
		if err := c.DeleteObjectVersion(ctx, key, v.VersionID); err != nil {
			return err
		}
	}
	for _, m := range markers {
		if err := c.DeleteObjectVersion(ctx, key, m.VersionID); err != nil {
			return err
		}
	}
	return nil
}

func (c *S3Client) DeleteObject(ctx context.Context, key string) error {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return errors.New("AWS credentials are required for S3 DeleteObject")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.objectURL(key, false), nil)
	if err != nil {
		return err
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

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

func (c *S3Client) GetObject(ctx context.Context, key string, maxBytes int64) ([]byte, string, error) {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return nil, "", errors.New("AWS credentials are required for S3 GetObject")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.objectURL(key, false), nil)
	if err != nil {
		return nil, "", err
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("S3 GetObject: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, "", ErrObjectNotFound
	}
	if resp.StatusCode != http.StatusOK {
		return nil, "", fmt.Errorf("S3 GetObject returned status %d", resp.StatusCode)
	}
	if maxBytes > 0 && resp.ContentLength > maxBytes {
		return nil, "", ErrObjectTooLarge
	}

	var reader io.Reader = resp.Body
	if maxBytes > 0 {
		reader = io.LimitReader(resp.Body, maxBytes+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, "", fmt.Errorf("reading S3 GetObject body: %w", err)
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, "", ErrObjectTooLarge
	}
	return data, resp.Header.Get("Content-Type"), nil
}

func (c *S3Client) PutObject(ctx context.Context, key, contentType, cacheControl string, body []byte) error {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return errors.New("AWS credentials are required for S3 PutObject")
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPut, c.objectURL(key, false), bytes.NewReader(body))
	if err != nil {
		return err
	}
	if strings.TrimSpace(contentType) != "" {
		req.Header.Set("Content-Type", strings.TrimSpace(contentType))
	}
	if strings.TrimSpace(cacheControl) != "" {
		req.Header.Set("Cache-Control", strings.TrimSpace(cacheControl))
	}
	SignRequest(req, body, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("S3 PutObject: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNoContent {
		return fmt.Errorf("S3 PutObject returned status %d", resp.StatusCode)
	}
	return nil
}

type CompletedPart struct {
	PartNumber int    `json:"partNumber" xml:"PartNumber"`
	ETag       string `json:"etag" xml:"ETag"`
}

func (c *S3Client) CreateMultipartUpload(ctx context.Context, key, contentType string) (string, error) {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return "", errors.New("AWS credentials are required for S3 CreateMultipartUpload")
	}
	if c.cfg.Bucket == "" {
		return "", errors.New("S3 bucket name is not configured")
	}

	rawURL := c.objectURL(key, false) + "?uploads="
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, nil)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(contentType) != "" {
		req.Header.Set("Content-Type", strings.TrimSpace(contentType))
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("S3 CreateMultipartUpload: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", fmt.Errorf("reading S3 CreateMultipartUpload response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("S3 CreateMultipartUpload returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	var parsed struct {
		UploadID string `xml:"UploadId"`
	}
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return "", fmt.Errorf("decoding S3 CreateMultipartUpload XML: %w", err)
	}
	if parsed.UploadID == "" {
		return "", errors.New("S3 CreateMultipartUpload returned empty UploadId")
	}
	return parsed.UploadID, nil
}

func (c *S3Client) PresignUploadPart(key, uploadID string, partNumber int, contentLength int64, expires time.Duration) (string, error) {
	creds, err := c.resolveCreds(context.Background())
	if err != nil {
		return "", errors.New("AWS credentials are required to sign S3 UploadPart URLs")
	}
	if c.cfg.Bucket == "" {
		return "", errors.New("S3 bucket name is not configured")
	}
	if uploadID == "" || partNumber < 1 || partNumber > 10000 {
		return "", errors.New("invalid multipart uploadId or partNumber")
	}

	extra := url.Values{}
	extra.Set("partNumber", strconv.Itoa(partNumber))
	extra.Set("uploadId", uploadID)

	headers := map[string]string{}
	if contentLength > 0 {
		headers["content-length"] = strconv.FormatInt(contentLength, 10)
	}

	return PresignURL(
		http.MethodPut,
		c.objectURL(key, true),
		extra,
		headers,
		c.cfg.Region,
		s3ServiceName,
		creds,
		c.nowFunc(),
		expires,
	)
}

func (c *S3Client) CompleteMultipartUpload(ctx context.Context, key, uploadID string, parts []CompletedPart) error {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return errors.New("AWS credentials are required for S3 CompleteMultipartUpload")
	}
	if uploadID == "" || len(parts) == 0 {
		return errors.New("uploadId and parts are required")
	}

	sorted := make([]CompletedPart, len(parts))
	copy(sorted, parts)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].PartNumber < sorted[j].PartNumber
	})
	for i := range sorted {
		etag := strings.TrimSpace(sorted[i].ETag)
		if !strings.HasPrefix(etag, `"`) {
			etag = `"` + strings.Trim(etag, `"`) + `"`
		}
		sorted[i].ETag = etag
	}

	type completePayload struct {
		XMLName xml.Name        `xml:"CompleteMultipartUpload"`
		Xmlns   string          `xml:"xmlns,attr"`
		Parts   []CompletedPart `xml:"Part"`
	}
	xmlBytes, err := xml.Marshal(completePayload{
		Xmlns: "http://s3.amazonaws.com/doc/2006-03-01/",
		Parts: sorted,
	})
	if err != nil {
		return fmt.Errorf("marshaling CompleteMultipartUpload XML: %w", err)
	}

	q := url.Values{}
	q.Set("uploadId", uploadID)
	rawURL := c.objectURL(key, false) + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rawURL, bytes.NewReader(xmlBytes))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/xml")
	SignRequest(req, xmlBytes, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("S3 CompleteMultipartUpload: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading S3 CompleteMultipartUpload response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("S3 CompleteMultipartUpload returned status %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	// S3 can return HTTP 200 with an <Error> body if assembly fails after headers are sent.
	var s3Err struct {
		XMLName xml.Name `xml:"Error"`
		Code    string   `xml:"Code"`
		Message string   `xml:"Message"`
	}
	if err := xml.Unmarshal(body, &s3Err); err == nil && s3Err.Code != "" {
		return fmt.Errorf("S3 CompleteMultipartUpload error (%s): %s", s3Err.Code, s3Err.Message)
	}
	return nil
}

func (c *S3Client) AbortMultipartUpload(ctx context.Context, key, uploadID string) error {
	creds, err := c.resolveCreds(ctx)
	if err != nil {
		return errors.New("AWS credentials are required for S3 AbortMultipartUpload")
	}
	if uploadID == "" {
		return nil
	}

	q := url.Values{}
	q.Set("uploadId", uploadID)
	rawURL := c.objectURL(key, false) + "?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, rawURL, nil)
	if err != nil {
		return err
	}
	SignRequest(req, nil, c.cfg.Region, s3ServiceName, creds, c.nowFunc(), true)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("S3 AbortMultipartUpload: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode == http.StatusNoContent || resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusNotFound {
		return nil
	}
	return fmt.Errorf("S3 AbortMultipartUpload returned status %d", resp.StatusCode)
}
