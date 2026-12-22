package drive

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"net/http"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"cloud-drive/backend/internal/notify"
)

const (
	pbkdf2Iterations = 120_000
	pbkdf2KeyLen     = 32
	pbkdf2SaltLen    = 16
)

func hashSharePassword(password string) (string, error) {
	salt := make([]byte, pbkdf2SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	dk := pbkdf2HMACSHA256([]byte(password), salt, pbkdf2Iterations, pbkdf2KeyLen)
	return fmt.Sprintf(
		"pbkdf2_sha256$%d$%s$%s",
		pbkdf2Iterations,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(dk),
	), nil
}

func verifySharePassword(password, encoded string) bool {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != "pbkdf2_sha256" {
		return false
	}
	iters, err := strconv.Atoi(parts[1])
	if err != nil || iters < 10_000 {
		return false
	}
	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return false
	}
	expected, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil || len(expected) == 0 {
		return false
	}
	actual := pbkdf2HMACSHA256([]byte(password), salt, iters, len(expected))
	return subtle.ConstantTimeCompare(actual, expected) == 1
}

// pbkdf2HMACSHA256 implements RFC 2898 PBKDF2-HMAC-SHA256 using Go stdlib only.
func pbkdf2HMACSHA256(password, salt []byte, iter, keyLen int) []byte {
	hashLen := sha256.Size
	numBlocks := (keyLen + hashLen - 1) / hashLen
	dk := make([]byte, 0, numBlocks*hashLen)

	var blockBuf [4]byte
	for block := 1; block <= numBlocks; block++ {
		mac := hmac.New(sha256.New, password)
		mac.Write(salt)
		binary.BigEndian.PutUint32(blockBuf[:], uint32(block))
		mac.Write(blockBuf[:])
		u := mac.Sum(nil)

		t := make([]byte, len(u))
		copy(t, u)
		for i := 2; i <= iter; i++ {
			mac.Reset()
			mac.Write(u)
			u = mac.Sum(u[:0])
			for j := range t {
				t[j] ^= u[j]
			}
		}
		dk = append(dk, t...)
	}
	return dk[:keyLen]
}

func normalizeCollaboratorEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	if email == "" || len(email) > 254 {
		return "", errors.New("valid recipient email is required")
	}
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", errors.New("valid recipient email is required")
	}
	at := strings.LastIndex(email, "@")
	if at <= 0 || at == len(email)-1 || !strings.Contains(email[at+1:], ".") {
		return "", errors.New("valid recipient email is required")
	}
	return email, nil
}

const maxShareMessageRunes = 500

func buildSharedItemURL(frontendURL, ownerSub string, item Item) string {
	base := strings.TrimRight(strings.TrimSpace(frontendURL), "/")
	if base == "" {
		base = "http://localhost:3000"
	}
	params := url.Values{}
	params.Set("view", "shared")
	params.Set("owner", ownerSub)
	if item.Type == ItemTypeFolder {
		params.Set("folder", item.ID)
	} else {
		params.Set("item", item.ID)
	}
	return base + "/drive?" + params.Encode()
}

