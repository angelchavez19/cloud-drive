package awsclient

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPresignPutAndGetURLs(t *testing.T) {
	s3 := NewS3Client(S3Config{
		Region:         "us-east-1",
		Bucket:         "cloud-drive-files",
		Endpoint:       "http://localhost:4566",
		PublicEndpoint: "http://localhost:4566",
		ForcePathStyle: true,
		Credentials: Credentials{
			AccessKeyID:     "test",
			SecretAccessKey: "test",
		},
	}, nil)
	s3.nowFunc = func() time.Time {
		return time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	}

	putURL, err := s3.PresignPutObject("users/u1/item1/my file.pdf", "application/pdf", 2048, 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignPutObject failed: %v", err)
	}
	parsedPut, err := url.Parse(putURL)
	if err != nil {
		t.Fatalf("parsing presigned PUT URL: %v", err)
	}
	if parsedPut.EscapedPath() != "/cloud-drive-files/users/u1/item1/my%20file.pdf" {
		t.Fatalf("unexpected presigned PUT path: %q", parsedPut.EscapedPath())
	}
	q := parsedPut.Query()
	if q.Get("X-Amz-Algorithm") != "AWS4-HMAC-SHA256" || q.Get("X-Amz-Expires") != "300" || q.Get("X-Amz-Signature") == "" {
		t.Fatalf("missing SigV4 params in %s", putURL)
	}
	if !strings.Contains(q.Get("X-Amz-SignedHeaders"), "content-type") || !strings.Contains(q.Get("X-Amz-SignedHeaders"), "content-length") {
		t.Fatalf("expected content-type and content-length in X-Amz-SignedHeaders, got %q", q.Get("X-Amz-SignedHeaders"))
	}

	getURL, err := s3.PresignGetObject("users/u1/item1/my file.pdf", `inline; filename="my file.pdf"`, "application/pdf", 5*time.Minute)
	if err != nil {
		t.Fatalf("PresignGetObject failed: %v", err)
	}
	parsedGet, err := url.Parse(getURL)
	if err != nil {
		t.Fatalf("parsing presigned GET URL: %v", err)
	}
	if parsedGet.Query().Get("response-content-disposition") != `inline; filename="my file.pdf"` {
		t.Fatalf("unexpected response-content-disposition: %q", parsedGet.Query().Get("response-content-disposition"))
	}

	partURL, err := s3.PresignUploadPart("users/u1/item1/archive.zip", "upload-id-123", 2, 8388608, 15*time.Minute)
	if err != nil {
		t.Fatalf("PresignUploadPart failed: %v", err)
	}
	parsedPart, err := url.Parse(partURL)
	if err != nil {
		t.Fatalf("parsing presigned UploadPart URL: %v", err)
	}
	pq := parsedPart.Query()
	if pq.Get("partNumber") != "2" || pq.Get("uploadId") != "upload-id-123" || pq.Get("X-Amz-Expires") != "900" {
		t.Fatalf("unexpected UploadPart query params: %s", partURL)
	}
	if !strings.Contains(pq.Get("X-Amz-SignedHeaders"), "content-length") {
		t.Fatalf("expected content-length signed in UploadPart URL: %q", pq.Get("X-Amz-SignedHeaders"))
	}
}
