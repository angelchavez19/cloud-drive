package drive

import (
	"bytes"
	"context"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud-drive/backend/internal/auth"
	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/config"
	"cloud-drive/backend/internal/notify"
)

func TestDriveEndToEndUploadFolderMoveTrashRestoreAndQuota(t *testing.T) {
	env := newMockDriveEnv(t, 1024*1024, 10*1024*1024)
	defer env.Close()

	// 1. Create folder "Projects" and nested folder "Q4"
	projects := env.createFolder(t, "user-a", RootFolderID, "Projects")
	q4 := env.createFolder(t, "user-a", projects.ID, "Q4")

	// Duplicate folder in same parent returns 409
	dupRec := env.doJSON("user-a", http.MethodPost, "/api/folders", map[string]any{
		"parentId": RootFolderID,
		"name":     "projects",
	})
	if dupRec.Code != http.StatusConflict {
		t.Fatalf("expected 409 on duplicate folder name, got %d", dupRec.Code)
	}

	// Circular move: moving "Projects" into "Q4" must be rejected (400)
	circRec := env.doJSON("user-a", http.MethodPatch, "/api/items/"+projects.ID, map[string]any{
		"parentId": q4.ID,
	})
	if circRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on circular folder move, got %d: %s", circRec.Code, circRec.Body.String())
	}

	// 2. Upload file into Q4 using presigned PUT URL + complete
	fileBytes := []byte("hello minimalist cloud drive")
	initRec := env.doJSON("user-a", http.MethodPost, "/api/files/upload-url", map[string]any{
		"parentId": q4.ID,
		"name":     "notes.txt",
		"mimeType": "text/plain",
		"size":     len(fileBytes),
	})
	if initRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on upload-url, got %d: %s", initRec.Code, initRec.Body.String())
	}
	var initResp UploadInitResult
	_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
	if initResp.UploadURL == "" || initResp.Item.Status != StatusPending {
		t.Fatalf("unexpected upload init response: %+v", initResp)
	}

	// Complete BEFORE uploading bytes to S3 must fail (400 upload_not_found)
	earlyRec := env.doJSON("user-a", http.MethodPost, "/api/files/"+initResp.Item.ID+"/complete", nil)
	if earlyRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when S3 object not uploaded yet, got %d", earlyRec.Code)
	}

	// Perform actual PUT to presigned S3 URL
	putReq, err := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(fileBytes))
	if err != nil {
		t.Fatalf("creating PUT request: %v", err)
	}
	putReq.Header.Set("Content-Type", "text/plain")
	putResp, err := env.server.Client().Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("presigned PUT failed: err=%v status=%v", err, putResp)
	}
	putResp.Body.Close()

	// Complete upload -> marks ACTIVE and increments quota
	compRec := env.doJSON("user-a", http.MethodPost, "/api/files/"+initResp.Item.ID+"/complete", nil)
	if compRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on complete, got %d: %s", compRec.Code, compRec.Body.String())
	}

	// Verify quota updated
	quotaRec := env.doJSON("user-a", http.MethodGet, "/api/storage/quota", nil)
	var quota Quota
	_ = json.Unmarshal(quotaRec.Body.Bytes(), &quota)
	if quota.UsedBytes != int64(len(fileBytes)) || quota.FileCount != 1 {
		t.Fatalf("unexpected quota after upload: %+v", quota)
	}

	// Verify breadcrumbs & listing inside Q4
	listRec := env.doJSON("user-a", http.MethodGet, "/api/items?parentId="+q4.ID, nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 listing Q4, got %d", listRec.Code)
	}
	var listResp ListItemsResult
	_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
	if len(listResp.Breadcrumbs) != 3 || listResp.Breadcrumbs[1].Name != "Projects" || listResp.Breadcrumbs[2].Name != "Q4" {
		t.Fatalf("unexpected breadcrumbs: %+v", listResp.Breadcrumbs)
	}
	if len(listResp.Items) != 1 || listResp.Items[0].Name != "notes.txt" {
		t.Fatalf("unexpected Q4 items: %+v", listResp.Items)
	}

	// Uploading another "notes.txt" auto-deduplicates to "notes (1).txt"
	initDupRec := env.doJSON("user-a", http.MethodPost, "/api/files/upload-url", map[string]any{
		"parentId": q4.ID,
		"name":     "notes.txt",
		"mimeType": "text/plain",
		"size":     5,
	})
	var initDupResp UploadInitResult
	_ = json.Unmarshal(initDupRec.Body.Bytes(), &initDupResp)
	if initDupResp.Item.Name != "notes (1).txt" {
		t.Fatalf("expected auto-deduplicated name 'notes (1).txt', got %q", initDupResp.Item.Name)
	}

	// User B isolation: User B must get 404 for User A's file download URL
	isoRec := env.doJSON("user-b", http.MethodGet, "/api/files/"+initResp.Item.ID+"/download-url", nil)
	if isoRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-user access, got %d", isoRec.Code)
	}

	// User A gets presigned download URL
	dlRec := env.doJSON("user-a", http.MethodGet, "/api/files/"+initResp.Item.ID+"/download-url?disposition=inline", nil)
	if dlRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on download-url, got %d: %s", dlRec.Code, dlRec.Body.String())
	}
	var dlResp DownloadURLResult
	_ = json.Unmarshal(dlRec.Body.Bytes(), &dlResp)
	if !strings.Contains(dlResp.URL, "response-content-disposition=inline") {
		t.Fatalf("expected inline disposition in presigned GET URL: %s", dlResp.URL)
	}

	// 3. Trash folder "Projects" -> hides nested Q4 and notes.txt, shows only "Projects" in Trash
	trashRec := env.doJSON("user-a", http.MethodDelete, "/api/items/"+projects.ID, nil)
	if trashRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on trash, got %d: %s", trashRec.Code, trashRec.Body.String())
	}

	trashListRec := env.doJSON("user-a", http.MethodGet, "/api/items?view=trash", nil)
	var trashResp ListItemsResult
	_ = json.Unmarshal(trashListRec.Body.Bytes(), &trashResp)
	if len(trashResp.Items) != 1 || trashResp.Items[0].ID != projects.ID {
		t.Fatalf("expected only top-level trashed folder Projects in Trash, got %+v", trashResp.Items)
	}

	// 4. Restore "Projects" -> subtree restored
	restoreRec := env.doJSON("user-a", http.MethodPost, "/api/items/"+projects.ID+"/restore", nil)
	if restoreRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on restore, got %d: %s", restoreRec.Code, restoreRec.Body.String())
	}
	afterRestoreList := env.doJSON("user-a", http.MethodGet, "/api/items?parentId="+q4.ID, nil)
	var restoredQ4 ListItemsResult
	_ = json.Unmarshal(afterRestoreList.Body.Bytes(), &restoredQ4)
	if len(restoredQ4.Items) != 1 || restoredQ4.Items[0].Name != "notes.txt" {
		t.Fatalf("expected notes.txt restored inside Q4, got %+v", restoredQ4.Items)
	}

	// 5. Permanently delete "Projects" -> deletes S3 object and frees quota back to 0
	permRec := env.doJSON("user-a", http.MethodDelete, "/api/items/"+projects.ID+"/permanent", nil)
	if permRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on permanent delete, got %d: %s", permRec.Code, permRec.Body.String())
	}
	quotaAfterRec := env.doJSON("user-a", http.MethodGet, "/api/storage/quota", nil)
	var quotaAfter Quota
	_ = json.Unmarshal(quotaAfterRec.Body.Bytes(), &quotaAfter)
	if quotaAfter.UsedBytes != 0 || quotaAfter.FileCount != 0 {
		t.Fatalf("expected quota freed to 0 after permanent delete, got %+v", quotaAfter)
	}
	if env.s3ObjectCount() != 0 {
		t.Fatalf("expected S3 objects to be deleted, remaining: %d", env.s3ObjectCount())
	}
}

