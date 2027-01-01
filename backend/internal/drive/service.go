package drive

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/config"
	"cloud-drive/backend/internal/notify"
)

const (
	presignTTL          = 5 * time.Minute
	thumbnailPresignTTL = 15 * time.Minute
)

type Service struct {
	cfg               config.Config
	store             *Store
	s3                *awsclient.S3Client
	nowFunc           func() time.Time
	thumbnailEligible func(mimeType, fileName string) bool
	shareMailer       notify.ShareMailer
}

func NewService(cfg config.Config, store *Store, s3 *awsclient.S3Client) *Service {
	return &Service{
		cfg:     cfg,
		store:   store,
		s3:      s3,
		nowFunc: time.Now,
	}
}

func (s *Service) SetThumbnailEligibility(fn func(mimeType, fileName string) bool) {
	s.thumbnailEligible = fn
}

func (s *Service) SetShareMailer(mailer notify.ShareMailer) {
	s.shareMailer = mailer
}

func (s *Service) initialThumbnailStatus(mimeType, fileName string, size int64) string {
	if s.thumbnailEligible == nil || size <= 0 {
		return ThumbnailStatusNone
	}
	if s.cfg.ThumbnailMaxSourceBytes > 0 && size > s.cfg.ThumbnailMaxSourceBytes {
		return ThumbnailStatusNone
	}
	if s.thumbnailEligible(mimeType, fileName) {
		return ThumbnailStatusPending
	}
	return ThumbnailStatusNone
}

func (s *Service) attachThumbnailURLs(items []Item) {
	for i := range items {
		if items[i].Type != ItemTypeFile || items[i].Status != StatusActive {
			continue
		}
		if items[i].ThumbnailStatus == ThumbnailStatusReady && items[i].ThumbnailKey != "" {
			if signed, err := s.s3.PresignGetObject(items[i].ThumbnailKey, "inline", "image/jpeg", thumbnailPresignTTL); err == nil {
				items[i].ThumbnailURL = signed
			}
		}
	}
}

func (s *Service) Ready() bool {
	return len(s.cfg.MissingStorageVars()) == 0 && s.cfg.HasAWSAdminCredentials()
}

func (s *Service) GetQuota(ctx context.Context, userSub string) (Quota, error) {
	q, err := s.store.GetQuota(ctx, userSub, s.cfg.DefaultQuotaBytes, s.cfg.MaxUploadBytes)
	if err != nil {
		return Quota{}, err
	}
	q.MultipartThresholdBytes = s.cfg.MultipartThresholdBytes
	q.MultipartPartSizeBytes = s.cfg.MultipartPartSizeBytes
	return q, nil
}

