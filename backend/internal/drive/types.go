package drive

import (
	"errors"
	"path/filepath"
	"strings"
	"unicode"
)

const (
	RootFolderID = "root"

	ItemTypeFolder = "FOLDER"
	ItemTypeFile   = "FILE"

	StatusPending = "PENDING"
	StatusActive  = "ACTIVE"
	StatusTrashed = "TRASHED"

	ThumbnailStatusNone    = "NONE"
	ThumbnailStatusPending = "PENDING"
	ThumbnailStatusReady   = "READY"
	ThumbnailStatusFailed  = "FAILED"

	RoleViewer = "viewer"
	RoleEditor = "editor"
)

var (
	ErrNotFound              = errors.New("item not found")
	ErrConflict              = errors.New("an item with this name already exists")
	ErrInvalidInput          = errors.New("invalid input")
	ErrInvalidParent         = errors.New("destination folder not found")
	ErrCircularMove          = errors.New("cannot move a folder into itself or one of its subfolders")
	ErrFileTooLarge          = errors.New("file exceeds maximum allowed upload size")
	ErrQuotaExceeded         = errors.New("storage quota exceeded")
	ErrUploadNotFound        = errors.New("uploaded file was not found in storage")
	ErrNotAFile              = errors.New("item is not a file")
	ErrNotInTrash            = errors.New("item is not in trash")
	ErrStorageNotReady       = errors.New("drive storage is not configured")
	ErrShareNotFound         = errors.New("share link not found or expired")
	ErrSharePasswordRequired = errors.New("this shared link requires a password")
	ErrInvalidSharePassword  = errors.New("incorrect share password")
	ErrForbidden             = errors.New("you do not have permission to perform this action")
)

type Item struct {
	ID              string `json:"id"`
	ParentID        string `json:"parentId"`
	Type            string `json:"type"`
	Name            string `json:"name"`
	MimeType        string `json:"mimeType,omitempty"`
	Size            int64  `json:"size"`
	Status          string `json:"status"`
	ThumbnailStatus string `json:"thumbnailStatus,omitempty"`
	ThumbnailURL    string `json:"thumbnailUrl,omitempty"`
	CreatedAt       string `json:"createdAt"`
	UpdatedAt       string `json:"updatedAt"`
	TrashedAt       string `json:"trashedAt,omitempty"`

	// Internal fields not exposed directly in JSON responses
	OwnerSub     string `json:"-"`
	NameLower    string `json:"-"`
	S3Key        string `json:"-"`
	UploadID     string `json:"-"`
	ThumbnailKey string `json:"-"`
}

type Breadcrumb struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

type Quota struct {
	UsedBytes               int64 `json:"usedBytes"`
	LimitBytes              int64 `json:"limitBytes"`
	FileCount               int64 `json:"fileCount"`
	MaxUploadBytes          int64 `json:"maxUploadBytes"`
	MultipartThresholdBytes int64 `json:"multipartThresholdBytes"`
	MultipartPartSizeBytes  int64 `json:"multipartPartSizeBytes"`
}

type ListItemsResult struct {
	Items       []Item       `json:"items"`
	Breadcrumbs []Breadcrumb `json:"breadcrumbs"`
	ParentID    string       `json:"parentId"`
	View        string       `json:"view"`
}

type UploadInitResult struct {
	Item      Item              `json:"item"`
	UploadURL string            `json:"uploadUrl"`
	Method    string            `json:"method"`
	Headers   map[string]string `json:"headers"`
	ExpiresIn int               `json:"expiresIn"`
}

type MultipartInitResult struct {
	Item       Item  `json:"item"`
	PartSize   int64 `json:"partSize"`
	TotalParts int   `json:"totalParts"`
}

type MultipartPartRequest struct {
	PartNumber int   `json:"partNumber"`
	Size       int64 `json:"size"`
}

type MultipartPartURL struct {
	PartNumber int    `json:"partNumber"`
	UploadURL  string `json:"uploadUrl"`
	ExpiresIn  int    `json:"expiresIn"`
}

type DownloadURLResult struct {
	URL       string `json:"url"`
	ExpiresIn int    `json:"expiresIn"`
	Item      Item   `json:"item"`
}