func TestUploadQuotaAndSizeLimitsEnforced(t *testing.T) {
	env := newMockDriveEnv(t, 100, 150) // max upload 100B, total quota 150B
	defer env.Close()

	tooLargeRec := env.doJSON("user-a", http.MethodPost, "/api/files/upload-url", map[string]any{
		"name":     "big.bin",
		"mimeType": "application/octet-stream",
		"size":     101,
	})
	if tooLargeRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for file exceeding max upload size, got %d", tooLargeRec.Code)
	}

	// Upload 90 bytes -> ok
	r1 := env.doJSON("user-a", http.MethodPost, "/api/files/upload-url", map[string]any{
		"name":     "part1.bin",
		"mimeType": "application/octet-stream",
		"size":     90,
	})
	var u1 UploadInitResult
	_ = json.Unmarshal(r1.Body.Bytes(), &u1)
	putReq, _ := http.NewRequest(http.MethodPut, u1.UploadURL, bytes.NewReader(make([]byte, 90)))
	putReq.Header.Set("Content-Type", "application/octet-stream")
	resp, _ := env.server.Client().Do(putReq)
	resp.Body.Close()
	env.doJSON("user-a", http.MethodPost, "/api/files/"+u1.Item.ID+"/complete", nil)

	// Attempting another 70 bytes (90 + 70 = 160 > 150 quota) -> 413 quota_exceeded
	r2 := env.doJSON("user-a", http.MethodPost, "/api/files/upload-url", map[string]any{
		"name":     "part2.bin",
		"mimeType": "application/octet-stream",
		"size":     70,
	})
	if r2.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 quota_exceeded, got %d: %s", r2.Code, r2.Body.String())
	}
}

func TestPublicShareLinkCreateAccessRevokeAndTrashInvalidation(t *testing.T) {
	env := newMockDriveEnv(t, 1024*1024, 10*1024*1024)
	defer env.Close()

	// Upload a file as user-a
	fileBytes := []byte("shared document contents")
	initRec := env.doJSON("user-a", http.MethodPost, "/api/files/upload-url", map[string]any{
		"parentId": RootFolderID,
		"name":     "shared.txt",
		"mimeType": "text/plain",
		"size":     len(fileBytes),
	})
	var initResp UploadInitResult
	_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
	putReq, _ := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(fileBytes))
	putReq.Header.Set("Content-Type", "text/plain")
	resp, _ := env.server.Client().Do(putReq)
	resp.Body.Close()
	env.doJSON("user-a", http.MethodPost, "/api/files/"+initResp.Item.ID+"/complete", nil)

	// Create share link (24 hours)
	shareRec := env.doJSON("user-a", http.MethodPost, "/api/items/"+initResp.Item.ID+"/share", map[string]any{
		"expiresInHours": 24,
	})
	if shareRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating share link, got %d: %s", shareRec.Code, shareRec.Body.String())
	}
	var shareResp struct {
		Share ShareLink `json:"share"`
	}
	_ = json.Unmarshal(shareRec.Body.Bytes(), &shareResp)
	token := shareResp.Share.Token
	if token == "" || !strings.HasSuffix(shareResp.Share.URL, "/share/"+token) {
		t.Fatalf("unexpected share link response: %+v", shareResp.Share)
	}

	// Anonymous public access works without X-Test-User header
	pubReq := httptest.NewRequest(http.MethodGet, "/api/public/shares/"+token, nil)
	pubRec := httptest.NewRecorder()
	env.mux.ServeHTTP(pubRec, pubReq)
	if pubRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on public share info, got %d: %s", pubRec.Code, pubRec.Body.String())
	}
	if strings.Contains(pubRec.Body.String(), "user-a") || strings.Contains(pubRec.Body.String(), "s3Key") {
		t.Fatalf("public share leaked internal owner/s3 metadata: %s", pubRec.Body.String())
	}

	pubDLReq := httptest.NewRequest(http.MethodGet, "/api/public/shares/"+token+"/download-url?disposition=inline", nil)
	pubDLRec := httptest.NewRecorder()
	env.mux.ServeHTTP(pubDLRec, pubDLReq)
	if pubDLRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on public share download-url, got %d", pubDLRec.Code)
	}

	// User B cannot revoke User A's share link (404)
	badRevoke := env.doJSON("user-b", http.MethodDelete, "/api/shares/"+token, nil)
	if badRevoke.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when another user tries to revoke share, got %d", badRevoke.Code)
	}

	// Trashing the file immediately hides the public share
	env.doJSON("user-a", http.MethodDelete, "/api/items/"+initResp.Item.ID, nil)
	trashedPubRec := httptest.NewRecorder()
	env.mux.ServeHTTP(trashedPubRec, httptest.NewRequest(http.MethodGet, "/api/public/shares/"+token, nil))
	if trashedPubRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for share of trashed file, got %d", trashedPubRec.Code)
	}

	// Restore file -> share works again, then revoke -> 404
	env.doJSON("user-a", http.MethodPost, "/api/items/"+initResp.Item.ID+"/restore", nil)
	revokeRec := env.doJSON("user-a", http.MethodDelete, "/api/shares/"+token, nil)
	if revokeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 revoking share, got %d", revokeRec.Code)
	}
	afterRevokeRec := httptest.NewRecorder()
	env.mux.ServeHTTP(afterRevokeRec, httptest.NewRequest(http.MethodGet, "/api/public/shares/"+token, nil))
	if afterRevokeRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after revoking share, got %d", afterRevokeRec.Code)
	}
}