func (s *Service) ListItems(ctx context.Context, userSub, view, parentID, searchQuery string) (ListItemsResult, error) {
	if view == "" {
		view = "drive"
	}
	if parentID == "" {
		parentID = RootFolderID
	}

	q := strings.ToLower(strings.TrimSpace(searchQuery))
	if q != "" {
		allActive, err := s.store.ListByState(ctx, userSub, StatusActive, true, 500)
		if err != nil {
			return ListItemsResult{}, err
		}
		matched := make([]Item, 0)
		for _, it := range allActive {
			if strings.Contains(strings.ToLower(it.Name), q) {
				matched = append(matched, it)
			}
		}
		sortItemsFoldersFirst(matched)
		s.attachThumbnailURLs(matched)
		return ListItemsResult{
			Items:       matched,
			Breadcrumbs: []Breadcrumb{{ID: RootFolderID, Name: "My Drive"}},
			ParentID:    RootFolderID,
			View:        "search",
		}, nil
	}

	switch view {
	case "recent":
		allActive, err := s.store.ListByState(ctx, userSub, StatusActive, true, 100)
		if err != nil {
			return ListItemsResult{}, err
		}
		files := make([]Item, 0, len(allActive))
		for _, it := range allActive {
			if it.Type == ItemTypeFile {
				files = append(files, it)
			}
		}
		s.attachThumbnailURLs(files)
		return ListItemsResult{
			Items:       files,
			Breadcrumbs: []Breadcrumb{{ID: RootFolderID, Name: "Recent"}},
			ParentID:    RootFolderID,
			View:        "recent",
		}, nil

	case "trash":
		allTrashed, err := s.store.ListByState(ctx, userSub, StatusTrashed, true, 500)
		if err != nil {
			return ListItemsResult{}, err
		}
		trashedIDs := make(map[string]struct{}, len(allTrashed))
		for _, it := range allTrashed {
			trashedIDs[it.ID] = struct{}{}
		}
		topLevel := make([]Item, 0, len(allTrashed))
		for _, it := range allTrashed {
			// Show top-level trashed items so children of a trashed folder do not clutter Trash.
			if _, parentAlsoTrashed := trashedIDs[it.ParentID]; !parentAlsoTrashed {
				topLevel = append(topLevel, it)
			}
		}
		return ListItemsResult{
			Items:       topLevel,
			Breadcrumbs: []Breadcrumb{{ID: RootFolderID, Name: "Trash"}},
			ParentID:    RootFolderID,
			View:        "trash",
		}, nil

	default:
		breadcrumbs, err := s.buildBreadcrumbs(ctx, userSub, parentID)
		if err != nil {
			return ListItemsResult{}, err
		}
		items, err := s.store.ListChildrenByStatus(ctx, userSub, parentID, StatusActive)
		if err != nil {
			return ListItemsResult{}, err
		}
		sortItemsFoldersFirst(items)
		s.attachThumbnailURLs(items)
		return ListItemsResult{
			Items:       items,
			Breadcrumbs: breadcrumbs,
			ParentID:    parentID,
			View:        "drive",
		}, nil
	}
}

func (s *Service) ListAllFolders(ctx context.Context, userSub string) ([]Item, error) {
	allActive, err := s.store.ListByState(ctx, userSub, StatusActive, false, 500)
	if err != nil {
		return nil, err
	}
	folders := make([]Item, 0)
	for _, it := range allActive {
		if it.Type == ItemTypeFolder {
			folders = append(folders, it)
		}
	}
	sort.Slice(folders, func(i, j int) bool {
		return strings.ToLower(folders[i].Name) < strings.ToLower(folders[j].Name)
	})
	return folders, nil
}

func (s *Service) CreateFolder(ctx context.Context, userSub, parentID, rawName string) (Item, error) {
	if parentID == "" {
		parentID = RootFolderID
	}
	name, err := validateItemName(rawName)
	if err != nil {
		return Item{}, fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
	}

	if err := s.ensureActiveFolder(ctx, userSub, parentID); err != nil {
		return Item{}, err
	}

	if exists, err := s.siblingNameExists(ctx, userSub, parentID, name, ""); err != nil {
		return Item{}, err
	} else if exists {
		return Item{}, ErrConflict
	}

	id, err := generateID()
	if err != nil {
		return Item{}, err
	}
	now := s.nowFunc().UTC().Format(time.RFC3339Nano)
	folder := Item{
		ID:        id,
		OwnerSub:  userSub,
		ParentID:  parentID,
		Type:      ItemTypeFolder,
		Name:      name,
		NameLower: strings.ToLower(name),
		Status:    StatusActive,
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.PutItem(ctx, folder); err != nil {
		return Item{}, err
	}
	return folder, nil
}

func (s *Service) InitFileUpload(ctx context.Context, userSub, parentID, rawName, rawMime string, size int64) (UploadInitResult, error) {
	if parentID == "" {
		parentID = RootFolderID
	}
	name, err := validateItemName(rawName)
	if err != nil {
		return UploadInitResult{}, fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
	}
	if size < 0 {
		return UploadInitResult{}, fmt.Errorf("%w: file size must be non-negative", ErrInvalidInput)
	}
	if size > s.cfg.MaxUploadBytes {
		return UploadInitResult{}, ErrFileTooLarge
	}

	if err := s.ensureActiveFolder(ctx, userSub, parentID); err != nil {
		return UploadInitResult{}, err
	}

	quota, err := s.GetQuota(ctx, userSub)
	if err != nil {
		return UploadInitResult{}, err
	}
	if quota.UsedBytes+size > quota.LimitBytes {
		return UploadInitResult{}, ErrQuotaExceeded
	}

	// Auto-deduplicate filename on upload so drag-and-drop never stalls on name collisions.
	finalName, err := s.deduplicateName(ctx, userSub, parentID, name)
	if err != nil {
		return UploadInitResult{}, err
	}

	id, err := generateID()
	if err != nil {
		return UploadInitResult{}, err
	}
	mimeType := normalizeMimeType(rawMime)
	s3Key := fmt.Sprintf("users/%s/%s/%s", userSub, id, sanitizeS3Filename(finalName))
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
		CreatedAt: now,
		UpdatedAt: now,
	}
	if err := s.store.PutItem(ctx, item); err != nil {
		return UploadInitResult{}, err
	}

	uploadURL, err := s.s3.PresignPutObject(s3Key, mimeType, size, presignTTL)
	if err != nil {
		_ = s.store.DeleteItem(ctx, userSub, id)
		return UploadInitResult{}, err
	}

	return UploadInitResult{
		Item:      item,
		UploadURL: uploadURL,
		Method:    "PUT",
		Headers: map[string]string{
			"Content-Type": mimeType,
		},
		ExpiresIn: int(presignTTL.Seconds()),
	}, nil
}

