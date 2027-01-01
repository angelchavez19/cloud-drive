package drive

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDriveValidationSearchRecentAndCrossUserIsolation(t *testing.T) {
	// Small 100-byte quota to also verify version quota enforcement
	env := newMockDriveEnv(t, 100, 100)
	defer env.Close()

	// 1. Invalid folder names rejected (400)
	for _, bad := range []string{"", "   ", ".", "..", "bad/name", `bad\name`, "ctrl\x00char"} {
		rec := env.doJSON("user-a", http.MethodPost, "/api/folders", map[string]any{
			"parentId": RootFolderID,
			"name":     bad,
		})
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid folder name %q, got %d", bad, rec.Code)
		}
	}

	// 2. Upload two files for User A
	upload := func(user, name string, data []byte) Item {
		initRec := env.doJSON(user, http.MethodPost, "/api/files/upload-url", map[string]any{
			"parentId": RootFolderID,
			"name":     name,
			"mimeType": "text/plain",
			"size":     len(data),
		})
		if initRec.Code != http.StatusCreated {
			t.Fatalf("init upload %s failed: %d %s", name, initRec.Code, initRec.Body.String())
		}
		var initResp UploadInitResult
		_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
		putReq, _ := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(data))
		putReq.Header.Set("Content-Type", "text/plain")
		resp, err := env.server.Client().Do(putReq)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT %s failed: %v", name, err)
		}
		resp.Body.Close()
		compRec := env.doJSON(user, http.MethodPost, "/api/files/"+initResp.Item.ID+"/complete", nil)
		if compRec.Code != http.StatusOK {
			t.Fatalf("complete %s failed: %d", name, compRec.Code)
		}
		var compResp struct {
			Item Item `json:"item"`
		}
		_ = json.Unmarshal(compRec.Body.Bytes(), &compResp)
		return compResp.Item
	}

	roadmap := upload("user-a", "Q4-Roadmap.txt", []byte("thirty bytes of roadmap text!!")) // 30 B
	_ = upload("user-a", "budget.txt", []byte("twenty bytes budget!"))                       // 20 B (total 50 B)

	// 3. Case-insensitive search
	searchRec := env.doJSON("user-a", http.MethodGet, "/api/items?q=roadmap", nil)
	if searchRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on search, got %d", searchRec.Code)
	}
	var searchResp ListItemsResult
	_ = json.Unmarshal(searchRec.Body.Bytes(), &searchResp)
	if len(searchResp.Items) != 1 || searchResp.Items[0].ID != roadmap.ID {
		t.Fatalf("expected search to match Q4-Roadmap.txt, got %+v", searchResp.Items)
	}

	// 4. Recent view returns both active files
	recentRec := env.doJSON("user-a", http.MethodGet, "/api/items?view=recent", nil)
	if recentRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on recent view, got %d", recentRec.Code)
	}
	var recentResp ListItemsResult
	_ = json.Unmarshal(recentRec.Body.Bytes(), &recentResp)
	if len(recentResp.Items) != 2 {
		t.Fatalf("expected 2 items in recent view, got %d", len(recentResp.Items))
	}

	// 5. Cross-user isolation: user-b cannot download, list versions, share, or delete user-a's file
	for _, tc := range []struct {
		method string
		path   string
		body   any
	}{
		{http.MethodGet, "/api/files/" + roadmap.ID + "/download-url", nil},
		{http.MethodGet, "/api/files/" + roadmap.ID + "/versions", nil},
		{http.MethodPost, "/api/items/" + roadmap.ID + "/share", map[string]any{"expiresInHours": 24}},
		{http.MethodDelete, "/api/items/" + roadmap.ID, nil},
	} {
		rec := env.doJSON("user-b", tc.method, tc.path, tc.body)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("cross-user %s %s expected 404, got %d", tc.method, tc.path, rec.Code)
		}
	}

	// 6. Public share rejects password shorter than 4 characters (400)
	shortPwRec := env.doJSON("user-a", http.MethodPost, "/api/items/"+roadmap.ID+"/share", map[string]any{
		"expiresInHours": 24,
		"password":       "123",
	})
	if shortPwRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for short share password, got %d", shortPwRec.Code)
	}

	// 7. Uploading a new version that exceeds remaining quota (50 used + delta 60 > 100) returns 413
	overQuotaVer := env.doJSON("user-a", http.MethodPost, "/api/files/"+roadmap.ID+"/versions/upload-url", map[string]any{
		"mimeType": "text/plain",
		"size":     90, // delta = 90 - 30 = 60 -> 50 + 60 = 110 > 100
	})
	if overQuotaVer.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 quota_exceeded on oversized version, got %d: %s", overQuotaVer.Code, overQuotaVer.Body.String())
	}
}

