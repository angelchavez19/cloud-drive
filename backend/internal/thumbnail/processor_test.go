package thumbnail

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/drive"
)

func TestProcessorEndToEndSQSEventGeneratesThumbnailAndSkipsUnsupported(t *testing.T) {
	var (
		mu       sync.Mutex
		s3Objs   = make(map[string][]byte)
		s3Gets   = make(map[string]int)
		ddbItems = make(map[string]map[string]awsclient.AttrValue)
	)

	mockAWS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if target := r.Header.Get("X-Amz-Target"); strings.HasPrefix(target, "DynamoDB_20120810.") {
			action := strings.TrimPrefix(target, "DynamoDB_20120810.")
			var body map[string]json.RawMessage
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			defer mu.Unlock()
			switch action {
			case "PutItem":
				var item map[string]awsclient.AttrValue
				_ = json.Unmarshal(body["Item"], &item)
				k := awsclient.GetS(item, "PK") + "|" + awsclient.GetS(item, "SK")
				ddbItems[k] = item
				_ = json.NewEncoder(w).Encode(map[string]any{})
			case "GetItem":
				var key map[string]awsclient.AttrValue
				_ = json.Unmarshal(body["Key"], &key)
				k := awsclient.GetS(key, "PK") + "|" + awsclient.GetS(key, "SK")
				if it, ok := ddbItems[k]; ok {
					_ = json.NewEncoder(w).Encode(map[string]any{"Item": it})
				} else {
					_ = json.NewEncoder(w).Encode(map[string]any{})
				}
			case "UpdateItem":
				var key map[string]awsclient.AttrValue
				_ = json.Unmarshal(body["Key"], &key)
				var updateExpr string
				_ = json.Unmarshal(body["UpdateExpression"], &updateExpr)
				var vals map[string]awsclient.AttrValue
				_ = json.Unmarshal(body["ExpressionAttributeValues"], &vals)
				k := awsclient.GetS(key, "PK") + "|" + awsclient.GetS(key, "SK")
				it, ok := ddbItems[k]
				if !ok {
					w.WriteHeader(http.StatusBadRequest)
					_ = json.NewEncoder(w).Encode(map[string]any{
						"__type":  "com.amazonaws.dynamodb.v20120810#ConditionalCheckFailedException",
						"message": "not found",
					})
					return
				}
				if ts, exists := vals[":ts"]; exists {
					it["thumbnailStatus"] = ts
				}
				if tk, exists := vals[":tk"]; exists {
					it["thumbnailKey"] = tk
				} else if strings.Contains(updateExpr, "REMOVE thumbnailKey") {
					delete(it, "thumbnailKey")
				}
				_ = json.NewEncoder(w).Encode(map[string]any{})
			}
			return
		}

		// S3 mock
		mu.Lock()
		defer mu.Unlock()
		switch r.Method {
		case http.MethodGet:
			s3Gets[r.URL.Path]++
			data, ok := s3Objs[r.URL.Path]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			_, _ = w.Write(data)
		case http.MethodPut:
			data, _ := io.ReadAll(r.Body)
			s3Objs[r.URL.Path] = data
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer mockAWS.Close()

	creds := awsclient.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}
	s3Client := awsclient.NewS3Client(awsclient.S3Config{
		Region:         "us-east-1",
		Bucket:         "test-bucket",
		Endpoint:       mockAWS.URL,
		ForcePathStyle: true,
		Credentials:    creds,
	}, mockAWS.Client())
	ddbClient := awsclient.NewDynamoDBClient(awsclient.DynamoConfig{
		Region:      "us-east-1",
		TableName:   "test-table",
		Endpoint:    mockAWS.URL,
		Credentials: creds,
	}, mockAWS.Client())

	store := drive.NewStore(ddbClient)
	proc := NewProcessor(s3Client, store, 25*1024*1024, nil)

	// 1. Seed a PNG image in S3 and DynamoDB
	srcImg := image.NewRGBA(image.Rect(0, 0, 800, 600))
	for y := 0; y < 600; y++ {
		for x := 0; x < 800; x++ {
			srcImg.SetRGBA(x, y, color.RGBA{R: 16, G: 185, B: 129, A: 255})
		}
	}
	var pngBuf bytes.Buffer
	_ = png.Encode(&pngBuf, srcImg)

	imgKey := "users/user-1/item-img/holiday_photo.png"
	s3Objs["/test-bucket/"+imgKey] = pngBuf.Bytes()
	if err := store.PutItem(context.Background(), drive.Item{
		ID:              "item-img",
		OwnerSub:        "user-1",
		ParentID:        drive.RootFolderID,
		Type:            drive.ItemTypeFile,
		Name:            "holiday photo.png",
		MimeType:        "image/png",
		Size:            int64(pngBuf.Len()),
		Status:          drive.StatusActive,
		S3Key:           imgKey,
		ThumbnailStatus: drive.ThumbnailStatusPending,
		CreatedAt:       "2026-12-20T00:00:00Z",
		UpdatedAt:       "2026-12-20T00:00:00Z",
	}); err != nil {
		t.Fatalf("seeding image item: %v", err)
	}

	// Simulate S3 ObjectCreated SQS event
	sqsBody := `{"Records":[{"eventName":"ObjectCreated:Put","s3":{"bucket":{"name":"test-bucket"},"object":{"key":"users/user-1/item-img/holiday_photo.png"}}}]}`
	if err := proc.ProcessSQSBody(context.Background(), sqsBody); err != nil {
		t.Fatalf("ProcessSQSBody failed: %v", err)
	}

	// Verify thumbnail uploaded under thumbnails/ prefix and DynamoDB updated to READY
	thumbBytes, ok := s3Objs["/test-bucket/thumbnails/user-1/item-img.jpg"]
	if !ok || len(thumbBytes) == 0 {
		t.Fatalf("expected thumbnail object to be uploaded to thumbnails/user-1/item-img.jpg")
	}
	decoded, err := jpeg.Decode(bytes.NewReader(thumbBytes))
	if err != nil {
		t.Fatalf("decoding stored thumbnail JPEG: %v", err)
	}
	if decoded.Bounds().Dx() != 400 || decoded.Bounds().Dy() != 300 {
		t.Fatalf("expected 400x300 thumbnail, got %dx%d", decoded.Bounds().Dx(), decoded.Bounds().Dy())
	}

	updatedItem, found, err := store.GetItem(context.Background(), "user-1", "item-img")
	if err != nil || !found {
		t.Fatalf("loading updated item: err=%v found=%v", err, found)
	}
	if updatedItem.ThumbnailStatus != drive.ThumbnailStatusReady || updatedItem.ThumbnailKey != "thumbnails/user-1/item-img.jpg" {
		t.Fatalf("unexpected thumbnail metadata on item: %+v", updatedItem)
	}

	// 2. Idempotency: re-delivering the same SQS event must NOT download from S3 again
	if err := proc.ProcessSQSBody(context.Background(), sqsBody); err != nil {
		t.Fatalf("second ProcessSQSBody failed: %v", err)
	}
	if s3Gets["/test-bucket/"+imgKey] != 1 {
		t.Fatalf("expected exactly 1 S3 GET (idempotent skip on replay), got %d", s3Gets["/test-bucket/"+imgKey])
	}

	// 3. Unsupported type (.zip) must be skipped BEFORE downloading from S3
	zipKey := "users/user-1/item-zip/archive.zip"
	s3Objs["/test-bucket/"+zipKey] = []byte("PK\x03\x04dummy")
	_ = store.PutItem(context.Background(), drive.Item{
		ID:       "item-zip",
		OwnerSub: "user-1",
		ParentID: drive.RootFolderID,
		Type:     drive.ItemTypeFile,
		Name:     "archive.zip",
		MimeType: "application/zip",
		Size:     10,
		Status:   drive.StatusActive,
		S3Key:    zipKey,
	})
	zipEvent := `{"Records":[{"eventName":"ObjectCreated:Put","s3":{"bucket":{"name":"test-bucket"},"object":{"key":"users/user-1/item-zip/archive.zip"}}}]}`
	if err := proc.ProcessSQSBody(context.Background(), zipEvent); err != nil {
		t.Fatalf("ProcessSQSBody for zip failed: %v", err)
	}
	if s3Gets["/test-bucket/"+zipKey] != 0 {
		t.Fatalf("expected 0 S3 GETs for excluded .zip file, got %d", s3Gets["/test-bucket/"+zipKey])
	}
	zipItem, _, _ := store.GetItem(context.Background(), "user-1", "item-zip")
	if zipItem.ThumbnailStatus != drive.ThumbnailStatusNone {
		t.Fatalf("expected ThumbnailStatus=NONE for .zip, got %q", zipItem.ThumbnailStatus)
	}
}