func (s *Service) CompleteFileUpload(ctx context.Context, userSub, itemID string) (Item, error) {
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
	if item.Status != StatusPending {
		return Item{}, ErrInvalidInput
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

func (s *Service) GetDownloadURL(ctx context.Context, userSub, itemID, disposition string) (DownloadURLResult, error) {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return DownloadURLResult{}, err
	}
	if !ok || item.Status != StatusActive {
		return DownloadURLResult{}, ErrNotFound
	}
	if item.Type != ItemTypeFile {
		return DownloadURLResult{}, ErrNotAFile
	}

	mode := "attachment"
	if strings.EqualFold(strings.TrimSpace(disposition), "inline") {
		mode = "inline"
	}
	safeName := sanitizeDispositionFilename(item.Name)
	contentDisp := fmt.Sprintf(`%s; filename="%s"`, mode, safeName)

	presigned, err := s.s3.PresignGetObject(item.S3Key, contentDisp, item.MimeType, presignTTL)
	if err != nil {
		return DownloadURLResult{}, err
	}

	return DownloadURLResult{
		URL:       presigned,
		ExpiresIn: int(presignTTL.Seconds()),
		Item:      item,
	}, nil
}

func (s *Service) UpdateItem(ctx context.Context, userSub, itemID string, newName *string, newParentID *string) (Item, error) {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return Item{}, err
	}
	if !ok || item.Status != StatusActive {
		return Item{}, ErrNotFound
	}

	targetName := item.Name
	if newName != nil {
		validated, err := validateItemName(*newName)
		if err != nil {
			return Item{}, fmt.Errorf("%w: %s", ErrInvalidInput, err.Error())
		}
		targetName = validated
	}

	targetParent := item.ParentID
	if newParentID != nil {
		p := strings.TrimSpace(*newParentID)
		if p == "" {
			p = RootFolderID
		}
		targetParent = p
	}

	if targetParent != item.ParentID {
		if err := s.ensureActiveFolder(ctx, userSub, targetParent); err != nil {
			return Item{}, err
		}
		if item.Type == ItemTypeFolder {
			if targetParent == item.ID {
				return Item{}, ErrCircularMove
			}
			isDescendant, err := s.isFolderAncestor(ctx, userSub, item.ID, targetParent)
			if err != nil {
				return Item{}, err
			}
			if isDescendant {
				return Item{}, ErrCircularMove
			}
		}
	}

	if targetName != item.Name || targetParent != item.ParentID {
		exists, err := s.siblingNameExists(ctx, userSub, targetParent, targetName, item.ID)
		if err != nil {
			return Item{}, err
		}
		if exists {
			return Item{}, ErrConflict
		}
	}

	item.Name = targetName
	item.NameLower = strings.ToLower(targetName)
	item.ParentID = targetParent
	item.UpdatedAt = s.nowFunc().UTC().Format(time.RFC3339Nano)

	if err := s.store.PutItem(ctx, item); err != nil {
		return Item{}, err
	}
	return item, nil
}

