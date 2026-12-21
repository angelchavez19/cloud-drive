package awsclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestS3ClientMultipartVersioningAndErrorHandling(t *testing.T) {
	var (
		deletedVersions []string
		lastCopySource  string
		return200Error  bool
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") {
			t.Errorf("expected SigV4 Authorization header, got %q", auth)
		}
		q := r.URL.Query()

		switch r.Method {
		case http.MethodPost:
			if q.Has("uploads") {
				w.Header().Set("Content-Type", "application/xml")
				_, _ = w.Write([]byte(`<InitiateMultipartUploadResult><UploadId>up-99</UploadId></InitiateMultipartUploadResult>`))
				return
			}
			if q.Get("uploadId") == "up-99" {
				w.Header().Set("Content-Type", "application/xml")
				if return200Error {
					_, _ = w.Write([]byte(`<Error><Code>InvalidPart</Code><Message>Part mismatch</Message></Error>`))
					return
				}
				_, _ = w.Write([]byte(`<CompleteMultipartUploadResult><ETag>"done"</ETag></CompleteMultipartUploadResult>`))
				return
			}

		case http.MethodGet:
			if q.Has("versions") {
				w.Header().Set("Content-Type", "application/xml")
				_, _ = w.Write([]byte(`
					<ListVersionsResult>
						<Version><Key>users/u1/i1/doc.txt</Key><VersionId>v1</VersionId><IsLatest>false</IsLatest><LastModified>2026-12-20T01:00:00Z</LastModified><ETag>"e1"</ETag><Size>10</Size></Version>
						<Version><Key>users/u1/i1/doc.txt</Key><VersionId>v2</VersionId><IsLatest>true</IsLatest><LastModified>2026-12-20T02:00:00Z</LastModified><ETag>"e2"</ETag><Size>20</Size></Version>
						<Version><Key>users/u1/i1/doc.txt.other</Key><VersionId>v-other</VersionId><IsLatest>true</IsLatest><LastModified>2026-12-20T03:00:00Z</LastModified><ETag>"e3"</ETag><Size>30</Size></Version>
						<DeleteMarker><Key>users/u1/i1/doc.txt</Key><VersionId>dm1</VersionId><IsLatest>false</IsLatest></DeleteMarker>
					</ListVersionsResult>`))
				return
			}
			if strings.HasSuffix(r.URL.Path, "/big.bin") {
				w.Header().Set("Content-Type", "application/octet-stream")
				_, _ = w.Write(make([]byte, 1024))
				return
			}
			w.WriteHeader(http.StatusNotFound)

		case http.MethodHead:
			if strings.HasSuffix(r.URL.Path, "/missing.txt") {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Length", "42")
			w.Header().Set("x-amz-version-id", "v2")
			w.WriteHeader(http.StatusOK)

		case http.MethodPut:
			if cs := r.Header.Get("x-amz-copy-source"); cs != "" {
				lastCopySource = cs
				w.Header().Set("x-amz-version-id", "v3")
				_, _ = w.Write([]byte(`<CopyObjectResult><ETag>"e3"</ETag></CopyObjectResult>`))
				return
			}
			w.WriteHeader(http.StatusOK)

		case http.MethodDelete:
			if vid := q.Get("versionId"); vid != "" {
				deletedVersions = append(deletedVersions, vid)
			}
			w.WriteHeader(http.StatusNoContent)
		}
	}))
	defer srv.Close()

	client := NewS3Client(S3Config{
		Region:         "us-east-1",
		Bucket:         "test-bucket",
		Endpoint:       srv.URL,
		ForcePathStyle: true,
		Credentials:    Credentials{AccessKeyID: "AKIA", SecretAccessKey: "SECRET"},
	}, srv.Client())
	ctx := context.Background()

	// Multipart create + presign + complete + HTTP 200 <Error> detection
	uploadID, err := client.CreateMultipartUpload(ctx, "users/u1/i1/big.bin", "application/octet-stream")
	if err != nil || uploadID != "up-99" {
		t.Fatalf("CreateMultipartUpload: id=%q err=%v", uploadID, err)
	}
	partURL, err := client.PresignUploadPart("users/u1/i1/big.bin", uploadID, 1, 5242880, 5*time.Minute)
	if err != nil || !strings.Contains(partURL, "uploadId=up-99") || !strings.Contains(partURL, "partNumber=1") {
		t.Fatalf("unexpected PresignUploadPart URL: %q err=%v", partURL, err)
	}
	if err := client.CompleteMultipartUpload(ctx, "users/u1/i1/big.bin", uploadID, []CompletedPart{{PartNumber: 1, ETag: "abc"}}); err != nil {
		t.Fatalf("CompleteMultipartUpload failed: %v", err)
	}
	return200Error = true
	if err := client.CompleteMultipartUpload(ctx, "users/u1/i1/big.bin", uploadID, []CompletedPart{{PartNumber: 1, ETag: "abc"}}); err == nil || !strings.Contains(err.Error(), "InvalidPart") {
		t.Fatalf("expected S3 HTTP-200 <Error> to fail CompleteMultipartUpload, got: %v", err)
	}

	// HeadObject 404 & GetObject size cap
	if _, err := client.HeadObject(ctx, "users/u1/i1/missing.txt"); !errors.Is(err, ErrObjectNotFound) {
		t.Fatalf("expected ErrObjectNotFound, got %v", err)
	}
	if _, _, err := client.GetObject(ctx, "users/u1/i1/big.bin", 100); !errors.Is(err, ErrObjectTooLarge) {
		t.Fatalf("expected ErrObjectTooLarge, got %v", err)
	}

	// ListObjectVersions filters exact key and orders latest first
	versions, err := client.ListObjectVersions(ctx, "users/u1/i1/doc.txt")
	if err != nil {
		t.Fatalf("ListObjectVersions failed: %v", err)
	}
	if len(versions) != 2 || versions[0].VersionID != "v2" || !versions[0].IsLatest || versions[1].VersionID != "v1" {
		t.Fatalf("unexpected versions: %+v", versions)
	}

	// PresignGetObjectVersion includes versionId
	vURL, err := client.PresignGetObjectVersion("users/u1/i1/doc.txt", "v1", `attachment; filename="doc.txt"`, "text/plain", 5*time.Minute)
	if err != nil || !strings.Contains(vURL, "versionId=v1") {
		t.Fatalf("expected versionId=v1 in presigned URL, got %q err=%v", vURL, err)
	}

	// CopyObjectVersion sends properly formatted x-amz-copy-source
	newVer, err := client.CopyObjectVersion(ctx, "users/u1/i1/doc.txt", "v1", "text/plain")
	if err != nil || newVer != "v3" || !strings.Contains(lastCopySource, "/test-bucket/users/u1/i1/doc.txt?versionId=v1") {
		t.Fatalf("CopyObjectVersion unexpected: newVer=%q copySource=%q err=%v", newVer, lastCopySource, err)
	}

	// DeleteAllObjectVersions purges both versions and delete markers
	if err := client.DeleteAllObjectVersions(ctx, "users/u1/i1/doc.txt"); err != nil {
		t.Fatalf("DeleteAllObjectVersions failed: %v", err)
	}
	if len(deletedVersions) != 3 {
		t.Fatalf("expected 3 version/marker deletions (v1, v2, dm1), got %v", deletedVersions)
	}
}

