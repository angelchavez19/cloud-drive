package drive

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strings"

	"cloud-drive/backend/internal/auth"
	"cloud-drive/backend/internal/config"
)

const maxDriveBodyBytes = 32 * 1024

type Handler struct {
	cfg     config.Config
	service *Service
}

func NewHandler(cfg config.Config, service *Service) *Handler {
	return &Handler{
		cfg:     cfg,
		service: service,
	}
}

func (h *Handler) RegisterRoutes(mux *http.ServeMux, requireAuth func(http.Handler) http.Handler) {
	wrap := func(fn http.HandlerFunc) http.Handler {
		return requireAuth(fn)
	}

	mux.Handle("GET /api/items", wrap(h.HandleListItems))
	mux.Handle("GET /api/folders", wrap(h.HandleListFolders))
	mux.Handle("POST /api/folders", wrap(h.HandleCreateFolder))
	mux.Handle("PATCH /api/items/{id}", wrap(h.HandleUpdateItem))
	mux.Handle("DELETE /api/items/{id}", wrap(h.HandleTrashItem))
	mux.Handle("POST /api/items/{id}/restore", wrap(h.HandleRestoreItem))
	mux.Handle("DELETE /api/items/{id}/permanent", wrap(h.HandleDeletePermanent))
	mux.Handle("DELETE /api/trash", wrap(h.HandleEmptyTrash))

	mux.Handle("POST /api/files/upload-url", wrap(h.HandleInitUpload))
	mux.Handle("POST /api/files/{id}/complete", wrap(h.HandleCompleteUpload))
	mux.Handle("GET /api/files/{id}/download-url", wrap(h.HandleDownloadURL))
	mux.Handle("GET /api/files/{id}/versions", wrap(h.HandleListFileVersions))
	mux.Handle("POST /api/files/{id}/versions/upload-url", wrap(h.HandleInitFileVersionUpload))
	mux.Handle("POST /api/files/{id}/versions/complete", wrap(h.HandleCompleteFileVersionUpload))
	mux.Handle("GET /api/files/{id}/versions/{versionId}/download-url", wrap(h.HandleFileVersionDownloadURL))
	mux.Handle("POST /api/files/{id}/versions/{versionId}/restore", wrap(h.HandleRestoreFileVersion))

	mux.Handle("POST /api/files/multipart/init", wrap(h.HandleInitMultipartUpload))
	mux.Handle("POST /api/files/{id}/multipart/part-urls", wrap(h.HandleMultipartPartURLs))
	mux.Handle("POST /api/files/{id}/multipart/complete", wrap(h.HandleCompleteMultipartUpload))
	mux.Handle("POST /api/files/{id}/multipart/abort", wrap(h.HandleAbortMultipartUpload))

	mux.Handle("POST /api/items/{id}/share", wrap(h.HandleCreateShare))
	mux.Handle("GET /api/items/{id}/shares", wrap(h.HandleListItemShares))
	mux.Handle("DELETE /api/shares/{token}", wrap(h.HandleRevokeShare))

	mux.Handle("GET /api/items/{id}/collaborators", wrap(h.HandleListCollaborators))
	mux.Handle("POST /api/items/{id}/collaborators", wrap(h.HandleGrantCollaborator))
	mux.Handle("DELETE /api/items/{id}/collaborators/{email}", wrap(h.HandleRevokeCollaborator))

	mux.Handle("GET /api/shared-with-me", wrap(h.HandleListSharedWithMe))
	mux.Handle("GET /api/shared/{ownerSub}/{id}/items", wrap(h.HandleListSharedFolderItems))
	mux.Handle("GET /api/shared/{ownerSub}/{id}/download-url", wrap(h.HandleSharedDownloadURL))
	mux.Handle("PATCH /api/shared/{ownerSub}/{id}", wrap(h.HandleUpdateSharedItem))

	mux.Handle("GET /api/storage/quota", wrap(h.HandleQuota))

	// Public share endpoints (no authentication required)
	mux.HandleFunc("GET /api/public/shares/{token}", h.HandlePublicShareInfo)
	mux.HandleFunc("GET /api/public/shares/{token}/download-url", h.HandlePublicShareDownloadURL)
	mux.HandleFunc("POST /api/public/shares/{token}/download-url", h.HandlePublicShareDownloadURL)
}

