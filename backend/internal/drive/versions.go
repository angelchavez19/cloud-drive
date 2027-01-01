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

func (s *Service) ListFileVersions(ctx context.Context, userSub, itemID string) ([]FileVersion, error) {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return nil, err
	}
	if !ok || item.Status != StatusActive {
		return nil, ErrNotFound
	}
	if item.Type != ItemTypeFile || item.S3Key == "" {
		return nil, ErrNotAFile
	}

	raw, err := s.s3.ListObjectVersions(ctx, item.S3Key)
	if err != nil {
		return nil, err
	}
	versions := make([]FileVersion, 0, len(raw))
	for _, v := range raw {
		versions = append(versions, FileVersion{
			VersionID:    v.VersionID,
			Size:         v.Size,
			ETag:         v.ETag,
			LastModified: v.LastModified,
			IsLatest:     v.IsLatest,
		})
	}
	return versions, nil
}

func (s *Service) InitFileVersionUpload(ctx context.Context, userSub, itemID, rawMime string, size int64) (UploadInitResult, error) {
	if size < 0 {
		return UploadInitResult{}, fmt.Errorf("%w: file size must be non-negative", ErrInvalidInput)
	}
	if size > s.cfg.MaxUploadBytes {
		return UploadInitResult{}, ErrFileTooLarge
	}

	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return UploadInitResult{}, err
	}
	if !ok || item.Status != StatusActive {
		return UploadInitResult{}, ErrNotFound
	}
	if item.Type != ItemTypeFile || item.S3Key == "" {
		return UploadInitResult{}, ErrNotAFile
	}

	delta := size - item.Size
	if delta > 0 {
		quota, err := s.GetQuota(ctx, userSub)
		if err != nil {
			return UploadInitResult{}, err
		}
		if quota.UsedBytes+delta > quota.LimitBytes {
			return UploadInitResult{}, ErrQuotaExceeded
		}
	}

	mimeType := item.MimeType
	if strings.TrimSpace(rawMime) != "" {
		mimeType = normalizeMimeType(rawMime)
	}

	uploadURL, err := s.s3.PresignPutObject(item.S3Key, mimeType, size, presignTTL)
	if err != nil {
		return UploadInitResult{}, err
	}

	return UploadInitResult{
		Item:      item,
		UploadURL: uploadURL,
		Method:    http.MethodPut,
		Headers: map[string]string{
			"Content-Type": mimeType,
		},
		ExpiresIn: int(presignTTL.Seconds()),
	}, nil
}

func (s *Service) CompleteFileVersionUpload(ctx context.Context, userSub, itemID, rawMime string) (Item, error) {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return Item{}, err
	}
	if !ok || item.Status != StatusActive {
		return Item{}, ErrNotFound
	}
	if item.Type != ItemTypeFile || item.S3Key == "" {
		return Item{}, ErrNotAFile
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
		return Item{}, ErrFileTooLarge
	}

	oldSize := item.Size
	delta := actualSize - oldSize
	if delta > 0 {
		if err := s.store.ConsumeQuota(ctx, userSub, delta, 0, s.cfg.DefaultQuotaBytes); err != nil {
			return Item{}, err
		}
	}

	if strings.TrimSpace(rawMime) != "" {
		item.MimeType = normalizeMimeType(rawMime)
	} else if meta.ContentType != "" {
		item.MimeType = normalizeMimeType(meta.ContentType)
	}
	item.Size = actualSize
	item.UpdatedAt = s.nowFunc().UTC().Format(time.RFC3339Nano)

	defaultThumb := s.initialThumbnailStatus(item.MimeType, item.Name, actualSize)
	if err := s.store.ActivateUpload(ctx, item, defaultThumb); err != nil {
		if delta > 0 {
			_ = s.store.ReleaseQuota(ctx, userSub, delta, 0)
		}
		return Item{}, err
	}
	if delta < 0 {
		if err := s.store.ReleaseQuota(ctx, userSub, -delta, 0); err != nil {
			return Item{}, err
		}
	}
	return item, nil
}

func (s *Service) GetFileVersionDownloadURL(ctx context.Context, userSub, itemID, versionID, disposition string) (DownloadURLResult, error) {
	versionID = strings.TrimSpace(versionID)
	if versionID == "" {
		return DownloadURLResult{}, fmt.Errorf("%w: versionId is required", ErrInvalidInput)
	}

	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return DownloadURLResult{}, err
	}
	if !ok || item.Status != StatusActive {
		return DownloadURLResult{}, ErrNotFound
	}
	if item.Type != ItemTypeFile || item.S3Key == "" {
		return DownloadURLResult{}, ErrNotAFile
	}

	versions, err := s.s3.ListObjectVersions(ctx, item.S3Key)
	if err != nil {
		return DownloadURLResult{}, err
	}
	found := false
	for _, v := range versions {
		if v.VersionID == versionID {
			found = true
			break
		}
	}
	if !found {
		return DownloadURLResult{}, ErrNotFound
	}

	mode := "attachment"
	if strings.EqualFold(strings.TrimSpace(disposition), "inline") {
		mode = "inline"
	}
	safeName := sanitizeDispositionFilename(item.Name)
	contentDisp := fmt.Sprintf(`%s; filename="%s"`, mode, safeName)

	presigned, err := s.s3.PresignGetObjectVersion(item.S3Key, versionID, contentDisp, item.MimeType, presignTTL)
	if err != nil {
		return DownloadURLResult{}, err
	}

	return DownloadURLResult{
		URL:       presigned,
		ExpiresIn: int(presignTTL.Seconds()),
		Item:      item,
	}, nil
}

