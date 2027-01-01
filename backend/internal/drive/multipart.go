package drive

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"cloud-drive/backend/internal/awsclient"
)

const (
	s3MinPartSizeBytes   = 5 * 1024 * 1024 // 5 MiB S3 minimum (all parts except last)
	s3MaxMultipartParts  = 10000
	maxPartURLsPerBatch  = 50
	multipartPresignTTL  = 15 * time.Minute
	maxCompleteBodyBytes = 1024 * 1024 // 1 MiB (supports up to 10,000 parts JSON)
)

func (s *Service) computeMultipartPlan(totalSize int64) (partSize int64, totalParts int) {
	partSize = s.cfg.MultipartPartSizeBytes
	if partSize < s3MinPartSizeBytes {
		partSize = s3MinPartSizeBytes
	}

	minRequiredPartSize := (totalSize + s3MaxMultipartParts - 1) / s3MaxMultipartParts
	if minRequiredPartSize > partSize {
		partSize = minRequiredPartSize
	}
	if partSize < s3MinPartSizeBytes {
		partSize = s3MinPartSizeBytes
	}

	totalParts = int((totalSize + partSize - 1) / partSize)
	if totalParts < 1 {
		totalParts = 1
	}
	return partSize, totalParts
}

func (s *Service) InitMultipartUpload(ctx context.Context, userSub, parentID, rawName, rawMime string, size int64) (MultipartInitResult, error) {
	if parentID == "" {
		parentID = RootFolderID
	}
	name, err := validateItemName(rawName)
	if err != nil {
		return MultipartInitResult{}, fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
	}
	if size <= 0 {
		return MultipartInitResult{}, fmt.Errorf("%w: multipart upload requires a non-empty file", ErrInvalidInput)
	}
	if size > s.cfg.MaxUploadBytes {
		return MultipartInitResult{}, ErrFileTooLarge
	}
	if err := s.ensureActiveFolder(ctx, userSub, parentID); err != nil {
		return MultipartInitResult{}, err
	}

	quota, err := s.GetQuota(ctx, userSub)
	if err != nil {
		return MultipartInitResult{}, err
	}
	if quota.UsedBytes+size > quota.LimitBytes {
		return MultipartInitResult{}, ErrQuotaExceeded
	}

	finalName, err := s.deduplicateName(ctx, userSub, parentID, name)
	if err != nil {
		return MultipartInitResult{}, err
	}

	id, err := generateID()
	if err != nil {
		return MultipartInitResult{}, err
	}
	mimeType := normalizeMimeType(rawMime)
	s3Key := fmt.Sprintf("users/%s/%s/%s", userSub, id, sanitizeS3Filename(finalName))

	uploadID, err := s.s3.CreateMultipartUpload(ctx, s3Key, mimeType)
	if err != nil {
		return MultipartInitResult{}, err
	}

	now := s.nowFunc().UTC().Format(time.RFC3339Nano)
	item := Item{
		ID:        id,
		OwnerSub:  userSub,
		ParentID:  parentID,
		Type:      ItemTypeFile,
		Name:      finalName,
		NameLower: strings.ToLower(finalName),
		MimeType:  mimeType,
		Size:      size,
		Status:    StatusPending,
		S3Key:     s3Key,
		UploadID:  uploadID,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.PutItem(ctx, item); err != nil {
		_ = s.s3.AbortMultipartUpload(ctx, s3Key, uploadID)
		return MultipartInitResult{}, err
	}

	partSize, totalParts := s.computeMultipartPlan(size)
	return MultipartInitResult{
		Item:       item,
		PartSize:   partSize,
		TotalParts: totalParts,
	}, nil
}

func (s *Service) GetMultipartPartURLs(ctx context.Context, userSub, itemID string, parts []MultipartPartRequest) ([]MultipartPartURL, error) {
	if len(parts) == 0 || len(parts) > maxPartURLsPerBatch {
		return nil, fmt.Errorf("%w: request between 1 and %d parts per call", ErrInvalidInput, maxPartURLsPerBatch)
	}

	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return nil, err
	}
	if !ok || item.Type != ItemTypeFile || item.Status != StatusPending || item.UploadID == "" {
		return nil, ErrNotFound
	}

	out := make([]MultipartPartURL, 0, len(parts))
	seen := make(map[int]struct{}, len(parts))
	for _, p := range parts {
		if p.PartNumber < 1 || p.PartNumber > s3MaxMultipartParts {
			return nil, fmt.Errorf("%w: invalid partNumber %d", ErrInvalidInput, p.PartNumber)
		}
		if p.Size < 0 {
			return nil, fmt.Errorf("%w: invalid part size", ErrInvalidInput)
		}
		if _, dup := seen[p.PartNumber]; dup {
			continue
		}
		seen[p.PartNumber] = struct{}{}

		urlStr, err := s.s3.PresignUploadPart(item.S3Key, item.UploadID, p.PartNumber, p.Size, multipartPresignTTL)
		if err != nil {
			return nil, err
		}
		out = append(out, MultipartPartURL{
			PartNumber: p.PartNumber,
			UploadURL:  urlStr,
			ExpiresIn:  int(multipartPresignTTL.Seconds()),
		})
	}
	return out, nil
}