func (h *Handler) HandleListItems(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}

	q := r.URL.Query()
	result, err := h.service.ListItems(
		r.Context(),
		user.Sub,
		strings.TrimSpace(q.Get("view")),
		strings.TrimSpace(q.Get("parentId")),
		strings.TrimSpace(q.Get("q")),
	)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, result)
}

func (h *Handler) HandleListFolders(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}

	folders, err := h.service.ListAllFolders(r.Context(), user.Sub)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": folders})
}

func (h *Handler) HandleCreateFolder(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	var body struct {
		ParentID string `json:"parentId"`
		Name     string `json:"name"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}

	folder, err := h.service.CreateFolder(r.Context(), user.Sub, body.ParentID, body.Name)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"item": folder})
}

func (h *Handler) HandleUpdateItem(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	if itemID == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "invalid_request", "message": "Missing item ID."})
		return
	}

	var body struct {
		Name     *string `json:"name"`
		ParentID *string `json:"parentId"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if body.Name == nil && body.ParentID == nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "invalid_request", "message": "Provide name or parentId to update."})
		return
	}

	item, err := h.service.UpdateItem(r.Context(), user.Sub, itemID, body.Name, body.ParentID)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (h *Handler) HandleTrashItem(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	if err := h.service.TrashItem(r.Context(), user.Sub, itemID); err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"trashed": true})
}

func (h *Handler) HandleRestoreItem(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	item, err := h.service.RestoreItem(r.Context(), user.Sub, itemID)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"restored": true, "item": item})
}

func (h *Handler) HandleDeletePermanent(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	if err := h.service.DeleteItemPermanently(r.Context(), user.Sub, itemID); err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
}

func (h *Handler) HandleEmptyTrash(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	count, err := h.service.EmptyTrash(r.Context(), user.Sub)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deletedCount": count})
}

func (h *Handler) HandleInitUpload(w http.ResponseWriter, r *http.Request) {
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

	res, err := h.service.InitFileUpload(r.Context(), user.Sub, body.ParentID, body.Name, body.MimeType, body.Size)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, res)
}

func (h *Handler) HandleCompleteUpload(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	item, err := h.service.CompleteFileUpload(r.Context(), user.Sub, itemID)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}

func (h *Handler) HandleDownloadURL(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	disposition := strings.TrimSpace(r.URL.Query().Get("disposition"))
	res, err := h.service.GetDownloadURL(r.Context(), user.Sub, itemID, disposition)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) HandleQuota(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}

	quota, err := h.service.GetQuota(r.Context(), user.Sub)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, quota)
}

func (h *Handler) HandleCreateShare(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		ExpiresInHours int    `json:"expiresInHours"`
		Password       string `json:"password"`
	}
	if r.ContentLength > 0 {
		if !decodeJSON(w, r, &body) {
			return
		}
	}

	share, err := h.service.CreateShareLink(r.Context(), user.Sub, itemID, body.ExpiresInHours, body.Password)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{"share": share})
}

func (h *Handler) HandleListItemShares(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}

	itemID := strings.TrimSpace(r.PathValue("id"))
	shares, err := h.service.ListItemShares(r.Context(), user.Sub, itemID)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"shares": shares})
}

func (h *Handler) HandleRevokeShare(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}

	token := strings.TrimSpace(r.PathValue("token"))
	if err := h.service.RevokeShareLink(r.Context(), user.Sub, token); err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (h *Handler) HandlePublicShareInfo(w http.ResponseWriter, r *http.Request) {
	if !h.service.Ready() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code":    "storage_not_configured",
			"message": "Drive storage is not configured.",
		})
		return
	}

	token := strings.TrimSpace(r.PathValue("token"))
	file, err := h.service.GetPublicShare(r.Context(), token)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"file": file})
}