func (s *Service) TrashItem(ctx context.Context, userSub, itemID string) error {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return err
	}
	if !ok || item.Status != StatusActive {
		return ErrNotFound
	}

	now := s.nowFunc().UTC().Format(time.RFC3339Nano)
	subtree, err := s.collectSubtree(ctx, userSub, item, StatusActive)
	if err != nil {
		return err
	}
	for _, node := range subtree {
		node.Status = StatusTrashed
		node.TrashedAt = now
		node.UpdatedAt = now
		if err := s.store.PutItem(ctx, node); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) RestoreItem(ctx context.Context, userSub, itemID string) (Item, error) {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return Item{}, err
	}
	if !ok {
		return Item{}, ErrNotFound
	}
	if item.Status != StatusTrashed {
		return Item{}, ErrNotInTrash
	}

	// If the original parent folder is missing or still in Trash, restore to root.
	if item.ParentID != RootFolderID {
		if err := s.ensureActiveFolder(ctx, userSub, item.ParentID); err != nil {
			item.ParentID = RootFolderID
		}
	}

	restoredName, err := s.deduplicateName(ctx, userSub, item.ParentID, item.Name)
	if err != nil {
		return Item{}, err
	}

	now := s.nowFunc().UTC().Format(time.RFC3339Nano)
	subtree, err := s.collectSubtree(ctx, userSub, item, StatusTrashed)
	if err != nil {
		return Item{}, err
	}

	for i, node := range subtree {
		if i == 0 {
			node.ParentID = item.ParentID
			node.Name = restoredName
			node.NameLower = strings.ToLower(restoredName)
		}
		node.Status = StatusActive
		node.TrashedAt = ""
		node.UpdatedAt = now
		if err := s.store.PutItem(ctx, node); err != nil {
			return Item{}, err
		}
		if i == 0 {
			item = node
		}
	}
	return item, nil
}

func (s *Service) DeleteItemPermanently(ctx context.Context, userSub, itemID string) error {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrNotFound
	}

	subtree, err := s.collectAllSubtree(ctx, userSub, item)
	if err != nil {
		return err
	}

	var freedBytes int64
	var deletedFiles int64
	for _, node := range subtree {
		if node.Type == ItemTypeFile && node.S3Key != "" {
			if err := s.s3.DeleteAllObjectVersions(ctx, node.S3Key); err != nil {
				return err
			}
			if node.ThumbnailKey != "" {
				_ = s.s3.DeleteAllObjectVersions(ctx, node.ThumbnailKey)
			}
			s.deleteSharesForItemBestEffort(ctx, userSub, node.ID)
			s.deleteCollaboratorsForItemBestEffort(ctx, userSub, node.ID)
			if node.Status != StatusPending {
				freedBytes += node.Size
				deletedFiles++
			}
		} else if node.Type == ItemTypeFolder {
			s.deleteCollaboratorsForItemBestEffort(ctx, userSub, node.ID)
		}
		if err := s.store.DeleteItem(ctx, userSub, node.ID); err != nil {
			return err
		}
	}

	if freedBytes > 0 || deletedFiles > 0 {
		if err := s.store.ReleaseQuota(ctx, userSub, freedBytes, deletedFiles); err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) EmptyTrash(ctx context.Context, userSub string) (int, error) {
	trashed, err := s.store.ListByState(ctx, userSub, StatusTrashed, false, 1000)
	if err != nil {
		return 0, err
	}
	var freedBytes int64
	var deletedFiles int64
	for _, node := range trashed {
		if node.Type == ItemTypeFile && node.S3Key != "" {
			if err := s.s3.DeleteAllObjectVersions(ctx, node.S3Key); err != nil {
				return 0, err
			}
			if node.ThumbnailKey != "" {
				_ = s.s3.DeleteAllObjectVersions(ctx, node.ThumbnailKey)
			}
			s.deleteSharesForItemBestEffort(ctx, userSub, node.ID)
			s.deleteCollaboratorsForItemBestEffort(ctx, userSub, node.ID)
			freedBytes += node.Size
			deletedFiles++
		} else if node.Type == ItemTypeFolder {
			s.deleteCollaboratorsForItemBestEffort(ctx, userSub, node.ID)
		}
		if err := s.store.DeleteItem(ctx, userSub, node.ID); err != nil {
			return 0, err
		}
	}
	if freedBytes > 0 || deletedFiles > 0 {
		if err := s.store.ReleaseQuota(ctx, userSub, freedBytes, deletedFiles); err != nil {
			return 0, err
		}
	}
	return len(trashed), nil
}