func (s *Service) GrantCollaborator(ctx context.Context, ownerSub, ownerEmail, itemID, rawRecipientEmail, role string, opts GrantCollaboratorOptions) (CollaboratorGrant, ShareNotificationResult, error) {
	recipient, err := normalizeCollaboratorEmail(rawRecipientEmail)
	if err != nil {
		return CollaboratorGrant{}, ShareNotificationResult{}, fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
	}
	if strings.EqualFold(recipient, strings.TrimSpace(ownerEmail)) {
		return CollaboratorGrant{}, ShareNotificationResult{}, fmt.Errorf("%w: you cannot share a file with yourself", ErrInvalidInput)
	}
	role = strings.ToLower(strings.TrimSpace(role))
	if role != RoleViewer && role != RoleEditor {
		return CollaboratorGrant{}, ShareNotificationResult{}, fmt.Errorf("%w: role must be 'viewer' or 'editor'", ErrInvalidInput)
	}
	message := strings.TrimSpace(opts.Message)
	if utf8.RuneCountInString(message) > maxShareMessageRunes {
		return CollaboratorGrant{}, ShareNotificationResult{}, fmt.Errorf("%w: notification message must be %d characters or fewer", ErrInvalidInput, maxShareMessageRunes)
	}

	item, ok, err := s.store.GetItem(ctx, ownerSub, itemID)
	if err != nil {
		return CollaboratorGrant{}, ShareNotificationResult{}, err
	}
	if !ok || item.Status != StatusActive {
		return CollaboratorGrant{}, ShareNotificationResult{}, ErrNotFound
	}
	if item.Type != ItemTypeFile && item.Type != ItemTypeFolder {
		return CollaboratorGrant{}, ShareNotificationResult{}, ErrInvalidInput
	}

	now := s.nowFunc().UTC().Format(time.RFC3339)
	createdAt := now
	if existing, found, err := s.store.GetCollaboratorGrant(ctx, ownerSub, itemID, recipient); err == nil && found && existing.CreatedAt != "" {
		createdAt = existing.CreatedAt
	}

	grant := CollaboratorGrant{
		OwnerSub:       ownerSub,
		OwnerEmail:     strings.ToLower(strings.TrimSpace(ownerEmail)),
		ItemID:         item.ID,
		RecipientEmail: recipient,
		Role:           role,
		CreatedAt:      createdAt,
		UpdatedAt:      now,
	}
	if err := s.store.PutCollaboratorGrant(ctx, grant); err != nil {
		return CollaboratorGrant{}, ShareNotificationResult{}, err
	}

	notification := ShareNotificationResult{
		Requested: opts.Notify,
		Status:    "not_requested",
	}
	if opts.Notify {
		shareURL := buildSharedItemURL(s.cfg.FrontendURL, ownerSub, item)
		notification.ShareURL = shareURL
		if s.shareMailer == nil {
			notification.Status = "failed"
			notification.Detail = "Email notifications are not configured on this server."
			return grant, notification, nil
		}
		delivery, sendErr := s.shareMailer.SendShareEmail(ctx, notify.ShareEmail{
			RecipientEmail: recipient,
			OwnerEmail:     grant.OwnerEmail,
			ItemName:       item.Name,
			ItemType:       item.Type,
			Role:           grant.Role,
			ShareURL:       shareURL,
			Message:        message,
		})
		notification.Provider = delivery.Provider
		if sendErr != nil {
			notification.Status = "failed"
			notification.Detail = "Access was granted, but the email notification could not be queued."
		} else if delivery.Simulated {
			notification.Status = "simulated"
			notification.Detail = "Access granted. No email provider (SES/SMTP) is configured, so the email was logged on the server."
		} else if delivery.Queued {
			notification.Status = "queued"
		} else {
			notification.Status = "sent"
		}
	}

	return grant, notification, nil
}

func (s *Service) ListItemCollaborators(ctx context.Context, ownerSub, itemID string) ([]CollaboratorGrant, error) {
	item, ok, err := s.store.GetItem(ctx, ownerSub, itemID)
	if err != nil {
		return nil, err
	}
	if !ok || item.Status != StatusActive {
		return nil, ErrNotFound
	}
	return s.store.ListCollaboratorsForItem(ctx, ownerSub, itemID)
}

func (s *Service) RevokeCollaborator(ctx context.Context, ownerSub, itemID, rawRecipientEmail string) error {
	recipient, err := normalizeCollaboratorEmail(rawRecipientEmail)
	if err != nil {
		return fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
	}
	if _, ok, err := s.store.GetItem(ctx, ownerSub, itemID); err != nil {
		return err
	} else if !ok {
		return ErrNotFound
	}
	return s.store.DeleteCollaboratorGrant(ctx, ownerSub, itemID, recipient)
}

func (s *Service) ListSharedWithMe(ctx context.Context, recipientEmail string, emailVerified bool) ([]SharedWithMeItem, error) {
	if !emailVerified || strings.TrimSpace(recipientEmail) == "" {
		return []SharedWithMeItem{}, nil
	}

	grants, err := s.store.ListGrantsForRecipient(ctx, recipientEmail)
	if err != nil {
		return nil, err
	}

	out := make([]SharedWithMeItem, 0, len(grants))
	for _, g := range grants {
		item, ok, err := s.store.GetItem(ctx, g.OwnerSub, g.ItemID)
		if err != nil || !ok || item.Status != StatusActive {
			continue
		}
		if item.Type != ItemTypeFile && item.Type != ItemTypeFolder {
			continue
		}
		if item.Type == ItemTypeFile && item.ThumbnailStatus == ThumbnailStatusReady && item.ThumbnailKey != "" {
			if signed, err := s.s3.PresignGetObject(item.ThumbnailKey, "inline", "image/jpeg", thumbnailPresignTTL); err == nil {
				item.ThumbnailURL = signed
			}
		}
		out = append(out, SharedWithMeItem{
			OwnerSub:   g.OwnerSub,
			OwnerEmail: g.OwnerEmail,
			Role:       g.Role,
			SharedAt:   g.CreatedAt,
			Item:       item,
		})
	}
	return out, nil
}