func TestSQSClientSendReceiveDeleteAndSigV4(t *testing.T) {
	var seenActions []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth := r.Header.Get("Authorization"); !strings.HasPrefix(auth, "AWS4-HMAC-SHA256 ") {
			t.Errorf("expected SigV4 Authorization header on SQS call, got %q", auth)
		}
		raw, _ := io.ReadAll(r.Body)
		bodyStr := string(raw)
		switch {
		case strings.Contains(bodyStr, "Action=SendMessage"):
			seenActions = append(seenActions, "SendMessage")
			_, _ = w.Write([]byte(`<SendMessageResponse><SendMessageResult><MessageId>m1</MessageId></SendMessageResult></SendMessageResponse>`))
		case strings.Contains(bodyStr, "Action=ReceiveMessage"):
			seenActions = append(seenActions, "ReceiveMessage")
			_, _ = w.Write([]byte(`<ReceiveMessageResponse><ReceiveMessageResult><Message><MessageId>m1</MessageId><ReceiptHandle>rh-1</ReceiptHandle><Body>{"hello":"sqs"}</Body></Message></ReceiveMessageResult></ReceiveMessageResponse>`))
		case strings.Contains(bodyStr, "Action=DeleteMessage"):
			seenActions = append(seenActions, "DeleteMessage")
			_, _ = w.Write([]byte(`<DeleteMessageResponse/>`))
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	}))
	defer srv.Close()

	sqs := NewSQSClient(SQSConfig{
		Region:      "us-east-1",
		QueueURL:    srv.URL + "/000000000000/cloud-drive-thumbnails",
		Credentials: Credentials{AccessKeyID: "AKIA", SecretAccessKey: "SECRET"},
	}, srv.Client())

	ctx := context.Background()
	if err := sqs.SendMessage(ctx, `{"hello":"sqs"}`); err != nil {
		t.Fatalf("SendMessage failed: %v", err)
	}
	msgs, err := sqs.ReceiveMessages(ctx, 5, 1)
	if err != nil {
		t.Fatalf("ReceiveMessages failed: %v", err)
	}
	if len(msgs) != 1 || msgs[0].MessageID != "m1" || msgs[0].ReceiptHandle != "rh-1" || msgs[0].Body != `{"hello":"sqs"}` {
		t.Fatalf("unexpected SQS messages: %+v", msgs)
	}
	if err := sqs.DeleteMessage(ctx, msgs[0].ReceiptHandle); err != nil {
		t.Fatalf("DeleteMessage failed: %v", err)
	}
	if len(seenActions) != 3 {
		t.Fatalf("expected Send/Receive/Delete actions, got %v", seenActions)
	}
}