func (s *Service) ensureActiveFolder(ctx context.Context, userSub, folderID string) error {
	if folderID == RootFolderID {
		return nil
	}
	folder, ok, err := s.store.GetItem(ctx, userSub, folderID)
	if err != nil {
		return err
	}
	if !ok || folder.Type != ItemTypeFolder || folder.Status != StatusActive {
		return ErrInvalidParent
	}
	return nil
}

func (s *Service) isFolderAncestor(ctx context.Context, userSub, potentialAncestorID, startFolderID string) (bool, error) {
	curr := startFolderID
	visited := make(map[string]struct{})
	for depth := 0; depth < 32 && curr != "" && curr != RootFolderID; depth++ {
		if curr == potentialAncestorID {
			return true, nil
		}
		if _, seen := visited[curr]; seen {
			break
		}
		visited[curr] = struct{}{}
		item, ok, err := s.store.GetItem(ctx, userSub, curr)
		if err != nil {
			return false, err
		}
		if !ok {
			break
		}
		curr = item.ParentID
	}
	return false, nil
}

func (s *Service) buildBreadcrumbs(ctx context.Context, userSub, parentID string) ([]Breadcrumb, error) {
	if parentID == "" || parentID == RootFolderID {
		return []Breadcrumb{{ID: RootFolderID, Name: "My Drive"}}, nil
	}

	var chain []Breadcrumb
	curr := parentID
	visited := make(map[string]struct{})
	for depth := 0; depth < 32 && curr != "" && curr != RootFolderID; depth++ {
		if _, seen := visited[curr]; seen {
			break
		}
		visited[curr] = struct{}{}
		folder, ok, err := s.store.GetItem(ctx, userSub, curr)
		if err != nil {
			return nil, err
		}
		if !ok || folder.Type != ItemTypeFolder || folder.Status != StatusActive {
			return nil, ErrNotFound
		}
		chain = append(chain, Breadcrumb{ID: folder.ID, Name: folder.Name})
		curr = folder.ParentID
	}

	// Reverse so root comes first
	crumbs := make([]Breadcrumb, 0, len(chain)+1)
	crumbs = append(crumbs, Breadcrumb{ID: RootFolderID, Name: "My Drive"})
	for i := len(chain) - 1; i >= 0; i-- {
		crumbs = append(crumbs, chain[i])
	}
	return crumbs, nil
}

func (s *Service) siblingNameExists(ctx context.Context, userSub, parentID, name, excludeID string) (bool, error) {
	children, err := s.store.ListChildrenByStatus(ctx, userSub, parentID, StatusActive)
	if err != nil {
		return false, err
	}
	lower := strings.ToLower(name)
	for _, child := range children {
		if child.ID != excludeID && strings.ToLower(child.Name) == lower {
			return true, nil
		}
	}
	return false, nil
}

