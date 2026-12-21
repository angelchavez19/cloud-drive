package drive

import (
	"context"
	"fmt"
	"strings"

	"cloud-drive/backend/internal/awsclient"
)

type Store struct {
	db *awsclient.DynamoDBClient
}

func NewStore(db *awsclient.DynamoDBClient) *Store {
	return &Store{db: db}
}

func userPK(userSub string) string {
	return "USER#" + userSub
}

func itemSK(itemID string) string {
	return "ITEM#" + itemID
}

func gsi1PK(userSub, parentID string) string {
	return "USER#" + userSub + "#PARENT#" + parentID
}

func gsi1SK(status, itemType, nameLower, itemID string) string {
	rank := "1_FILE"
	if itemType == ItemTypeFolder {
		rank = "0_FOLDER"
	}
	return status + "#" + rank + "#" + nameLower + "#" + itemID
}

func gsi2PK(userSub, status string) string {
	return "USER#" + userSub + "#STATE#" + status
}

func gsi2SK(updatedAt, itemID string) string {
	return updatedAt + "#" + itemID
}

func itemToAttrs(it Item) map[string]awsclient.AttrValue {
	nameLower := strings.ToLower(it.Name)
	attrs := map[string]awsclient.AttrValue{
		"PK":        awsclient.S(userPK(it.OwnerSub)),
		"SK":        awsclient.S(itemSK(it.ID)),
		"GSI1PK":    awsclient.S(gsi1PK(it.OwnerSub, it.ParentID)),
		"GSI1SK":    awsclient.S(gsi1SK(it.Status, it.Type, nameLower, it.ID)),
		"GSI2PK":    awsclient.S(gsi2PK(it.OwnerSub, it.Status)),
		"GSI2SK":    awsclient.S(gsi2SK(it.UpdatedAt, it.ID)),
		"itemId":    awsclient.S(it.ID),
		"ownerSub":  awsclient.S(it.OwnerSub),
		"parentId":  awsclient.S(it.ParentID),
		"type":      awsclient.S(it.Type),
		"name":      awsclient.S(it.Name),
		"nameLower": awsclient.S(nameLower),
		"size":      awsclient.N(it.Size),
		"status":    awsclient.S(it.Status),
		"createdAt": awsclient.S(it.CreatedAt),
		"updatedAt": awsclient.S(it.UpdatedAt),
	}
	if it.MimeType != "" {
		attrs["mimeType"] = awsclient.S(it.MimeType)
	}
	if it.S3Key != "" {
		attrs["s3Key"] = awsclient.S(it.S3Key)
	}
	if it.UploadID != "" {
		attrs["uploadId"] = awsclient.S(it.UploadID)
	}
	if it.ThumbnailKey != "" {
		attrs["thumbnailKey"] = awsclient.S(it.ThumbnailKey)
	}
	if it.ThumbnailStatus != "" {
		attrs["thumbnailStatus"] = awsclient.S(it.ThumbnailStatus)
	}
	if it.TrashedAt != "" {
		attrs["trashedAt"] = awsclient.S(it.TrashedAt)
	}
	return attrs
}

func attrsToItem(attrs map[string]awsclient.AttrValue) Item {
	return Item{
		ID:              awsclient.GetS(attrs, "itemId"),
		OwnerSub:        awsclient.GetS(attrs, "ownerSub"),
		ParentID:        awsclient.GetS(attrs, "parentId"),
		Type:            awsclient.GetS(attrs, "type"),
		Name:            awsclient.GetS(attrs, "name"),
		NameLower:       awsclient.GetS(attrs, "nameLower"),
		MimeType:        awsclient.GetS(attrs, "mimeType"),
		Size:            awsclient.GetN(attrs, "size"),
		Status:          awsclient.GetS(attrs, "status"),
		S3Key:           awsclient.GetS(attrs, "s3Key"),
		UploadID:        awsclient.GetS(attrs, "uploadId"),
		ThumbnailKey:    awsclient.GetS(attrs, "thumbnailKey"),
		ThumbnailStatus: awsclient.GetS(attrs, "thumbnailStatus"),
		CreatedAt:       awsclient.GetS(attrs, "createdAt"),
		UpdatedAt:       awsclient.GetS(attrs, "updatedAt"),
		TrashedAt:       awsclient.GetS(attrs, "trashedAt"),
	}
}