func (s *Service) RestoreFileVersion(ctx context.Context, userSub, itemID, versionID string) (Item, error) {
	versionID = strings.TrimSpace(versionID)
	if versionID == "" {
		return Item{}, fmt.Errorf("%w: versionId is required", ErrInvalidInput)
	}

	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return Item{}, err
	}
	if !ok || item.Status != StatusActive {
		return Item{}, ErrNotFound
	}
	if item.Type != ItemTypeFile || item.S3Key == "" {
		return Item{}, ErrNotAFile
	}

	versions, err := s.s3.ListObjectVersions(ctx, item.S3Key)
	if err != nil {
		return Item{}, err
	}
	var target *awsclient.S3ObjectVersion
	for i := range versions {
		if versions[i].VersionID == versionID {
			target = &versions[i]
			break
		}
	}
	if target == nil {
		return Item{}, ErrNotFound
	}

	delta := target.Size - item.Size
	if delta > 0 {
		quota, err := s.GetQuota(ctx, userSub)
		if err != nil {
			return Item{}, err
		}
		if quota.UsedBytes+delta > quota.LimitBytes {
			return Item{}, ErrQuotaExceeded
		}
	}

	if _, err := s.s3.CopyObjectVersion(ctx, item.S3Key, versionID, item.MimeType); err != nil {
		if errors.Is(err, awsclient.ErrObjectNotFound) {
			return Item{}, ErrNotFound
		}
		return Item{}, err
	}

	actualSize := target.Size
	if meta, err := s.s3.HeadObject(ctx, item.S3Key); err == nil && meta.ContentLength >= 0 {
		actualSize = meta.ContentLength
	}
	finalDelta := actualSize - item.Size
	if finalDelta > 0 {
		if err := s.store.ConsumeQuota(ctx, userSub, finalDelta, 0, s.cfg.DefaultQuotaBytes); err != nil {
			return Item{}, err
		}
	}

	item.Size = actualSize
	item.UpdatedAt = s.nowFunc().UTC().Format(time.RFC3339Nano)
	defaultThumb := s.initialThumbnailStatus(item.MimeType, item.Name, actualSize)
	if err := s.store.ActivateUpload(ctx, item, defaultThumb); err != nil {
		if finalDelta > 0 {
			_ = s.store.ReleaseQuota(ctx, userSub, finalDelta, 0)
		}
		return Item{}, err
	}
	if finalDelta < 0 {
		if err := s.store.ReleaseQuota(ctx, userSub, -finalDelta, 0); err != nil {
			return Item{}, err
		}
	}
	return item, nil
}

func (h *Handler) HandleListFileVersions(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}
	itemID := strings.TrimSpace(r.PathValue("id"))
	versions, err := h.service.ListFileVersions(r.Context(), user.Sub, itemID)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"versions": versions})
}

func (h *Handler) HandleInitFileVersionUpload(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}
	itemID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		MimeType string `json:"mimeType"`
		Size     int64  `json:"size"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	res, err := h.service.InitFileVersionUpload(r.Context(), user.Sub, itemID, body.MimeType, body.Size)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) HandleCompleteFileVersionUpload(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}
	itemID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		MimeType string `json:"mimeType"`
	}
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &body) {
			return
		}
	}
	item, err := h.service.CompleteFileVersionUpload(r.Context(), user.Sub, itemID, body.MimeType)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (h *Handler) HandleFileVersionDownloadURL(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}
	itemID := strings.TrimSpace(r.PathValue("id"))
	versionID := strings.TrimSpace(r.PathValue("versionId"))
	disposition := strings.TrimSpace(r.URL.Query().Get("disposition"))
	res, err := h.service.GetFileVersionDownloadURL(r.Context(), user.Sub, itemID, versionID, disposition)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) HandleRestoreFileVersion(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}
	itemID := strings.TrimSpace(r.PathValue("id"))
	versionID := strings.TrimSpace(r.PathValue("versionId"))
	item, err := h.service.RestoreFileVersion(r.Context(), user.Sub, itemID, versionID)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored": true, "item": item})
}