func TestMultipartUploadCompleteAndAbortFlows(t *testing.T) {
	// Configure 100 MB max upload, 200 MB quota
	env := newMockDriveEnv(t, 100*1024*1024, 200*1024*1024)
	defer env.Close()

	// 1. Init multipart upload for a 12 MiB file (2 parts: 8 MiB + 4 MiB)
	const (
		part1Size = 8 * 1024 * 1024
		part2Size = 4 * 1024 * 1024
		totalSize = part1Size + part2Size
	)
	initRec := env.doJSON("user-a", http.MethodPost, "/api/files/multipart/init", map[string]any{
		"parentId": RootFolderID,
		"name":     "dataset.tar.gz",
		"mimeType": "application/gzip",
		"size":     totalSize,
	})
	if initRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on multipart init, got %d: %s", initRec.Code, initRec.Body.String())
	}
	var initResp MultipartInitResult
	_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
	if initResp.TotalParts != 2 || initResp.PartSize != 8*1024*1024 {
		t.Fatalf("unexpected multipart plan: %+v", initResp)
	}

	// 2. Request presigned URLs for parts 1 and 2 in a single batch
	urlsRec := env.doJSON("user-a", http.MethodPost, "/api/files/"+initResp.Item.ID+"/multipart/part-urls", map[string]any{
		"parts": []MultipartPartRequest{
			{PartNumber: 1, Size: part1Size},
			{PartNumber: 2, Size: part2Size},
		},
	})
	if urlsRec.Code != http.StatusOK {
		t.Fatalf("expected 200 getting part URLs, got %d: %s", urlsRec.Code, urlsRec.Body.String())
	}
	var urlsResp struct {
		Parts []MultipartPartURL `json:"parts"`
	}
	_ = json.Unmarshal(urlsRec.Body.Bytes(), &urlsResp)
	if len(urlsResp.Parts) != 2 {
		t.Fatalf("expected 2 presigned part URLs, got %d", len(urlsResp.Parts))
	}

	// 3. Upload both parts out-of-order (part 2 then part 1) directly to presigned S3 URLs
	chunk1 := bytes.Repeat([]byte("A"), part1Size)
	chunk2 := bytes.Repeat([]byte("B"), part2Size)
	chunks := map[int][]byte{1: chunk1, 2: chunk2}
	var completed []awsclient.CompletedPart
	for i := len(urlsResp.Parts) - 1; i >= 0; i-- {
		p := urlsResp.Parts[i]
		req, err := http.NewRequest(http.MethodPut, p.UploadURL, bytes.NewReader(chunks[p.PartNumber]))
		if err != nil {
			t.Fatalf("creating part %d PUT: %v", p.PartNumber, err)
		}
		resp, err := env.server.Client().Do(req)
		if err != nil || resp.StatusCode != http.StatusOK {
			t.Fatalf("uploading part %d failed: err=%v resp=%v", p.PartNumber, err, resp)
		}
		etag := resp.Header.Get("ETag")
		resp.Body.Close()
		if etag == "" {
			t.Fatalf("expected ETag header on part %d upload", p.PartNumber)
		}
		completed = append(completed, awsclient.CompletedPart{
			PartNumber: p.PartNumber,
			ETag:       etag,
		})
	}

	// User B cannot complete User A's multipart upload
	badComplete := env.doJSON("user-b", http.MethodPost, "/api/files/"+initResp.Item.ID+"/multipart/complete", map[string]any{
		"parts": completed,
	})
	if badComplete.Code != http.StatusNotFound {
		t.Fatalf("expected 404 when another user tries to complete upload, got %d", badComplete.Code)
	}

	// 4. Complete multipart upload -> S3 assembles object, HeadObject verifies 12 MiB, quota updated
	compRec := env.doJSON("user-a", http.MethodPost, "/api/files/"+initResp.Item.ID+"/multipart/complete", map[string]any{
		"parts": completed,
	})
	if compRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on multipart complete, got %d: %s", compRec.Code, compRec.Body.String())
	}
	var compResp struct {
		Item Item `json:"item"`
	}
	_ = json.Unmarshal(compRec.Body.Bytes(), &compResp)
	if compResp.Item.Status != StatusActive || compResp.Item.Size != totalSize {
		t.Fatalf("unexpected completed item: %+v", compResp.Item)
	}

	quotaRec := env.doJSON("user-a", http.MethodGet, "/api/storage/quota", nil)
	var quota Quota
	_ = json.Unmarshal(quotaRec.Body.Bytes(), &quota)
	if quota.UsedBytes != totalSize || quota.FileCount != 1 {
		t.Fatalf("unexpected quota after multipart upload: %+v", quota)
	}

	// 5. Start another multipart upload and abort it -> cleans up S3 multipart & DynamoDB PENDING item
	abortInitRec := env.doJSON("user-a", http.MethodPost, "/api/files/multipart/init", map[string]any{
		"parentId": RootFolderID,
		"name":     "cancelled.iso",
		"mimeType": "application/octet-stream",
		"size":     part1Size,
	})
	var abortInit MultipartInitResult
	_ = json.Unmarshal(abortInitRec.Body.Bytes(), &abortInit)

	abortRec := env.doJSON("user-a", http.MethodPost, "/api/files/"+abortInit.Item.ID+"/multipart/abort", nil)
	if abortRec.Code != http.StatusOK {
		t.Fatalf("expected 200 aborting multipart upload, got %d: %s", abortRec.Code, abortRec.Body.String())
	}
	if env.activeMultipartCount() != 0 {
		t.Fatalf("expected 0 active multipart uploads after abort, got %d", env.activeMultipartCount())
	}
	// Quota remains unchanged
	quotaRec2 := env.doJSON("user-a", http.MethodGet, "/api/storage/quota", nil)
	var quota2 Quota
	_ = json.Unmarshal(quotaRec2.Body.Bytes(), &quota2)
	if quota2.UsedBytes != totalSize || quota2.FileCount != 1 {
		t.Fatalf("expected quota unchanged after abort, got %+v", quota2)
	}
}

func TestPasswordProtectedShareAndEmailCollaboratorRoles(t *testing.T) {
	env := newMockDriveEnv(t, 1024*1024, 10*1024*1024)
	defer env.Close()

	// Upload file as user-a (user-a@example.com)
	payload := []byte("confidential roadmap")
	initRec := env.doJSON("user-a", http.MethodPost, "/api/files/upload-url", map[string]any{
		"parentId": RootFolderID,
		"name":     "roadmap.txt",
		"mimeType": "text/plain",
		"size":     len(payload),
	})
	var initResp UploadInitResult
	_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
	putReq, _ := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(payload))
	putReq.Header.Set("Content-Type", "text/plain")
	resp, _ := env.server.Client().Do(putReq)
	resp.Body.Close()
	env.doJSON("user-a", http.MethodPost, "/api/files/"+initResp.Item.ID+"/complete", nil)

	// 1. Password-protected public share link
	pwShareRec := env.doJSON("user-a", http.MethodPost, "/api/items/"+initResp.Item.ID+"/share", map[string]any{
		"expiresInHours": 24,
		"password":       "TopSecret99",
	})
	if pwShareRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating password share, got %d: %s", pwShareRec.Code, pwShareRec.Body.String())
	}
	var pwShareResp struct {
		Share ShareLink `json:"share"`
	}
	_ = json.Unmarshal(pwShareRec.Body.Bytes(), &pwShareResp)
	if !pwShareResp.Share.HasPassword {
		t.Fatalf("expected hasPassword=true on password-protected share")
	}

	// GET without password -> 401 password_required
	noPwRec := httptest.NewRecorder()
	env.mux.ServeHTTP(noPwRec, httptest.NewRequest(http.MethodGet, "/api/public/shares/"+pwShareResp.Share.Token+"/download-url", nil))
	if noPwRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 without share password, got %d", noPwRec.Code)
	}

	// POST with wrong password -> 401 invalid_password
	wrongPwBody, _ := json.Marshal(map[string]string{"password": "wrong"})
	wrongPwReq := httptest.NewRequest(http.MethodPost, "/api/public/shares/"+pwShareResp.Share.Token+"/download-url", bytes.NewReader(wrongPwBody))
	wrongPwReq.Header.Set("Content-Type", "application/json")
	wrongPwRec := httptest.NewRecorder()
	env.mux.ServeHTTP(wrongPwRec, wrongPwReq)
	if wrongPwRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 with wrong share password, got %d", wrongPwRec.Code)
	}

	// POST with right password -> 200 presigned URL
	goodPwBody, _ := json.Marshal(map[string]string{"password": "TopSecret99", "disposition": "inline"})
	goodPwReq := httptest.NewRequest(http.MethodPost, "/api/public/shares/"+pwShareResp.Share.Token+"/download-url", bytes.NewReader(goodPwBody))
	goodPwReq.Header.Set("Content-Type", "application/json")
	goodPwRec := httptest.NewRecorder()
	env.mux.ServeHTTP(goodPwRec, goodPwReq)
	if goodPwRec.Code != http.StatusOK {
		t.Fatalf("expected 200 with valid share password, got %d: %s", goodPwRec.Code, goodPwRec.Body.String())
	}

	// 2. Grant viewer access to user-b@example.com
	grantRec := env.doJSON("user-a", http.MethodPost, "/api/items/"+initResp.Item.ID+"/collaborators", map[string]string{
		"email": "user-b@example.com",
		"role":  RoleViewer,
	})
	if grantRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 granting viewer collaborator, got %d: %s", grantRec.Code, grantRec.Body.String())
	}

	// user-b sees the file in /api/shared-with-me and can download it
	swmRec := env.doJSON("user-b", http.MethodGet, "/api/shared-with-me", nil)
	if swmRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on shared-with-me, got %d", swmRec.Code)
	}
	var swmResp struct {
		Items []SharedWithMeItem `json:"items"`
	}
	_ = json.Unmarshal(swmRec.Body.Bytes(), &swmResp)
	if len(swmResp.Items) != 1 || swmResp.Items[0].Role != RoleViewer || swmResp.Items[0].Item.Name != "roadmap.txt" {
		t.Fatalf("unexpected shared-with-me items: %+v", swmResp.Items)
	}

	dlSharedRec := env.doJSON("user-b", http.MethodGet, "/api/shared/user-a/"+initResp.Item.ID+"/download-url", nil)
	if dlSharedRec.Code != http.StatusOK {
		t.Fatalf("expected 200 downloading shared file as viewer, got %d", dlSharedRec.Code)
	}

	// Viewer CANNOT rename (403 Forbidden)
	viewerRenameRec := env.doJSON("user-b", http.MethodPatch, "/api/shared/user-a/"+initResp.Item.ID, map[string]string{
		"name": "hacked.txt",
	})
	if viewerRenameRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 when viewer tries to rename, got %d", viewerRenameRec.Code)
	}

	// Upgrade user-b to editor -> rename succeeds!
	env.doJSON("user-a", http.MethodPost, "/api/items/"+initResp.Item.ID+"/collaborators", map[string]string{
		"email": "user-b@example.com",
		"role":  RoleEditor,
	})
	editorRenameRec := env.doJSON("user-b", http.MethodPatch, "/api/shared/user-a/"+initResp.Item.ID, map[string]string{
		"name": "roadmap-v2.txt",
	})
	if editorRenameRec.Code != http.StatusOK {
		t.Fatalf("expected 200 when editor renames shared file, got %d: %s", editorRenameRec.Code, editorRenameRec.Body.String())
	}

	// Revoke user-b access -> download returns 404
	revokeRec := env.doJSON("user-a", http.MethodDelete, "/api/items/"+initResp.Item.ID+"/collaborators/user-b@example.com", nil)
	if revokeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 revoking collaborator, got %d", revokeRec.Code)
	}
	afterRevokeDL := env.doJSON("user-b", http.MethodGet, "/api/shared/user-a/"+initResp.Item.ID+"/download-url", nil)
	if afterRevokeDL.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after collaborator revoked, got %d", afterRevokeDL.Code)
	}
}