func (s *Store) PutItem(ctx context.Context, it Item) error {
	return s.db.PutItem(ctx, itemToAttrs(it), "")
}

func (s *Store) GetItem(ctx context.Context, userSub, itemID string) (Item, bool, error) {
	raw, ok, err := s.db.GetItem(ctx, map[string]awsclient.AttrValue{
		"PK": awsclient.S(userPK(userSub)),
		"SK": awsclient.S(itemSK(itemID)),
	})
	if err != nil || !ok {
		return Item{}, ok, err
	}
	return attrsToItem(raw), true, nil
}

func (s *Store) DeleteItem(ctx context.Context, userSub, itemID string) error {
	return s.db.DeleteItem(ctx, map[string]awsclient.AttrValue{
		"PK": awsclient.S(userPK(userSub)),
		"SK": awsclient.S(itemSK(itemID)),
	})
}

func (s *Store) ListChildrenByStatus(ctx context.Context, userSub, parentID, status string) ([]Item, error) {
	rows, err := s.db.Query(ctx, awsclient.QueryInput{
		IndexName:              "GSI1",
		KeyConditionExpression: "GSI1PK = :pk AND begins_with(GSI1SK, :prefix)",
		ExpressionAttributeValues: map[string]awsclient.AttrValue{
			":pk":     awsclient.S(gsi1PK(userSub, parentID)),
			":prefix": awsclient.S(status + "#"),
		},
	})
	if err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(rows))
	for _, row := range rows {
		items = append(items, attrsToItem(row))
	}
	return items, nil
}

func (s *Store) ListAllChildren(ctx context.Context, userSub, parentID string) ([]Item, error) {
	rows, err := s.db.Query(ctx, awsclient.QueryInput{
		IndexName:              "GSI1",
		KeyConditionExpression: "GSI1PK = :pk",
		ExpressionAttributeValues: map[string]awsclient.AttrValue{
			":pk": awsclient.S(gsi1PK(userSub, parentID)),
		},
	})
	if err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(rows))
	for _, row := range rows {
		items = append(items, attrsToItem(row))
	}
	return items, nil
}

func (s *Store) ListByState(ctx context.Context, userSub, status string, newestFirst bool, limit int) ([]Item, error) {
	forward := !newestFirst
	rows, err := s.db.Query(ctx, awsclient.QueryInput{
		IndexName:              "GSI2",
		KeyConditionExpression: "GSI2PK = :pk",
		ExpressionAttributeValues: map[string]awsclient.AttrValue{
			":pk": awsclient.S(gsi2PK(userSub, status)),
		},
		ScanIndexForward: &forward,
		Limit:            limit,
	})
	if err != nil {
		return nil, err
	}
	items := make([]Item, 0, len(rows))
	for _, row := range rows {
		items = append(items, attrsToItem(row))
	}
	return items, nil
}

func (s *Store) GetQuota(ctx context.Context, userSub string, limitBytes, maxUploadBytes int64) (Quota, error) {
	raw, ok, err := s.db.GetItem(ctx, map[string]awsclient.AttrValue{
		"PK": awsclient.S(userPK(userSub)),
		"SK": awsclient.S("QUOTA"),
	})
	if err != nil {
		return Quota{}, err
	}
	if !ok {
		return Quota{
			UsedBytes:      0,
			LimitBytes:     limitBytes,
			FileCount:      0,
			MaxUploadBytes: maxUploadBytes,
		}, nil
	}
	used := awsclient.GetN(raw, "usedBytes")
	if used < 0 {
		used = 0
	}
	files := awsclient.GetN(raw, "fileCount")
	if files < 0 {
		files = 0
	}
	return Quota{
		UsedBytes:      used,
		LimitBytes:     limitBytes,
		FileCount:      files,
		MaxUploadBytes: maxUploadBytes,
	}, nil
}