func (s *Service) deduplicateName(ctx context.Context, userSub, parentID, name string) (string, error) {
	children, err := s.store.ListChildrenByStatus(ctx, userSub, parentID, StatusActive)
	if err != nil {
		return "", err
	}
	existing := make(map[string]struct{}, len(children))
	for _, child := range children {
		existing[strings.ToLower(child.Name)] = struct{}{}
	}
	if _, taken := existing[strings.ToLower(name)]; !taken {
		return name, nil
	}

	ext := filepath.Ext(name)
	base := strings.TrimSuffix(name, ext)
	if base == "" {
		base = name
		ext = ""
	}
	for i := 1; i <= 1000; i++ {
		candidate := fmt.Sprintf("%s (%d)%s", base, i, ext)
		if _, taken := existing[strings.ToLower(candidate)]; !taken {
			return candidate, nil
		}
	}
	return name, ErrConflict
}

func (s *Service) collectSubtree(ctx context.Context, userSub string, root Item, status string) ([]Item, error) {
	result := []Item{root}
	if root.Type != ItemTypeFolder {
		return result, nil
	}
	queue := []string{root.ID}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		children, err := s.store.ListChildrenByStatus(ctx, userSub, curr, status)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			result = append(result, child)
			if child.Type == ItemTypeFolder {
				queue = append(queue, child.ID)
			}
		}
	}
	return result, nil
}

func (s *Service) collectAllSubtree(ctx context.Context, userSub string, root Item) ([]Item, error) {
	result := []Item{root}
	if root.Type != ItemTypeFolder {
		return result, nil
	}
	queue := []string{root.ID}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		children, err := s.store.ListAllChildren(ctx, userSub, curr)
		if err != nil {
			return nil, err
		}
		for _, child := range children {
			result = append(result, child)
			if child.Type == ItemTypeFolder {
				queue = append(queue, child.ID)
			}
		}
	}
	return result, nil
}

func sortItemsFoldersFirst(items []Item) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].Type != items[j].Type {
			return items[i].Type == ItemTypeFolder
		}
		li := strings.ToLower(items[i].Name)
		lj := strings.ToLower(items[j].Name)
		if li != lj {
			return li < lj
		}
		return items[i].ID < items[j].ID
	})
}

func generateID() (string, error) {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return hex.EncodeToString(buf), nil
}

func generateShareToken() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func (s *Service) shareURL(token string) string {
	return strings.TrimRight(s.cfg.FrontendURL, "/") + "/share/" + token
}

func (s *Service) isShareExpired(share ShareLink) bool {
	if share.ExpiresAt == "" {
		return false
	}
	exp, err := time.Parse(time.RFC3339, share.ExpiresAt)
	if err != nil {
		return false
	}
	return s.nowFunc().UTC().After(exp)
}

func (s *Service) CreateShareLink(ctx context.Context, userSub, itemID string, expiresInHours int, password string) (ShareLink, error) {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return ShareLink{}, err
	}
	if !ok || item.Status != StatusActive {
		return ShareLink{}, ErrNotFound
	}
	if item.Type != ItemTypeFile {
		return ShareLink{}, ErrNotAFile
	}
	if expiresInHours < 0 || expiresInHours > 24*365 {
		return ShareLink{}, fmt.Errorf("%w: expiresInHours must be between 0 and 8760", ErrInvalidInput)
	}

	var pwHash string
	if password != "" {
		if len(password) < 4 || len(password) > 128 {
			return ShareLink{}, fmt.Errorf("%w: share password must be between 4 and 128 characters", ErrInvalidInput)
		}
		pwHash, err = hashSharePassword(password)
		if err != nil {
			return ShareLink{}, err
		}
	}

	token, err := generateShareToken()
	if err != nil {
		return ShareLink{}, err
	}

	now := s.nowFunc().UTC()
	share := ShareLink{
		Token:        token,
		OwnerSub:     userSub,
		ItemID:       item.ID,
		URL:          s.shareURL(token),
		HasPassword:  pwHash != "",
		PasswordHash: pwHash,
		CreatedAt:    now.Format(time.RFC3339),
	}
	if expiresInHours > 0 {
		share.ExpiresAt = now.Add(time.Duration(expiresInHours) * time.Hour).Format(time.RFC3339)
	}

	if err := s.store.PutShareLink(ctx, share); err != nil {
		return ShareLink{}, err
	}
	return share, nil
}