// resolveSharedAccess resolves direct or inherited folder collaborator access for
// (ownerSub, itemID). It returns the target item, the effective grant (highest
// privilege along the active ancestor chain), and the path of active items from
// the nearest/highest granted root down to itemID for scoped breadcrumbs.
func (s *Service) resolveSharedAccess(ctx context.Context, recipientEmail string, emailVerified bool, ownerSub, itemID string) (Item, CollaboratorGrant, []Item, error) {
	if !emailVerified || strings.TrimSpace(recipientEmail) == "" {
		return Item{}, CollaboratorGrant{}, nil, ErrForbidden
	}

	target, ok, err := s.store.GetItem(ctx, ownerSub, itemID)
	if err != nil {
		return Item{}, CollaboratorGrant{}, nil, err
	}
	if !ok || target.Status != StatusActive {
		return Item{}, CollaboratorGrant{}, nil, ErrNotFound
	}

	// Walk from target up to root to check direct and inherited folder grants.
	chain := []Item{target}
	visited := map[string]struct{}{target.ID: {}}
	curr := target
	for curr.ParentID != "" && curr.ParentID != RootFolderID && len(chain) < 64 {
		if _, seen := visited[curr.ParentID]; seen {
			break
		}
		parent, found, err := s.store.GetItem(ctx, ownerSub, curr.ParentID)
		if err != nil {
			return Item{}, CollaboratorGrant{}, nil, err
		}
		if !found || parent.Status != StatusActive {
			// An ancestor folder was trashed or removed, revoking subtree access.
			return Item{}, CollaboratorGrant{}, nil, ErrNotFound
		}
		visited[parent.ID] = struct{}{}
		chain = append(chain, parent)
		curr = parent
	}

	var bestGrant CollaboratorGrant
	foundGrant := false
	highestGrantIdx := -1

	for i, node := range chain {
		grant, exists, err := s.store.GetCollaboratorGrant(ctx, ownerSub, node.ID, recipientEmail)
		if err != nil {
			return Item{}, CollaboratorGrant{}, nil, err
		}
		if !exists {
			continue
		}
		highestGrantIdx = i
		if !foundGrant || (bestGrant.Role != RoleEditor && grant.Role == RoleEditor) {
			bestGrant = grant
			foundGrant = true
		}
	}

	if !foundGrant {
		return Item{}, CollaboratorGrant{}, nil, ErrNotFound
	}

	// Scoped ancestry from the highest granted folder down to target (never leaking parents above the shared root).
	scoped := make([]Item, 0, highestGrantIdx+1)
	for i := highestGrantIdx; i >= 0; i-- {
		scoped = append(scoped, chain[i])
	}
	return target, bestGrant, scoped, nil
}

func (s *Service) ListSharedFolderItems(ctx context.Context, recipientEmail string, emailVerified bool, ownerSub, folderID string) (SharedFolderListResult, error) {
	folder, grant, scopedPath, err := s.resolveSharedAccess(ctx, recipientEmail, emailVerified, ownerSub, folderID)
	if err != nil {
		return SharedFolderListResult{}, err
	}
	if folder.Type != ItemTypeFolder {
		return SharedFolderListResult{}, fmt.Errorf("%w: shared item is not a folder", ErrInvalidInput)
	}

	children, err := s.store.ListChildrenByStatus(ctx, ownerSub, folder.ID, StatusActive)
	if err != nil {
		return SharedFolderListResult{}, err
	}
	for i := range children {
		if children[i].Type == ItemTypeFile && children[i].ThumbnailStatus == ThumbnailStatusReady && children[i].ThumbnailKey != "" {
			if signed, err := s.s3.PresignGetObject(children[i].ThumbnailKey, "inline", "image/jpeg", thumbnailPresignTTL); err == nil {
				children[i].ThumbnailURL = signed
			}
		}
	}

	breadcrumbs := make([]Breadcrumb, 0, len(scopedPath))
	for _, node := range scopedPath {
		breadcrumbs = append(breadcrumbs, Breadcrumb{ID: node.ID, Name: node.Name})
	}

	return SharedFolderListResult{
		Items:       children,
		Breadcrumbs: breadcrumbs,
		Folder:      folder,
		OwnerSub:    ownerSub,
		OwnerEmail:  grant.OwnerEmail,
		Role:        grant.Role,
	}, nil
}