func (s *Store) AdjustQuota(ctx context.Context, userSub string, deltaBytes, deltaFiles int64) error {
	if deltaBytes == 0 && deltaFiles == 0 {
		return nil
	}
	current, err := s.GetQuota(ctx, userSub, 0, 0)
	if err != nil {
		return fmt.Errorf("reading current quota: %w", err)
	}
	nextBytes := current.UsedBytes + deltaBytes
	if nextBytes < 0 {
		nextBytes = 0
	}
	nextFiles := current.FileCount + deltaFiles
	if nextFiles < 0 {
		nextFiles = 0
	}

	return s.db.PutItem(ctx, map[string]awsclient.AttrValue{
		"PK":        awsclient.S(userPK(userSub)),
		"SK":        awsclient.S("QUOTA"),
		"usedBytes": awsclient.N(nextBytes),
		"fileCount": awsclient.N(nextFiles),
	}, "")
}

func sharePK(token string) string {
	return "SHARE#" + token
}

func itemSharesGSI1PK(ownerSub, itemID string) string {
	return "USER#" + ownerSub + "#SHARES#" + itemID
}

func (s *Store) PutShareLink(ctx context.Context, share ShareLink) error {
	attrs := map[string]awsclient.AttrValue{
		"PK":         awsclient.S(sharePK(share.Token)),
		"SK":         awsclient.S("META"),
		"GSI1PK":     awsclient.S(itemSharesGSI1PK(share.OwnerSub, share.ItemID)),
		"GSI1SK":     awsclient.S(share.CreatedAt + "#" + share.Token),
		"shareToken": awsclient.S(share.Token),
		"ownerSub":   awsclient.S(share.OwnerSub),
		"itemId":     awsclient.S(share.ItemID),
		"createdAt":  awsclient.S(share.CreatedAt),
	}
	if share.ExpiresAt != "" {
		attrs["expiresAt"] = awsclient.S(share.ExpiresAt)
	}
	return s.db.PutItem(ctx, attrs, "")
}

func (s *Store) GetShareLink(ctx context.Context, token string) (ShareLink, bool, error) {
	raw, ok, err := s.db.GetItem(ctx, map[string]awsclient.AttrValue{
		"PK": awsclient.S(sharePK(token)),
		"SK": awsclient.S("META"),
	})
	if err != nil || !ok {
		return ShareLink{}, ok, err
	}
	return attrsToShareLink(raw), true, nil
}

func (s *Store) ListShareLinksForItem(ctx context.Context, ownerSub, itemID string) ([]ShareLink, error) {
	rows, err := s.db.Query(ctx, awsclient.QueryInput{
		IndexName:              "GSI1",
		KeyConditionExpression: "GSI1PK = :pk",
		ExpressionAttributeValues: map[string]awsclient.AttrValue{
			":pk": awsclient.S(itemSharesGSI1PK(ownerSub, itemID)),
		},
	})
	if err != nil {
		return nil, err
	}
	links := make([]ShareLink, 0, len(rows))
	for _, row := range rows {
		links = append(links, attrsToShareLink(row))
	}
	return links, nil
}

func (s *Store) DeleteShareLink(ctx context.Context, token string) error {
	return s.db.DeleteItem(ctx, map[string]awsclient.AttrValue{
		"PK": awsclient.S(sharePK(token)),
		"SK": awsclient.S("META"),
	})
}

func attrsToShareLink(attrs map[string]awsclient.AttrValue) ShareLink {
	return ShareLink{
		Token:     awsclient.GetS(attrs, "shareToken"),
		OwnerSub:  awsclient.GetS(attrs, "ownerSub"),
		ItemID:    awsclient.GetS(attrs, "itemId"),
		CreatedAt: awsclient.GetS(attrs, "createdAt"),
		ExpiresAt: awsclient.GetS(attrs, "expiresAt"),
	}
}