func TestFolderSharingInheritsPermissionsAndScopesBreadcrumbs(t *testing.T) {
	env := newMockDriveEnv(t, 5*1024*1024, 20*1024*1024)
	defer env.Close()

	// Owner creates PrivateRoot -> TeamDocs -> Subfolder -> spec.txt
	privateRoot := env.createFolder(t, "user-a", RootFolderID, "PrivateRoot")
	teamDocs := env.createFolder(t, "user-a", privateRoot.ID, "TeamDocs")
	subfolder := env.createFolder(t, "user-a", teamDocs.ID, "Subfolder")

	payload := []byte("team architecture specification")
	initRec := env.doJSON("user-a", http.MethodPost, "/api/files/upload-url", map[string]any{
		"parentId": subfolder.ID,
		"name":     "spec.txt",
		"mimeType": "text/plain",
		"size":     len(payload),
	})
	var initResp UploadInitResult
	_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
	putReq, _ := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(payload))
	putReq.Header.Set("Content-Type", "text/plain")
	putResp, err := env.server.Client().Do(putReq)
	if err != nil || putResp.StatusCode != http.StatusOK {
		t.Fatalf("PUT spec.txt failed: %v", err)
	}
	putResp.Body.Close()
	compRec := env.doJSON("user-a", http.MethodPost, "/api/files/"+initResp.Item.ID+"/complete", nil)
	if compRec.Code != http.StatusOK {
		t.Fatalf("complete failed: %d", compRec.Code)
	}

	// Share TeamDocs folder with user-b as viewer
	grantRec := env.doJSON("user-a", http.MethodPost, "/api/items/"+teamDocs.ID+"/collaborators", map[string]any{
		"email": "user-b@example.com",
		"role":  "viewer",
	})
	if grantRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 sharing folder, got %d: %s", grantRec.Code, grantRec.Body.String())
	}

	// user-b sees TeamDocs folder in /api/shared-with-me
	swmRec := env.doJSON("user-b", http.MethodGet, "/api/shared-with-me", nil)
	if swmRec.Code != http.StatusOK {
		t.Fatalf("expected 200 shared-with-me, got %d", swmRec.Code)
	}
	var swmResp struct {
		Items []SharedWithMeItem `json:"items"`
	}
	_ = json.Unmarshal(swmRec.Body.Bytes(), &swmResp)
	if len(swmResp.Items) != 1 || swmResp.Items[0].Item.Type != ItemTypeFolder || swmResp.Items[0].Item.ID != teamDocs.ID {
		t.Fatalf("expected shared TeamDocs folder, got %+v", swmResp.Items)
	}

	// user-b browses nested Subfolder -> breadcrumbs must NOT leak PrivateRoot
	subRec := env.doJSON("user-b", http.MethodGet, "/api/shared/user-a/"+subfolder.ID+"/items", nil)
	if subRec.Code != http.StatusOK {
		t.Fatalf("expected 200 listing shared subfolder, got %d: %s", subRec.Code, subRec.Body.String())
	}
	var subResp SharedFolderListResult
	_ = json.Unmarshal(subRec.Body.Bytes(), &subResp)
	if len(subResp.Breadcrumbs) != 2 || subResp.Breadcrumbs[0].Name != "TeamDocs" || subResp.Breadcrumbs[1].Name != "Subfolder" {
		t.Fatalf("expected scoped breadcrumbs [TeamDocs, Subfolder], got %+v", subResp.Breadcrumbs)
	}
	if len(subResp.Items) != 1 || subResp.Items[0].Name != "spec.txt" {
		t.Fatalf("expected spec.txt inside shared subfolder, got %+v", subResp.Items)
	}

	// user-b downloads nested file via inherited viewer access, but cannot rename (403)
	dlRec := env.doJSON("user-b", http.MethodGet, "/api/shared/user-a/"+initResp.Item.ID+"/download-url", nil)
	if dlRec.Code != http.StatusOK {
		t.Fatalf("expected 200 downloading file inside shared folder, got %d", dlRec.Code)
	}
	denyRename := env.doJSON("user-b", http.MethodPatch, "/api/shared/user-a/"+initResp.Item.ID, map[string]any{
		"name": "blocked.txt",
	})
	if denyRename.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for viewer rename inside shared folder, got %d", denyRename.Code)
	}

	// Upgrade folder grant to editor -> user-b can rename nested file
	upRec := env.doJSON("user-a", http.MethodPost, "/api/items/"+teamDocs.ID+"/collaborators", map[string]any{
		"email": "user-b@example.com",
		"role":  "editor",
	})
	if upRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 upgrading folder grant, got %d", upRec.Code)
	}
	okRename := env.doJSON("user-b", http.MethodPatch, "/api/shared/user-a/"+initResp.Item.ID, map[string]any{
		"name": "spec-v2.txt",
	})
	if okRename.Code != http.StatusOK {
		t.Fatalf("expected 200 for editor rename inside shared folder, got %d: %s", okRename.Code, okRename.Body.String())
	}

	// Trashing the shared folder immediately revokes subtree access
	trashRec := env.doJSON("user-a", http.MethodDelete, "/api/items/"+teamDocs.ID, nil)
	if trashRec.Code != http.StatusOK {
		t.Fatalf("expected 200 trashing TeamDocs, got %d", trashRec.Code)
	}
	revokedSub := env.doJSON("user-b", http.MethodGet, "/api/shared/user-a/"+subfolder.ID+"/items", nil)
	if revokedSub.Code != http.StatusNotFound {
		t.Fatalf("expected 404 after shared folder trashed, got %d", revokedSub.Code)
	}
}