type ShareLink struct {
	Token       string `json:"token"`
	ItemID      string `json:"itemId"`
	URL         string `json:"url"`
	HasPassword bool   `json:"hasPassword"`
	CreatedAt   string `json:"createdAt"`
	ExpiresAt   string `json:"expiresAt,omitempty"`

	OwnerSub     string `json:"-"`
	PasswordHash string `json:"-"`
}

type PublicShareFile struct {
	Token       string `json:"token"`
	Name        string `json:"name"`
	MimeType    string `json:"mimeType,omitempty"`
	Size        int64  `json:"size"`
	HasPassword bool   `json:"hasPassword"`
	UpdatedAt   string `json:"updatedAt"`
	ExpiresAt   string `json:"expiresAt,omitempty"`
}

type PublicDownloadResult struct {
	URL       string          `json:"url"`
	ExpiresIn int             `json:"expiresIn"`
	File      PublicShareFile `json:"file"`
}

type CollaboratorGrant struct {
	OwnerSub       string `json:"ownerSub"`
	OwnerEmail     string `json:"ownerEmail"`
	ItemID         string `json:"itemId"`
	RecipientEmail string `json:"email"`
	Role           string `json:"role"`
	CreatedAt      string `json:"createdAt"`
	UpdatedAt      string `json:"updatedAt"`
}

type GrantCollaboratorOptions struct {
	Notify  bool
	Message string
}

type ShareNotificationResult struct {
	Requested bool   `json:"requested"`
	Status    string `json:"status"` // "not_requested", "queued", "sent", "simulated", or "failed"
	Provider  string `json:"provider,omitempty"`
	ShareURL  string `json:"shareUrl,omitempty"`
	Detail    string `json:"detail,omitempty"`
}

type SharedWithMeItem struct {
	OwnerSub   string `json:"ownerSub"`
	OwnerEmail string `json:"ownerEmail"`
	Role       string `json:"role"`
	SharedAt   string `json:"sharedAt"`
	Item       Item   `json:"item"`
}

type SharedFolderListResult struct {
	Items       []Item       `json:"items"`
	Breadcrumbs []Breadcrumb `json:"breadcrumbs"`
	Folder      Item         `json:"folder"`
	OwnerSub    string       `json:"ownerSub"`
	OwnerEmail  string       `json:"ownerEmail"`
	Role        string       `json:"role"`
}

type FileVersion struct {
	VersionID    string `json:"versionId"`
	Size         int64  `json:"size"`
	ETag         string `json:"etag,omitempty"`
	LastModified string `json:"lastModified"`
	IsLatest     bool   `json:"isLatest"`
}

func validateItemName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if name == "" {
		return "", errors.New("name is required")
	}
	if len(name) > 255 {
		return "", errors.New("name must be 255 characters or fewer")
	}
	if name == "." || name == ".." {
		return "", errors.New("invalid name")
	}
	if strings.ContainsAny(name, `/\`) {
		return "", errors.New("name cannot contain '/' or '\\'")
	}
	for _, r := range name {
		if unicode.IsControl(r) {
			return "", errors.New("name contains invalid control characters")
		}
	}
	return name, nil
}

func sanitizeS3Filename(name string) string {
	var b strings.Builder
	b.Grow(len(name))
	for _, r := range name {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		case r == ' ':
			b.WriteByte('_')
		}
	}
	out := strings.Trim(b.String(), "._")
	if out == "" {
		return "file"
	}
	if len(out) > 120 {
		ext := filepath.Ext(out)
		if len(ext) > 16 {
			ext = ""
		}
		out = out[:120-len(ext)] + ext
	}
	return out
}

func sanitizeDispositionFilename(name string) string {
	cleaned := strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r == '\r' || r == '\n' || unicode.IsControl(r) {
			return '_'
		}
		return r
	}, name)
	cleaned = strings.TrimSpace(cleaned)
	if cleaned == "" {
		return "download"
	}
	return cleaned
}

func normalizeMimeType(raw string) string {
	mt := strings.TrimSpace(raw)
	if mt == "" {
		return "application/octet-stream"
	}
	if idx := strings.IndexByte(mt, ';'); idx >= 0 {
		mt = strings.TrimSpace(mt[:idx])
	}
	if mt == "" || len(mt) > 128 {
		return "application/octet-stream"
	}
	return mt
}