func (s *Service) ListItemShares(ctx context.Context, userSub, itemID string) ([]ShareLink, error) {
	item, ok, err := s.store.GetItem(ctx, userSub, itemID)
	if err != nil {
		return nil, err
	}
	if !ok || item.Status != StatusActive {
		return nil, ErrNotFound
	}

	all, err := s.store.ListShareLinksForItem(ctx, userSub, itemID)
	if err != nil {
		return nil, err
	}

	active := make([]ShareLink, 0, len(all))
	for _, link := range all {
		if s.isShareExpired(link) {
			_ = s.store.DeleteShareLink(ctx, link.Token)
			continue
		}
		link.URL = s.shareURL(link.Token)
		active = append(active, link)
	}
	return active, nil
}

func (s *Service) RevokeShareLink(ctx context.Context, userSub, token string) error {
	share, ok, err := s.store.GetShareLink(ctx, token)
	if err != nil {
		return err
	}
	if !ok || share.OwnerSub != userSub {
		return ErrShareNotFound
	}
	return s.store.DeleteShareLink(ctx, token)
}

func (s *Service) GetPublicShare(ctx context.Context, token string) (PublicShareFile, error) {
	share, item, err := s.resolveActiveShare(ctx, token)
	if err != nil {
		return PublicShareFile{}, err
	}
	return PublicShareFile{
		Token:       share.Token,
		Name:        item.Name,
		MimeType:    item.MimeType,
		Size:        item.Size,
		HasPassword: share.HasPassword,
		UpdatedAt:   item.UpdatedAt,
		ExpiresAt:   share.ExpiresAt,
	}, nil
}

func (s *Service) GetPublicShareDownloadURL(ctx context.Context, token, disposition, password string) (PublicDownloadResult, error) {
	share, item, err := s.resolveActiveShare(ctx, token)
	if err != nil {
		return PublicDownloadResult{}, err
	}
	if share.PasswordHash != "" {
		if password == "" {
			return PublicDownloadResult{}, ErrSharePasswordRequired
		}
		if !verifySharePassword(password, share.PasswordHash) {
			return PublicDownloadResult{}, ErrInvalidSharePassword
		}
	}

	mode := "attachment"
	if strings.EqualFold(strings.TrimSpace(disposition), "inline") {
		mode = "inline"
	}
	safeName := sanitizeDispositionFilename(item.Name)
	contentDisp := fmt.Sprintf(`%s; filename="%s"`, mode, safeName)

	presigned, err := s.s3.PresignGetObject(item.S3Key, contentDisp, item.MimeType, presignTTL)
	if err != nil {
		return PublicDownloadResult{}, err
	}

	return PublicDownloadResult{
		URL:       presigned,
		ExpiresIn: int(presignTTL.Seconds()),
		File: PublicShareFile{
			Token:       share.Token,
			Name:        item.Name,
			MimeType:    item.MimeType,
			Size:        item.Size,
			HasPassword: share.HasPassword,
			UpdatedAt:   item.UpdatedAt,
			ExpiresAt:   share.ExpiresAt,
		},
	}, nil
}

func (s *Service) resolveActiveShare(ctx context.Context, token string) (ShareLink, Item, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return ShareLink{}, Item{}, ErrShareNotFound
	}
	share, ok, err := s.store.GetShareLink(ctx, token)
	if err != nil {
		return ShareLink{}, Item{}, err
	}
	if !ok || s.isShareExpired(share) {
		return ShareLink{}, Item{}, ErrShareNotFound
	}

	item, ok, err := s.store.GetItem(ctx, share.OwnerSub, share.ItemID)
	if err != nil {
		return ShareLink{}, Item{}, err
	}
	if !ok || item.Type != ItemTypeFile || item.Status != StatusActive {
		return ShareLink{}, Item{}, ErrShareNotFound
	}
	return share, item, nil
}

func (s *Service) deleteSharesForItemBestEffort(ctx context.Context, userSub, itemID string) {
	links, err := s.store.ListShareLinksForItem(ctx, userSub, itemID)
	if err != nil {
		return
	}
	for _, link := range links {
		_ = s.store.DeleteShareLink(ctx, link.Token)
	}
}