func TestFileVersionHistoryUploadDownloadAndRestore(t *testing.T) {
	env := newMockDriveEnv(t, 5*1024*1024, 20*1024*1024)
	defer env.Close()

	// 1. Upload v1
	v1Bytes := []byte("version one content")
	initRec := env.doJSON("user-v", http.MethodPost, "/api/files/upload-url", map[string]any{
		"parentId": RootFolderID,
		"name":     "draft.txt",
		"mimeType": "text/plain",
		"size":     len(v1Bytes),
	})
	var initResp UploadInitResult
	_ = json.Unmarshal(initRec.Body.Bytes(), &initResp)
	put1, _ := http.NewRequest(http.MethodPut, initResp.UploadURL, bytes.NewReader(v1Bytes))
	put1.Header.Set("Content-Type", "text/plain")
	resp1, err := env.server.Client().Do(put1)
	if err != nil || resp1.StatusCode != http.StatusOK {
		t.Fatalf("v1 PUT failed: %v", err)
	}
	resp1.Body.Close()
	if rec := env.doJSON("user-v", http.MethodPost, "/api/files/"+initResp.Item.ID+"/complete", nil); rec.Code != http.StatusOK {
		t.Fatalf("complete v1 failed: %d", rec.Code)
	}

	// 2. Upload v2 to the same file
	v2Bytes := []byte("version two has significantly more text content")
	v2InitRec := env.doJSON("user-v", http.MethodPost, "/api/files/"+initResp.Item.ID+"/versions/upload-url", map[string]any{
		"mimeType": "text/plain",
		"size":     len(v2Bytes),
	})
	if v2InitRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 on version upload-url, got %d: %s", v2InitRec.Code, v2InitRec.Body.String())
	}
	var v2Init UploadInitResult
	_ = json.Unmarshal(v2InitRec.Body.Bytes(), &v2Init)
	put2, _ := http.NewRequest(http.MethodPut, v2Init.UploadURL, bytes.NewReader(v2Bytes))
	put2.Header.Set("Content-Type", "text/plain")
	resp2, err := env.server.Client().Do(put2)
	if err != nil || resp2.StatusCode != http.StatusOK {
		t.Fatalf("v2 PUT failed: %v", err)
	}
	resp2.Body.Close()
	v2CompRec := env.doJSON("user-v", http.MethodPost, "/api/files/"+initResp.Item.ID+"/versions/complete", map[string]any{
		"mimeType": "text/plain",
	})
	if v2CompRec.Code != http.StatusOK {
		t.Fatalf("expected 200 completing v2, got %d: %s", v2CompRec.Code, v2CompRec.Body.String())
	}

	// Verify quota reflects v2 size (not v1+v2)
	qRec := env.doJSON("user-v", http.MethodGet, "/api/storage/quota", nil)
	var quota Quota
	_ = json.Unmarshal(qRec.Body.Bytes(), &quota)
	if quota.UsedBytes != int64(len(v2Bytes)) || quota.FileCount != 1 {
		t.Fatalf("unexpected quota after v2: %+v", quota)
	}

	// 3. List versions -> 2 versions, v2 latest
	listRec := env.doJSON("user-v", http.MethodGet, "/api/files/"+initResp.Item.ID+"/versions", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("expected 200 listing versions, got %d: %s", listRec.Code, listRec.Body.String())
	}
	var listResp struct {
		Versions []FileVersion `json:"versions"`
	}
	_ = json.Unmarshal(listRec.Body.Bytes(), &listResp)
	if len(listResp.Versions) != 2 || !listResp.Versions[0].IsLatest || listResp.Versions[0].Size != int64(len(v2Bytes)) {
		t.Fatalf("unexpected version list: %+v", listResp.Versions)
	}
	v1ID := listResp.Versions[1].VersionID

	// 4. Download historical v1
	dlV1Rec := env.doJSON("user-v", http.MethodGet, "/api/files/"+initResp.Item.ID+"/versions/"+v1ID+"/download-url", nil)
	if dlV1Rec.Code != http.StatusOK {
		t.Fatalf("expected 200 downloading v1, got %d: %s", dlV1Rec.Code, dlV1Rec.Body.String())
	}
	var dlV1 DownloadURLResult
	_ = json.Unmarshal(dlV1Rec.Body.Bytes(), &dlV1)
	dlResp, err := env.server.Client().Get(dlV1.URL)
	if err != nil || dlResp.StatusCode != http.StatusOK {
		t.Fatalf("GET v1 URL failed: %v", err)
	}
	gotV1, _ := io.ReadAll(dlResp.Body)
	dlResp.Body.Close()
	if !bytes.Equal(gotV1, v1Bytes) {
		t.Fatalf("expected v1 bytes %q, got %q", v1Bytes, gotV1)
	}

	// 5. Restore v1 -> creates v3 as latest and adjusts quota back to len(v1Bytes)
	restoreRec := env.doJSON("user-v", http.MethodPost, "/api/files/"+initResp.Item.ID+"/versions/"+v1ID+"/restore", nil)
	if restoreRec.Code != http.StatusOK {
		t.Fatalf("expected 200 restoring v1, got %d: %s", restoreRec.Code, restoreRec.Body.String())
	}
	listAfterRec := env.doJSON("user-v", http.MethodGet, "/api/files/"+initResp.Item.ID+"/versions", nil)
	var listAfter struct {
		Versions []FileVersion `json:"versions"`
	}
	_ = json.Unmarshal(listAfterRec.Body.Bytes(), &listAfter)
	if len(listAfter.Versions) != 3 || !listAfter.Versions[0].IsLatest || listAfter.Versions[0].Size != int64(len(v1Bytes)) {
		t.Fatalf("expected 3 versions after restore with v1 size latest, got %+v", listAfter.Versions)
	}

	qAfterRec := env.doJSON("user-v", http.MethodGet, "/api/storage/quota", nil)
	var quotaAfter Quota
	_ = json.Unmarshal(qAfterRec.Body.Bytes(), &quotaAfter)
	if quotaAfter.UsedBytes != int64(len(v1Bytes)) {
		t.Fatalf("expected quota %d after restore, got %d", len(v1Bytes), quotaAfter.UsedBytes)
	}
}

func TestConcurrentUploadActivationAndThumbnailUpdate(t *testing.T) {
	env := newMockDriveEnv(t, 10*1024*1024, 50*1024*1024)
	defer env.Close()
	ctx := context.Background()

	// Case A: SQS thumbnail worker finishes BEFORE upload completion activates the item.
	itemA := Item{
		ID:        "race-item-a",
		OwnerSub:  "user-race",
		ParentID:  RootFolderID,
		Type:      ItemTypeFile,
		Name:      "early-thumb.png",
		NameLower: "early-thumb.png",
		MimeType:  "image/png",
		Size:      128,
		Status:    StatusPending,
		S3Key:     "users/user-race/race-item-a/early-thumb.png",
		UploadID:  "mp-1",
		CreatedAt: "2026-12-20T00:00:00Z",
		UpdatedAt: "2026-12-20T00:00:00Z",
	}
	if err := env.store.PutItem(ctx, itemA); err != nil {
		t.Fatalf("PutItem A: %v", err)
	}
	if err := env.store.UpdateThumbnail(ctx, "user-race", "race-item-a", "thumbnails/user-race/race-item-a.jpg", ThumbnailStatusReady); err != nil {
		t.Fatalf("UpdateThumbnail A: %v", err)
	}
	itemA.Status = StatusActive
	itemA.UploadID = ""
	if err := env.store.ActivateUpload(ctx, itemA, ThumbnailStatusPending); err != nil {
		t.Fatalf("ActivateUpload A: %v", err)
	}
	gotA, ok, err := env.store.GetItem(ctx, "user-race", "race-item-a")
	if err != nil || !ok {
		t.Fatalf("GetItem A: ok=%v err=%v", ok, err)
	}
	if gotA.Status != StatusActive || gotA.ThumbnailStatus != ThumbnailStatusReady || gotA.ThumbnailKey != "thumbnails/user-race/race-item-a.jpg" {
		t.Fatalf("expected ACTIVE + READY preserved, got %+v", gotA)
	}

	// Case B: Upload completion activates item, then SQS thumbnail worker marks NONE.
	itemB := Item{
		ID:        "race-item-b",
		OwnerSub:  "user-race",
		ParentID:  RootFolderID,
		Type:      ItemTypeFile,
		Name:      "binary.bin",
		NameLower: "binary.bin",
		MimeType:  "application/octet-stream",
		Size:      256,
		Status:    StatusPending,
		S3Key:     "users/user-race/race-item-b/binary.bin",
		UploadID:  "mp-2",
		CreatedAt: "2026-12-20T00:00:00Z",
		UpdatedAt: "2026-12-20T00:00:00Z",
	}
	if err := env.store.PutItem(ctx, itemB); err != nil {
		t.Fatalf("PutItem B: %v", err)
	}
	itemB.Status = StatusActive
	itemB.UploadID = ""
	if err := env.store.ActivateUpload(ctx, itemB, ThumbnailStatusNone); err != nil {
		t.Fatalf("ActivateUpload B: %v", err)
	}
	if err := env.store.UpdateThumbnail(ctx, "user-race", "race-item-b", "", ThumbnailStatusNone); err != nil {
		t.Fatalf("UpdateThumbnail B: %v", err)
	}
	gotB, ok, err := env.store.GetItem(ctx, "user-race", "race-item-b")
	if err != nil || !ok {
		t.Fatalf("GetItem B: ok=%v err=%v", ok, err)
	}
	if gotB.Status != StatusActive || gotB.ThumbnailStatus != ThumbnailStatusNone {
		t.Fatalf("expected ACTIVE + NONE preserved, got %+v", gotB)
	}
}