func (s *Service) CompleteMultipartUpload(ctx context.Context, userSub, itemID string, parts []awsclient.CompletedPart) (Item, error) {
	if len(parts) == 0 || len(parts) > s3MaxMultipartParts {
		return Item{}, fmt.Errorf("%w: completed parts are required", ErrInvalidInput)
	}

	seen := make(map[int]struct{}, len(parts))
	for _, p := range parts {
		if p.PartNumber < 1 || p.PartNumber > s3MaxMultipartParts || strings.TrimSpace(p.ETag) == "" {
			return Item{}, fmt.Errorf("%w: each part requires a valid partNumber and etag", ErrInvalidInput)
		}
		if _, dup := seen[p.PartNumber]; dup {
			return Item{}, fmt.Errorf("%w: duplicate partNumber %d", ErrInvalidInput, p.PartNumber)
		}
		seen[p.PartNumber] = struct{}{}
	}

	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return Item{}, err
	}
	if !ok || item.Type != ItemTypeFile {
		return Item{}, ErrNotFound
	}
	if item.Status == StatusActive {
		return item, nil
	}
	if item.Status != StatusPending || item.UploadID == "" {
		return Item{}, ErrInvalidInput
	}

	if err := s.s3.CompleteMultipartUpload(ctx, item.S3Key, item.UploadID, parts); err != nil {
		return Item{}, err
	}

	meta, err := s.s3.HeadObject(ctx, item.S3Key)
	if err != nil {
		if errors.Is(err, awsclient.ErrObjectNotFound) {
			return Item{}, ErrUploadNotFound
		}
		return Item{}, err
	}

	actualSize := meta.ContentLength
	if actualSize < 0 {
		actualSize = item.Size
	}
	if actualSize > s.cfg.MaxUploadBytes {
		_ = s.s3.DeleteObject(ctx, item.S3Key)
		_ = s.store.DeleteItem(ctx, userSub, itemID)
		return Item{}, ErrFileTooLarge
	}

	item.Size = actualSize
	item.Status = StatusActive
	item.UploadID = ""
	defaultThumbStatus := s.initialThumbnailStatus(item.MimeType, item.Name, actualSize)
	if item.ThumbnailStatus == "" {
		item.ThumbnailStatus = defaultThumbStatus
	}
	item.UpdatedAt = s.nowFunc().UTC().Format(time.RFC3339Nano)
	if err := s.store.ActivatePendingUpload(ctx, item, defaultThumbStatus); err != nil {
		if errors.Is(err, awsclient.ErrConditionalCheckFailed) {
			latest, exists, getErr := s.store.GetItem(ctx, userSub, itemID)
			if getErr != nil {
				return Item{}, getErr
			}
			if exists && latest.Status == StatusActive {
				return latest, nil
			}
			return Item{}, ErrInvalidInput
		}
		return Item{}, err
	}
	if err := s.store.ConsumeQuota(ctx, userSub, actualSize, 1, s.cfg.DefaultQuotaBytes); err != nil {
		if errors.Is(err, ErrQuotaExceeded) {
			_ = s.s3.DeleteAllObjectVersions(ctx, item.S3Key)
			_ = s.store.DeleteItem(ctx, userSub, itemID)
		}
		return Item{}, err
	}

	return item, nil
}

func (s *Service) AbortMultipartUpload(ctx context.Context, userSub, itemID string) error {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return err
	}
	if !ok || item.Type != ItemTypeFile {
		return ErrNotFound
	}
	if item.Status != StatusPending {
		return ErrInvalidInput
	}

	if item.UploadID != "" {
		if err := s.s3.AbortMultipartUpload(ctx, item.S3Key, item.UploadID); err != nil {
			return err
		}
	}
	return s.store.DeleteItem(ctx, userSub, itemID)
}

func (h *Handler) HandleInitMultipartUpload(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	var body struct {
		ParentID string `json:"parentId"`
		Name     string `json:"name"`
		MimeType string `json:"mimeType"`
		Size     int64  `json:"size"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}

	res, err := h.service.InitMultipartUpload(r.Context(), user.Sub, body.ParentID, body.Name, body.MimeType, body.Size)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) HandleMultipartPartURLs(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Parts []MultipartPartRequest `json:"parts"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}

	urls, err := h.service.GetMultipartPartURLs(r.Context(), user.Sub, itemID, body.Parts)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"parts": urls})
}

func (h *Handler) HandleCompleteMultipartUpload(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Parts []awsclient.CompletedPart `json:"parts"`
	}
	if !decodeJSONWithLimit(w, r, &body, maxCompleteBodyBytes) {
		return
	}

	item, err := h.service.CompleteMultipartUpload(r.Context(), user.Sub, itemID, body.Parts)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (h *Handler) HandleAbortMultipartUpload(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	if err := h.service.AbortMultipartUpload(r.Context(), user.Sub, itemID); err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"aborted": true})
}