func (h *Handler) HandlePublicShareDownloadURL(w http.ResponseWriter, r *http.Request) {
	if !h.service.Ready() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code":    "storage_not_configured",
			"message": "Drive storage is not configured.",
		})
		return
	}

	token := strings.TrimSpace(r.PathValue("token"))
	disposition := strings.TrimSpace(r.URL.Query().Get("disposition"))
	password := ""

	if r.Method == http.MethodPost {
		var body struct {
			Password    string `json:"password"`
			Disposition string `json:"disposition"`
		}
		if r.ContentLength > 0 {
			if !decodeJSON(w, r, &body) {
				return
			}
		}
		password = body.Password
		if body.Disposition != "" {
			disposition = body.Disposition
		}
	}

	res, err := h.service.GetPublicShareDownloadURL(r.Context(), token, disposition, password)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) requireReadyUser(w http.ResponseWriter, r *http.Request, mutating bool) (*auth.User, bool) {
	if mutating && !h.isTrustedOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"code":    "invalid_origin",
			"message": "Request origin is not allowed.",
		})
		return nil, false
	}

	if !h.service.Ready() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"code":    "storage_not_configured",
			"message": "Drive storage (S3_BUCKET_NAME / DYNAMODB_TABLE_NAME) is not configured yet. Run 'pnpm setup' or configure backend/.env.",
		})
		return nil, false
	}

	user, ok := auth.UserFromContext(r.Context())
	if !ok || user == nil || user.Sub == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "unauthorized",
			"message": "Unauthorized",
		})
		return nil, false
	}
	return user, true
}

func (h *Handler) isTrustedOrigin(r *http.Request) bool {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		return origin == h.cfg.FrontendURL
	}
	if fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); fetchSite != "" {
		return fetchSite == "same-origin" || fetchSite == "same-site" || fetchSite == "none"
	}
	return true
}

func (h *Handler) writeDriveError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, ErrNotFound), errors.Is(err, ErrInvalidParent), errors.Is(err, ErrShareNotFound):
		writeJSON(w, http.StatusNotFound, map[string]any{"code": "not_found", "message": err.Error()})
	case errors.Is(err, ErrConflict):
		writeJSON(w, http.StatusConflict, map[string]any{"code": "conflict", "message": err.Error()})
	case errors.Is(err, ErrInvalidInput), errors.Is(err, ErrCircularMove), errors.Is(err, ErrNotAFile), errors.Is(err, ErrNotInTrash):
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "invalid_request", "message": err.Error()})
	case errors.Is(err, ErrFileTooLarge):
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"code": "file_too_large", "message": err.Error()})
	case errors.Is(err, ErrQuotaExceeded):
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"code": "quota_exceeded", "message": err.Error()})
	case errors.Is(err, ErrSharePasswordRequired):
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": "password_required", "message": err.Error()})
	case errors.Is(err, ErrInvalidSharePassword):
		writeJSON(w, http.StatusUnauthorized, map[string]any{"code": "invalid_password", "message": err.Error()})
	case errors.Is(err, ErrForbidden):
		writeJSON(w, http.StatusForbidden, map[string]any{"code": "forbidden", "message": err.Error()})
	case errors.Is(err, ErrUploadNotFound):
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": "upload_not_found", "message": err.Error()})
	default:
		log.Printf("Drive API error: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{"code": "storage_error", "message": "Storage operation failed. Please try again."})
	}
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeJSONWithLimit(w, r, dst, maxDriveBodyBytes)
}

func decodeJSONWithLimit(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_json",
			"message": "Invalid JSON request body.",
		})
		return false
	}
	return true
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