func (s *Service) GetSharedDownloadURL(ctx context.Context, recipientEmail string, emailVerified bool, ownerSub, itemID, disposition string) (DownloadURLResult, error) {
	if _, _, _, err := s.resolveSharedAccess(ctx, recipientEmail, emailVerified, ownerSub, itemID); err != nil {
		return DownloadURLResult{}, err
	}
	return s.GetDownloadURL(ctx, ownerSub, itemID, disposition)
}

func (s *Service) UpdateSharedItem(ctx context.Context, recipientEmail string, emailVerified bool, ownerSub, itemID, newName string) (Item, error) {
	_, grant, _, err := s.resolveSharedAccess(ctx, recipientEmail, emailVerified, ownerSub, itemID)
	if err != nil {
		return Item{}, err
	}
	if grant.Role != RoleEditor {
		return Item{}, ErrForbidden
	}
	return s.UpdateItem(ctx, ownerSub, itemID, &newName, nil)
}

func (s *Service) deleteCollaboratorsForItemBestEffort(ctx context.Context, ownerSub, itemID string) {
	grants, err := s.store.ListCollaboratorsForItem(ctx, ownerSub, itemID)
	if err != nil {
		return
	}
	for _, g := range grants {
		_ = s.store.DeleteCollaboratorGrant(ctx, ownerSub, itemID, g.RecipientEmail)
	}
}

func (h *Handler) HandleListCollaborators(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}
	itemID := strings.TrimSpace(r.PathValue("id"))
	grants, err := h.service.ListItemCollaborators(r.Context(), user.Sub, itemID)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"collaborators": grants})
}

func (h *Handler) HandleGrantCollaborator(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}
	itemID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Email   string `json:"email"`
		Role    string `json:"role"`
		Notify  bool   `json:"notify"`
		Message string `json:"message"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	grant, notification, err := h.service.GrantCollaborator(
		r.Context(),
		user.Sub,
		user.Email,
		itemID,
		body.Email,
		body.Role,
		GrantCollaboratorOptions{
			Notify:  body.Notify,
			Message: body.Message,
		},
	)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]any{
		"collaborator": grant,
		"notification": notification,
	})
}

func (h *Handler) HandleRevokeCollaborator(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}
	itemID := strings.TrimSpace(r.PathValue("id"))
	email := strings.TrimSpace(r.PathValue("email"))
	if err := h.service.RevokeCollaborator(r.Context(), user.Sub, itemID, email); err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"revoked": true})
}

func (h *Handler) HandleListSharedWithMe(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}
	items, err := h.service.ListSharedWithMe(r.Context(), user.Email, user.EmailVerified)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
}

func (h *Handler) HandleListSharedFolderItems(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}
	ownerSub := strings.TrimSpace(r.PathValue("ownerSub"))
	folderID := strings.TrimSpace(r.PathValue("id"))
	res, err := h.service.ListSharedFolderItems(r.Context(), user.Email, user.EmailVerified, ownerSub, folderID)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) HandleSharedDownloadURL(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, false)
	if !ok {
		return
	}
	ownerSub := strings.TrimSpace(r.PathValue("ownerSub"))
	itemID := strings.TrimSpace(r.PathValue("id"))
	disposition := strings.TrimSpace(r.URL.Query().Get("disposition"))
	res, err := h.service.GetSharedDownloadURL(r.Context(), user.Email, user.EmailVerified, ownerSub, itemID, disposition)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (h *Handler) HandleUpdateSharedItem(w http.ResponseWriter, r *http.Request) {
	user, ok := h.requireReadyUser(w, r, true)
	if !ok {
		return
	}
	ownerSub := strings.TrimSpace(r.PathValue("ownerSub"))
	itemID := strings.TrimSpace(r.PathValue("id"))
	var body struct {
		Name string `json:"name"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	item, err := h.service.UpdateSharedItem(r.Context(), user.Email, user.EmailVerified, ownerSub, itemID, body.Name)
	if err != nil {
		h.writeDriveError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item})
}