type fakeShareMailer struct {
	mu      sync.Mutex
	sent    []notify.ShareEmail
	sendErr error
}

func (f *fakeShareMailer) SendShareEmail(_ context.Context, email notify.ShareEmail) (notify.DeliveryResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sent = append(f.sent, email)
	if f.sendErr != nil {
		return notify.DeliveryResult{Provider: "ses"}, f.sendErr
	}
	return notify.DeliveryResult{Provider: "ses", Queued: true}, nil
}

func TestGrantCollaboratorOptionalEmailNotification(t *testing.T) {
	env := newMockDriveEnv(t, 1024*1024, 10*1024*1024)
	defer env.Close()

	mailer := &fakeShareMailer{}
	env.service.SetShareMailer(mailer)

	folder := env.createFolder(t, "owner", RootFolderID, "Team Docs")

	// 1. Default notify=false must NOT send any email
	rec := env.doJSON("owner", http.MethodPost, "/api/items/"+folder.ID+"/collaborators", map[string]any{
		"email": "quiet@example.com",
		"role":  "viewer",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for silent share, got %d: %s", rec.Code, rec.Body.String())
	}
	var silentResp struct {
		Collaborator CollaboratorGrant       `json:"collaborator"`
		Notification ShareNotificationResult `json:"notification"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &silentResp)
	if silentResp.Notification.Requested || silentResp.Notification.Status != "not_requested" {
		t.Fatalf("expected not_requested notification, got %+v", silentResp.Notification)
	}
	if len(mailer.sent) != 0 {
		t.Fatalf("expected 0 emails sent when notify=false, got %d", len(mailer.sent))
	}

	// 2. notify=true sends an email containing the folder deep link and optional message
	rec = env.doJSON("owner", http.MethodPost, "/api/items/"+folder.ID+"/collaborators", map[string]any{
		"email":   "teammate@example.com",
		"role":    "editor",
		"notify":  true,
		"message": "Here are the specs!",
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 for notified share, got %d: %s", rec.Code, rec.Body.String())
	}
	var notifiedResp struct {
		Collaborator CollaboratorGrant       `json:"collaborator"`
		Notification ShareNotificationResult `json:"notification"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &notifiedResp)
	if !notifiedResp.Notification.Requested || notifiedResp.Notification.Status != "queued" || notifiedResp.Notification.Provider != "ses" {
		t.Fatalf("expected queued notification, got %+v", notifiedResp.Notification)
	}
	if len(mailer.sent) != 1 {
		t.Fatalf("expected 1 email sent, got %d", len(mailer.sent))
	}
	sent := mailer.sent[0]
	if sent.RecipientEmail != "teammate@example.com" || sent.OwnerEmail != "owner@example.com" || sent.ItemName != "Team Docs" || sent.ItemType != ItemTypeFolder || sent.Role != RoleEditor || sent.Message != "Here are the specs!" {
		t.Fatalf("unexpected email fields: %+v", sent)
	}
	expectedURL := "http://localhost:3000/drive?folder=" + url.QueryEscape(folder.ID) + "&owner=owner&view=shared"
	if sent.ShareURL != expectedURL {
		t.Fatalf("expected folder deep link %q, got %q", expectedURL, sent.ShareURL)
	}

	// 3. Mailer failure must not block collaborator access grant
	mailer.sendErr = errors.New("ses down")
	rec = env.doJSON("owner", http.MethodPost, "/api/items/"+folder.ID+"/collaborators", map[string]any{
		"email":  "backup@example.com",
		"role":   "viewer",
		"notify": true,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 even when mailer fails, got %d: %s", rec.Code, rec.Body.String())
	}
	var failedResp struct {
		Collaborator CollaboratorGrant       `json:"collaborator"`
		Notification ShareNotificationResult `json:"notification"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &failedResp)
	if failedResp.Collaborator.RecipientEmail != "backup@example.com" || failedResp.Notification.Status != "failed" {
		t.Fatalf("expected grant saved with failed notification, got %+v", failedResp)
	}
}

// --- In-Memory DynamoDB + S3 Mock Server ---

type mockS3Version struct {
	VersionID    string
	Data         []byte
	LastModified string
	ETag         string
}

type mockDriveEnv struct {
	t       *testing.T
	server  *httptest.Server
	mux     *http.ServeMux
	store   *Store
	service *Service

	mu         sync.Mutex
	table      map[string]map[string]awsclient.AttrValue // "PK|SK" -> item
	objects    map[string][]byte                         // "/bucket/key" -> latest bytes
	versions   map[string][]mockS3Version                // "/bucket/key" -> ordered oldest..newest
	nextVerID  int
	multiparts map[string]map[int][]byte                 // uploadID -> partNumber -> bytes
	nextMPID   int
}

func newMockDriveEnv(t *testing.T, maxUpload, quotaLimit int64) *mockDriveEnv {
	t.Helper()
	env := &mockDriveEnv{
		t:          t,
		table:      make(map[string]map[string]awsclient.AttrValue),
		objects:    make(map[string][]byte),
		versions:   make(map[string][]mockS3Version),
		multiparts: make(map[string]map[int][]byte),
	}
	env.server = httptest.NewServer(http.HandlerFunc(env.serveAWS))

	cfg := config.Config{
		FrontendURL:             "http://localhost:3000",
		AWSRegion:               "us-east-1",
		AWSAccessKeyID:          "test",
		AWSSecretAccessKey:      "test",
		S3BucketName:            "test-bucket",
		S3Endpoint:              env.server.URL,
		S3PublicEndpoint:        env.server.URL,
		S3ForcePathStyle:        true,
		DynamoDBTableName:       "test-table",
		DynamoDBEndpoint:        env.server.URL,
		MaxUploadBytes:          maxUpload,
		DefaultQuotaBytes:       quotaLimit,
		MultipartThresholdBytes: 20 * 1024 * 1024,
		MultipartPartSizeBytes:  8 * 1024 * 1024,
	}

	creds := awsclient.Credentials{AccessKeyID: "test", SecretAccessKey: "test"}
	s3Client := awsclient.NewS3Client(awsclient.S3Config{
		Region:         cfg.AWSRegion,
		Bucket:         cfg.S3BucketName,
		Endpoint:       cfg.S3Endpoint,
		PublicEndpoint: cfg.S3PublicEndpoint,
		ForcePathStyle: true,
		Credentials:    creds,
	}, env.server.Client())
	dynamoClient := awsclient.NewDynamoDBClient(awsclient.DynamoConfig{
		Region:      cfg.AWSRegion,
		TableName:   cfg.DynamoDBTableName,
		Endpoint:    cfg.DynamoDBEndpoint,
		Credentials: creds,
	}, env.server.Client())

	store := NewStore(dynamoClient)
	env.store = store
	svc := NewService(cfg, store, s3Client)
	env.service = svc
	handler := NewHandler(cfg, svc)

	mux := http.NewServeMux()
	handler.RegisterRoutes(mux, func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sub := r.Header.Get("X-Test-User")
			if sub == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			ctx := auth.WithUser(r.Context(), &auth.User{
				Sub:           sub,
				Email:         sub + "@example.com",
				EmailVerified: true,
			})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	})

	env.mux = mux
	return env
}

// Actually, let's inject user cleanly by adding a test-overridable userExtractor on Handler!
func (e *mockDriveEnv) Close() {
	e.server.Close()
}

func (e *mockDriveEnv) s3ObjectCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.objects)
}

func (e *mockDriveEnv) activeMultipartCount() int {
	e.mu.Lock()
	defer e.mu.Unlock()
	return len(e.multiparts)
}

func (e *mockDriveEnv) createFolder(t *testing.T, userSub, parentID, name string) Item {
	t.Helper()
	rec := e.doJSON(userSub, http.MethodPost, "/api/folders", map[string]any{
		"parentId": parentID,
		"name":     name,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201 creating folder %q, got %d: %s", name, rec.Code, rec.Body.String())
	}
	var resp struct {
		Item Item `json:"item"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	return resp.Item
}

func (e *mockDriveEnv) doJSON(userSub, method, target string, body any) *httptest.ResponseRecorder {
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("X-Test-User", userSub)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func (e *mockDriveEnv) serveAWS(w http.ResponseWriter, r *http.Request) {
	if target := r.Header.Get("X-Amz-Target"); strings.HasPrefix(target, "DynamoDB_20120810.") {
		e.handleDynamo(w, r, strings.TrimPrefix(target, "DynamoDB_20120810."))
		return
	}
	e.handleS3(w, r)
}

func (e *mockDriveEnv) handleS3(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Path
	q := r.URL.Query()
	e.mu.Lock()
	defer e.mu.Unlock()

	switch r.Method {
	case http.MethodPost:
		if q.Has("uploads") {
			e.nextMPID++
			uploadID := fmt.Sprintf("mp-upload-%d", e.nextMPID)
			e.multiparts[uploadID] = make(map[int][]byte)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = fmt.Fprintf(w, `<InitiateMultipartUploadResult><UploadId>%s</UploadId></InitiateMultipartUploadResult>`, uploadID)
			return
		}
		if uploadID := q.Get("uploadId"); uploadID != "" {
			partsMap, ok := e.multiparts[uploadID]
			if !ok {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			var reqXML struct {
				Parts []awsclient.CompletedPart `xml:"Part"`
			}
			if err := xml.NewDecoder(r.Body).Decode(&reqXML); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			var combined bytes.Buffer
			for _, p := range reqXML.Parts {
				chunk, exists := partsMap[p.PartNumber]
				if !exists {
					w.WriteHeader(http.StatusBadRequest)
					return
				}
				combined.Write(chunk)
			}
			e.recordS3VersionLocked(key, combined.Bytes())
			delete(e.multiparts, uploadID)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<CompleteMultipartUploadResult><ETag>"assembled"</ETag></CompleteMultipartUploadResult>`))
			return
		}
		w.WriteHeader(http.StatusBadRequest)

	case http.MethodGet:
		if q.Has("versions") {
			prefix := "/test-bucket/" + strings.TrimLeft(q.Get("prefix"), "/")
			var b strings.Builder
			b.WriteString(`<ListVersionsResult>`)
			for objPath, vers := range e.versions {
				if !strings.HasPrefix(objPath, prefix) {
					continue
				}
				objKey := strings.TrimPrefix(objPath, "/test-bucket/")
				for idx, v := range vers {
					isLatest := idx == len(vers)-1
					fmt.Fprintf(
						&b,
						`<Version><Key>%s</Key><VersionId>%s</VersionId><IsLatest>%t</IsLatest><LastModified>%s</LastModified><ETag>"%s"</ETag><Size>%d</Size></Version>`,
						objKey, v.VersionID, isLatest, v.LastModified, v.ETag, len(v.Data),
					)
				}
			}
			b.WriteString(`</ListVersionsResult>`)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(b.String()))
			return
		}
		if verID := q.Get("versionId"); verID != "" {
			for _, v := range e.versions[key] {
				if v.VersionID == verID {
					w.Header().Set("Content-Length", strconv.Itoa(len(v.Data)))
					_, _ = w.Write(v.Data)
					return
				}
			}
			w.WriteHeader(http.StatusNotFound)
			return
		}
		data, ok := e.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = w.Write(data)

	case http.MethodPut:
		if copySrc := r.Header.Get("x-amz-copy-source"); copySrc != "" {
			srcPath, srcQuery, _ := strings.Cut(copySrc, "?")
			decodedPath, _ := url.PathUnescape(srcPath)
			parsedQ, _ := url.ParseQuery(srcQuery)
			srcVerID := parsedQ.Get("versionId")
			var copied []byte
			found := false
			for _, v := range e.versions[decodedPath] {
				if v.VersionID == srcVerID {
					copied = append([]byte(nil), v.Data...)
					found = true
					break
				}
			}
			if !found {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			newVerID := e.recordS3VersionLocked(key, copied)
			w.Header().Set("x-amz-version-id", newVerID)
			w.Header().Set("Content-Type", "application/xml")
			_, _ = w.Write([]byte(`<CopyObjectResult><ETag>"copied"</ETag></CopyObjectResult>`))
			return
		}
		data, _ := io.ReadAll(r.Body)
		if uploadID := q.Get("uploadId"); uploadID != "" {
			partNum, err := strconv.Atoi(q.Get("partNumber"))
			partsMap, ok := e.multiparts[uploadID]
			if err != nil || !ok || partNum < 1 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			partsMap[partNum] = data
			sum := md5.Sum(data)
			w.Header().Set("ETag", `"`+hex.EncodeToString(sum[:])+`"`)
			w.WriteHeader(http.StatusOK)
			return
		}
		verID := e.recordS3VersionLocked(key, data)
		w.Header().Set("x-amz-version-id", verID)
		w.WriteHeader(http.StatusOK)

	case http.MethodHead:
		data, ok := e.objects[key]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		w.WriteHeader(http.StatusOK)

	case http.MethodDelete:
		if uploadID := q.Get("uploadId"); uploadID != "" {
			delete(e.multiparts, uploadID)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if verID := q.Get("versionId"); verID != "" {
			vers := e.versions[key]
			kept := vers[:0]
			for _, v := range vers {
				if v.VersionID != verID {
					kept = append(kept, v)
				}
			}
			if len(kept) == 0 {
				delete(e.versions, key)
				delete(e.objects, key)
			} else {
				e.versions[key] = kept
				e.objects[key] = kept[len(kept)-1].Data
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		delete(e.objects, key)
		delete(e.versions, key)
		w.WriteHeader(http.StatusNoContent)

	default:
		w.WriteHeader(http.StatusMethodNotAllowed)
	}
}

func (e *mockDriveEnv) recordS3VersionLocked(key string, data []byte) string {
	e.nextVerID++
	verID := fmt.Sprintf("ver-%d", e.nextVerID)
	sum := md5.Sum(data)
	ts := time.Now().UTC().Add(time.Duration(e.nextVerID) * time.Second).Format(time.RFC3339)
	copied := append([]byte(nil), data...)
	e.objects[key] = copied
	e.versions[key] = append(e.versions[key], mockS3Version{
		VersionID:    verID,
		Data:         copied,
		LastModified: ts,
		ETag:         hex.EncodeToString(sum[:]),
	})
	return verID
}

func (e *mockDriveEnv) handleDynamo(w http.ResponseWriter, r *http.Request, action string) {
	var body map[string]json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&body)

	e.mu.Lock()
	defer e.mu.Unlock()

	switch action {
	case "PutItem":
		var item map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["Item"], &item)
		k := awsclient.GetS(item, "PK") + "|" + awsclient.GetS(item, "SK")
		e.table[k] = item
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "GetItem":
		var key map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["Key"], &key)
		k := awsclient.GetS(key, "PK") + "|" + awsclient.GetS(key, "SK")
		if item, ok := e.table[k]; ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"Item": item})
		} else {
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}

	case "DeleteItem":
		var key map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["Key"], &key)
		k := awsclient.GetS(key, "PK") + "|" + awsclient.GetS(key, "SK")
		delete(e.table, k)
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "UpdateItem":
		var key map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["Key"], &key)
		var condExpr, updateExpr string
		_ = json.Unmarshal(body["ConditionExpression"], &condExpr)
		_ = json.Unmarshal(body["UpdateExpression"], &updateExpr)
		var names map[string]string
		_ = json.Unmarshal(body["ExpressionAttributeNames"], &names)
		var vals map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["ExpressionAttributeValues"], &vals)

		k := awsclient.GetS(key, "PK") + "|" + awsclient.GetS(key, "SK")
		item, exists := e.table[k]
		if condExpr != "" && !evalMockDynamoCondition(condExpr, item, exists, names, vals) {
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"__type":  "com.amazonaws.dynamodb.v20120810#ConditionalCheckFailedException",
				"message": "The conditional request failed",
			})
			return
		}
		if !exists {
			item = make(map[string]awsclient.AttrValue)
			for attrK, attrV := range key {
				item[attrK] = attrV
			}
			e.table[k] = item
		}

		// Handle ADD, SET, and REMOVE clauses for mock unit tests
		if strings.HasPrefix(updateExpr, "ADD ") {
			for _, clause := range strings.Split(strings.TrimPrefix(updateExpr, "ADD "), ",") {
				fields := strings.Fields(strings.TrimSpace(clause))
				if len(fields) != 2 {
					continue
				}
				attrName := fields[0]
				if mapped, found := names[attrName]; found {
					attrName = mapped
				}
				delta := awsclient.GetN(vals, fields[1])
				curr := awsclient.GetN(item, attrName)
				item[attrName] = awsclient.N(curr + delta)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{})
			return
		}

		setPart := updateExpr
		removePart := ""
		if idx := strings.Index(updateExpr, " REMOVE "); idx >= 0 {
			setPart = updateExpr[:idx]
			removePart = updateExpr[idx+len(" REMOVE "):]
		}
		if strings.HasPrefix(setPart, "SET ") {
			for _, assign := range strings.Split(strings.TrimPrefix(setPart, "SET "), ",") {
				lhs, rhs, ok := strings.Cut(strings.TrimSpace(assign), "=")
				if !ok {
					continue
				}
				attrName := strings.TrimSpace(lhs)
				if mapped, found := names[attrName]; found {
					attrName = mapped
				}
				rhs = strings.TrimSpace(rhs)
				if strings.HasPrefix(rhs, "if_not_exists(") && strings.HasSuffix(rhs, ")") {
					inner := strings.TrimSuffix(strings.TrimPrefix(rhs, "if_not_exists("), ")")
					_, fallbackExpr, _ := strings.Cut(inner, ",")
					if _, already := item[attrName]; !already {
						if val, found := vals[strings.TrimSpace(fallbackExpr)]; found {
							item[attrName] = val
						}
					}
					continue
				}
				if val, found := vals[rhs]; found {
					item[attrName] = val
				}
			}
		}
		if removePart != "" {
			for _, attr := range strings.Split(removePart, ",") {
				attrName := strings.TrimSpace(attr)
				if mapped, found := names[attrName]; found {
					attrName = mapped
				}
				delete(item, attrName)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "Query":
		var indexName string
		_ = json.Unmarshal(body["IndexName"], &indexName)
		var vals map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["ExpressionAttributeValues"], &vals)
		var scanForward *bool
		_ = json.Unmarshal(body["ScanIndexForward"], &scanForward)

		pkVal := awsclient.GetS(vals, ":pk")
		prefixVal := awsclient.GetS(vals, ":prefix")

		pkField, skField := "PK", "SK"
		if indexName == "GSI1" {
			pkField, skField = "GSI1PK", "GSI1SK"
		} else if indexName == "GSI2" {
			pkField, skField = "GSI2PK", "GSI2SK"
		}

		var matched []map[string]awsclient.AttrValue
		for _, item := range e.table {
			if awsclient.GetS(item, pkField) != pkVal {
				continue
			}
			if prefixVal != "" && !strings.HasPrefix(awsclient.GetS(item, skField), prefixVal) {
				continue
			}
			matched = append(matched, item)
		}
		sort.Slice(matched, func(i, j int) bool {
			si := awsclient.GetS(matched[i], skField)
			sj := awsclient.GetS(matched[j], skField)
			if scanForward != nil && !*scanForward {
				return si > sj
			}
			return si < sj
		})
		_ = json.NewEncoder(w).Encode(map[string]any{"Items": matched})
	}
}

// evalMockDynamoCondition evaluates the subset of DynamoDB ConditionExpression
// syntax used by CloudDrive (parentheses, AND, OR, attribute_exists,
// attribute_not_exists, =, <=, >=, <) under the mock table mutex.
func evalMockDynamoCondition(
	expr string,
	item map[string]awsclient.AttrValue,
	exists bool,
	names map[string]string,
	vals map[string]awsclient.AttrValue,
) bool {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return true
	}

	// Strip matching outer parentheses.
	for strings.HasPrefix(expr, "(") && strings.HasSuffix(expr, ")") {
		depth := 0
		wrapsAll := true
		for i, ch := range expr {
			switch ch {
			case '(':
				depth++
			case ')':
				depth--
				if depth == 0 && i < len(expr)-1 {
					wrapsAll = false
				}
			}
		}
		if !wrapsAll {
			break
		}
		expr = strings.TrimSpace(expr[1 : len(expr)-1])
	}

	// Lowest precedence: top-level OR
	if parts := splitTopLevelKeyword(expr, " OR "); len(parts) > 1 {
		for _, p := range parts {
			if evalMockDynamoCondition(p, item, exists, names, vals) {
				return true
			}
		}
		return false
	}

	// Next precedence: top-level AND
	if parts := splitTopLevelKeyword(expr, " AND "); len(parts) > 1 {
		for _, p := range parts {
			if !evalMockDynamoCondition(p, item, exists, names, vals) {
				return false
			}
		}
		return true
	}

	resolveName := func(raw string) string {
		raw = strings.TrimSpace(raw)
		if mapped, ok := names[raw]; ok {
			return mapped
		}
		return raw
	}

	if strings.HasPrefix(expr, "attribute_exists(") && strings.HasSuffix(expr, ")") {
		attr := resolveName(expr[len("attribute_exists(") : len(expr)-1])
		if !exists {
			return false
		}
		_, ok := item[attr]
		return ok
	}
	if strings.HasPrefix(expr, "attribute_not_exists(") && strings.HasSuffix(expr, ")") {
		attr := resolveName(expr[len("attribute_not_exists(") : len(expr)-1])
		if !exists {
			return true
		}
		_, ok := item[attr]
		return !ok
	}

	for _, op := range []string{" <= ", " >= ", " < ", " = "} {
		if lhs, rhs, ok := strings.Cut(expr, op); ok {
			if !exists {
				return false
			}
			attr := resolveName(lhs)
			attrVal, present := item[attr]
			if !present {
				return false
			}
			valKey := strings.TrimSpace(rhs)
			targetVal, okVal := vals[valKey]
			if !okVal {
				return false
			}
			switch op {
			case " = ":
				if attrVal.S != nil && targetVal.S != nil {
					return *attrVal.S == *targetVal.S
				}
				return awsclient.GetN(item, attr) == awsclient.GetN(vals, valKey)
			case " <= ":
				return awsclient.GetN(item, attr) <= awsclient.GetN(vals, valKey)
			case " >= ":
				return awsclient.GetN(item, attr) >= awsclient.GetN(vals, valKey)
			case " < ":
				return awsclient.GetN(item, attr) < awsclient.GetN(vals, valKey)
			}
		}
	}
	return true
}

func splitTopLevelKeyword(expr, kw string) []string {
	var parts []string
	depth := 0
	last := 0
	for i := 0; i < len(expr); i++ {
		switch expr[i] {
		case '(':
			depth++
		case ')':
			depth--
		}
		if depth == 0 && strings.HasPrefix(expr[i:], kw) {
			parts = append(parts, expr[last:i])
			i += len(kw) - 1
			last = i + 1
		}
	}
	if len(parts) == 0 {
		return nil
	}
	parts = append(parts, expr[last:])
	return parts
}

var _ = context.Background