func TestConcurrentUploadsRespectAtomicQuotaLimit(t *testing.T) {
	// Quota limit = 100 bytes; 5 concurrent 40-byte uploads start while usage is 0.
	// Strictly 2 (80 bytes) may succeed; 3 must fail with 413 and clean up S3 + DynamoDB.
	env := newMockDriveEnv(t, 100, 100)
	defer env.Close()

	const (
		user      = "user-race"
		fileCount = 5
		fileSize  = 40
	)
	payload := bytes.Repeat([]byte("a"), fileSize)

	itemIDs := make([]string, fileCount)
	for i := 0; i < fileCount; i++ {
		initRec := env.doJSON(user, http.MethodPost, "/api/files/upload-url", map[string]any{
			"parentId": RootFolderID,
			"name":     fmt.Sprintf("race-%d.bin", i),
			"mimeType": "application/octet-stream",
			"size":     fileSize,
		})
		if initRec.Code != http.StatusCreated {
			t.Fatalf("init %d failed: %d %s", i, initRec.Code, initRec.Body.String())
		}
		var initResp UploadInitResult
		_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
		itemIDs[i] = initResp.Item.ID

		putReq, _ := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(payload))
		putReq.Header.Set("Content-Type", "application/octet-stream")
		resp, err := env.server.Client().Do(putReq)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("PUT %d failed: %v", i, err)
		}
		resp.Body.Close()
	}

	start := make(chan struct{})
	var succeeded, rejected atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < fileCount; i++ {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			<-start
			rec := env.doJSON(user, http.MethodPost, "/api/files/"+id+"/complete", nil)
			switch rec.Code {
			case http.StatusOK:
				succeeded.Add(1)
			case http.StatusRequestEntityTooLarge:
				rejected.Add(1)
			default:
				t.Errorf("unexpected status %d for %s: %s", rec.Code, id, rec.Body.String())
			}
		}(itemIDs[i])
	}
	close(start)
	wg.Wait()

	if succeeded.Load() != 2 || rejected.Load() != 3 {
		t.Fatalf("expected strictly 2 succeeded and 3 rejected (413), got succeeded=%d rejected=%d", succeeded.Load(), rejected.Load())
	}

	quota, err := env.service.GetQuota(context.Background(), user)
	if err != nil {
		t.Fatalf("GetQuota failed: %v", err)
	}
	if quota.UsedBytes != 80 || quota.FileCount != 2 {
		t.Fatalf("expected final quota usedBytes=80 fileCount=2, got %+v", quota)
	}

	// Verify rejected uploads cleaned up their S3 objects so only 2 remain.
	if got := env.s3ObjectCount(); got != 2 {
		t.Fatalf("expected strictly 2 S3 objects remaining after quota rejection cleanup, got %d", got)
	}
}

func TestConcurrentDuplicateCompleteIsIdempotentAndBillsOnce(t *testing.T) {
	env := newMockDriveEnv(t, 100, 100)
	defer env.Close()

	const user = "user-idem"
	payload := bytes.Repeat([]byte("b"), 60)

	initRec := env.doJSON(user, http.MethodPost, "/api/files/upload-url", map[string]any{
		"parentId": RootFolderID,
		"name":     "single.bin",
		"mimeType": "application/octet-stream",
		"size":     len(payload),
	})
	if initRec.Code != http.StatusCreated {
		t.Fatalf("init failed: %d %s", initRec.Code, initRec.Body.String())
	}
	var initResp UploadInitResult
	_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)

	putReq, _ := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(payload))
	putReq.Header.Set("Content-Type", "application/octet-stream")
	resp, err := env.server.Client().Do(putReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT failed: %v", err)
	}
	resp.Body.Close()

	start := make(chan struct{})
	var okCount atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			rec := env.doJSON(user, http.MethodPost, "/api/files/"+initResp.Item.ID+"/complete", nil)
			if rec.Code == http.StatusOK {
				okCount.Add(1)
			} else {
				t.Errorf("expected 200 on duplicate complete, got %d: %s", rec.Code, rec.Body.String())
			}
		}()
	}
	close(start)
	wg.Wait()

	if okCount.Load() != 6 {
		t.Fatalf("expected all 6 idempotent completes to return 200, got %d", okCount.Load())
	}
	if got := env.s3ObjectCount(); got != 1 {
		t.Fatalf("expected S3 object to remain intact after concurrent duplicate complete, got %d objects", got)
	}

	quota, err := env.service.GetQuota(context.Background(), user)
	if err != nil {
		t.Fatalf("GetQuota failed: %v", err)
	}
	if quota.UsedBytes != 60 || quota.FileCount != 1 {
		t.Fatalf("expected quota billed strictly once (60 bytes, 1 file), got %+v", quota)
	}
}

