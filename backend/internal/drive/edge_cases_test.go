package drive

import (
	"bytes"
	"encoding/json"
	"net/http"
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