func TestConcurrentQuotaConsumeAndReleaseAndDriftClamp(t *testing.T) {
	env := newMockDriveEnv(t, 200, 200)
	defer env.Close()

	const user = "user-mix"
	ctx := context.Background()

	// Seed 3 active files of 25 bytes each (75 bytes used, 3 files).
	var existing []Item
	for i := 0; i < 3; i++ {
		initRec := env.doJSON(user, http.MethodPost, "/api/files/upload-url", map[string]any{
			"parentId": RootFolderID,
			"name":     fmt.Sprintf("seed-%d.bin", i),
			"mimeType": "application/octet-stream",
			"size":     25,
		})
		var initResp UploadInitResult
		_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
		putReq, _ := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(bytes.Repeat([]byte("s"), 25)))
		putReq.Header.Set("Content-Type", "application/octet-stream")
		resp, _ := env.server.Client().Do(putReq)
		resp.Body.Close()
		compRec := env.doJSON(user, http.MethodPost, "/api/files/"+initResp.Item.ID+"/complete", nil)
		var compResp struct {
			Item Item `json:"item"`
		}
		_ = json.Unmarshal(compRec.Body.Bytes(), &compResp)
		existing = append(existing, compResp.Item)
	}

	// Stage 2 new 25-byte uploads ready to complete concurrently with permanent deletes.
	var pendingIDs []string
	for i := 0; i < 2; i++ {
		initRec := env.doJSON(user, http.MethodPost, "/api/files/upload-url", map[string]any{
			"parentId": RootFolderID,
			"name":     fmt.Sprintf("new-%d.bin", i),
			"mimeType": "application/octet-stream",
			"size":     25,
		})
		var initResp UploadInitResult
		_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
		putReq, _ := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(bytes.Repeat([]byte("n"), 25)))
		putReq.Header.Set("Content-Type", "application/octet-stream")
		resp, _ := env.server.Client().Do(putReq)
		resp.Body.Close()
		pendingIDs = append(pendingIDs, initResp.Item.ID)
	}

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		delID := existing[i].ID
		addID := pendingIDs[i]
		wg.Add(2)
		go func(id string) {
			defer wg.Done()
			<-start
			rec := env.doJSON(user, http.MethodDelete, "/api/items/"+id+"/permanent", nil)
			if rec.Code != http.StatusOK {
				t.Errorf("permanent delete %s failed: %d %s", id, rec.Code, rec.Body.String())
			}
		}(delID)
		go func(id string) {
			defer wg.Done()
			<-start
			rec := env.doJSON(user, http.MethodPost, "/api/files/"+id+"/complete", nil)
			if rec.Code != http.StatusOK {
				t.Errorf("complete %s failed: %d %s", id, rec.Code, rec.Body.String())
			}
		}(addID)
	}
	close(start)
	wg.Wait()

	quota, err := env.service.GetQuota(ctx, user)
	if err != nil {
		t.Fatalf("GetQuota failed: %v", err)
	}
	if quota.UsedBytes != 75 || quota.FileCount != 3 {
		t.Fatalf("expected atomic quota 75 bytes / 3 files after concurrent +50/-50, got %+v", quota)
	}

	// Drift clamp check: releasing more than tracked must clamp cleanly to 0 without error.
	if err := env.store.ReleaseQuota(ctx, user, 999, 99); err != nil {
		t.Fatalf("ReleaseQuota drift clamp failed: %v", err)
	}
	clamped, err := env.service.GetQuota(ctx, user)
	if err != nil {
		t.Fatalf("GetQuota after clamp failed: %v", err)
	}
	if clamped.UsedBytes != 0 || clamped.FileCount != 0 {
		t.Fatalf("expected clamped quota 0/0, got %+v", clamped)
	}

	// Releasing on a user with no quota row yet must succeed as a no-op.
	if err := env.store.ReleaseQuota(ctx, "never-uploaded-user", 50, 1); err != nil {
		t.Fatalf("ReleaseQuota on missing quota row failed: %v", err)
	}
}
