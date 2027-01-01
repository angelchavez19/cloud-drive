package drive

import (
	"context"
	"errors"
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

// ActivateUpload atomically updates an active file's size/metadata without
// clobbering thumbnail fields that the async SQS thumbnail worker may have written.
func (s *Store) ActivateUpload(ctx context.Context, it Item, defaultThumbStatus string) error {
	return s.activateUpload(ctx, it, defaultThumbStatus, false)
}

// ActivatePendingUpload atomically transitions a PENDING file upload to ACTIVE,
// guaranteeing that concurrent completion requests for the same item only
// activate and bill storage quota once.
func (s *Store) ActivatePendingUpload(ctx context.Context, it Item, defaultThumbStatus string) error {
	return s.activateUpload(ctx, it, defaultThumbStatus, true)
}

func (s *Store) activateUpload(ctx context.Context, it Item, defaultThumbStatus string, requirePending bool) error {
	nameLower := strings.ToLower(it.Name)
	expr := "SET #status = :status, #size = :size, updatedAt = :updatedAt, GSI1PK = :gsi1pk, GSI1SK = :gsi1sk, GSI2PK = :gsi2pk, GSI2SK = :gsi2sk"
	vals := map[string]awsclient.AttrValue{
		":status":    awsclient.S(it.Status),
		":size":      awsclient.N(it.Size),
		":updatedAt": awsclient.S(it.UpdatedAt),
		":gsi1pk":    awsclient.S(gsi1PK(it.OwnerSub, it.ParentID)),
		":gsi1sk":    awsclient.S(gsi1SK(it.Status, it.Type, nameLower, it.ID)),
		":gsi2pk":    awsclient.S(gsi2PK(it.OwnerSub, it.Status)),
		":gsi2sk":    awsclient.S(gsi2SK(it.UpdatedAt, it.ID)),
	}
	if defaultThumbStatus != "" {
		expr += ", thumbnailStatus = if_not_exists(thumbnailStatus, :thumbStatus)"
		vals[":thumbStatus"] = awsclient.S(defaultThumbStatus)
	}
	expr += " REMOVE uploadId"

	cond := "attribute_exists(PK)"
	if requirePending {
		cond = "attribute_exists(PK) AND #status = :pending"
		vals[":pending"] = awsclient.S(StatusPending)
	}

	return s.db.UpdateItem(ctx, awsclient.UpdateItemInput{
		Key: map[string]awsclient.AttrValue{
			"PK": awsclient.S(userPK(it.OwnerSub)),
			"SK": awsclient.S(itemSK(it.ID)),
		},
		UpdateExpression:    expr,
		ConditionExpression: cond,
		ExpressionAttributeNames: map[string]string{
			"#status": "status",
			"#size":   "size",
		},
		ExpressionAttributeValues: vals,
	})
}

// UpdateThumbnail atomically updates only thumbnail attributes so the async SQS
// worker never overwrites concurrent status/name/parent mutations on the item.
func (s *Store) UpdateThumbnail(ctx context.Context, userSub, itemID, thumbKey, thumbStatus string) error {
	vals := map[string]awsclient.AttrValue{
		":ts": awsclient.S(thumbStatus),
	}
	expr := "SET thumbnailStatus = :ts REMOVE thumbnailKey"
	if thumbKey != "" {
		expr = "SET thumbnailStatus = :ts, thumbnailKey = :tk"
		vals[":tk"] = awsclient.S(thumbKey)
	}

	err := s.db.UpdateItem(ctx, awsclient.UpdateItemInput{
		Key: map[string]awsclient.AttrValue{
			"PK": awsclient.S(userPK(userSub)),
			"SK": awsclient.S(itemSK(itemID)),
		},
		UpdateExpression:          expr,
		ConditionExpression:       "attribute_exists(PK)",
		ExpressionAttributeValues: vals,
	})
	if errors.Is(err, awsclient.ErrConditionalCheckFailed) {
		// Item was deleted concurrently while thumbnail processing was in flight.
		return nil
	}
	return err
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

// ConsumeQuota atomically increments a user's storage quota in DynamoDB via a
// conditional UpdateItem so concurrent uploads can never exceed limitBytes.
func (s *Store) ConsumeQuota(ctx context.Context, userSub string, deltaBytes, deltaFiles, limitBytes int64) error {
	if deltaBytes < 0 || deltaFiles < 0 {
		return fmt.Errorf("ConsumeQuota requires non-negative deltas")
	}
	if deltaBytes == 0 && deltaFiles == 0 {
		return nil
	}

	key := map[string]awsclient.AttrValue{
		"PK": awsclient.S(userPK(userSub)),
		"SK": awsclient.S("QUOTA"),
	}

	var addClauses []string
	vals := make(map[string]awsclient.AttrValue, 3)
	cond := ""

	if deltaBytes > 0 {
		if limitBytes < deltaBytes {
			return ErrQuotaExceeded
		}
		addClauses = append(addClauses, "usedBytes :deltaBytes")
		vals[":deltaBytes"] = awsclient.N(deltaBytes)
		vals[":maxAllowed"] = awsclient.N(limitBytes - deltaBytes)
		cond = "attribute_not_exists(usedBytes) OR usedBytes <= :maxAllowed"
	}
	if deltaFiles > 0 {
		addClauses = append(addClauses, "fileCount :deltaFiles")
		vals[":deltaFiles"] = awsclient.N(deltaFiles)
	}

	err := s.db.UpdateItem(ctx, awsclient.UpdateItemInput{
		Key:                       key,
		UpdateExpression:          "ADD " + strings.Join(addClauses, ", "),
		ConditionExpression:       cond,
		ExpressionAttributeValues: vals,
	})
	if errors.Is(err, awsclient.ErrConditionalCheckFailed) {
		return ErrQuotaExceeded
	}
	return err
}

// ReleaseQuota atomically decrements a user's storage quota in DynamoDB without
// clobbering concurrent uploads, clamping counters at zero if historical drift exists.
func (s *Store) ReleaseQuota(ctx context.Context, userSub string, freedBytes, freedFiles int64) error {
	if freedBytes < 0 || freedFiles < 0 {
		return fmt.Errorf("ReleaseQuota requires non-negative amounts")
	}
	if freedBytes == 0 && freedFiles == 0 {
		return nil
	}

	key := map[string]awsclient.AttrValue{
		"PK": awsclient.S(userPK(userSub)),
		"SK": awsclient.S("QUOTA"),
	}

	var addClauses []string
	conds := []string{"attribute_exists(PK)"}
	vals := make(map[string]awsclient.AttrValue, 4)

	if freedBytes > 0 {
		addClauses = append(addClauses, "usedBytes :negBytes")
		conds = append(conds, "usedBytes >= :freedBytes")
		vals[":negBytes"] = awsclient.N(-freedBytes)
		vals[":freedBytes"] = awsclient.N(freedBytes)
	}
	if freedFiles > 0 {
		addClauses = append(addClauses, "fileCount :negFiles")
		conds = append(conds, "fileCount >= :freedFiles")
		vals[":negFiles"] = awsclient.N(-freedFiles)
		vals[":freedFiles"] = awsclient.N(freedFiles)
	}

	err := s.db.UpdateItem(ctx, awsclient.UpdateItemInput{
		Key:                       key,
		UpdateExpression:          "ADD " + strings.Join(addClauses, ", "),
		ConditionExpression:       strings.Join(conds, " AND "),
		ExpressionAttributeValues: vals,
	})
	if err == nil || !errors.Is(err, awsclient.ErrConditionalCheckFailed) {
		return err
	}

	if freedBytes > 0 {
		if err := s.decrementQuotaAttrOrClampZero(ctx, key, "usedBytes", freedBytes); err != nil {
			return err
		}
	}
	if freedFiles > 0 {
		if err := s.decrementQuotaAttrOrClampZero(ctx, key, "fileCount", freedFiles); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) decrementQuotaAttrOrClampZero(ctx context.Context, key map[string]awsclient.AttrValue, attr string, amount int64) error {
	for attempt := 0; attempt < 2; attempt++ {
		err := s.db.UpdateItem(ctx, awsclient.UpdateItemInput{
			Key:                 key,
			UpdateExpression:    fmt.Sprintf("ADD %s :neg", attr),
			ConditionExpression: fmt.Sprintf("attribute_exists(PK) AND %s >= :amt", attr),
			ExpressionAttributeValues: map[string]awsclient.AttrValue{
				":neg": awsclient.N(-amount),
				":amt": awsclient.N(amount),
			},
		})
		if err == nil || !errors.Is(err, awsclient.ErrConditionalCheckFailed) {
			return err
		}

		err = s.db.UpdateItem(ctx, awsclient.UpdateItemInput{
			Key:                 key,
			UpdateExpression:    fmt.Sprintf("SET %s = :zero", attr),
			ConditionExpression: fmt.Sprintf("attribute_exists(PK) AND (attribute_not_exists(%s) OR %s < :amt)", attr, attr),
			ExpressionAttributeValues: map[string]awsclient.AttrValue{
				":zero": awsclient.N(0),
				":amt":  awsclient.N(amount),
			},
		})
		if err == nil {
			return nil
		}
		if !errors.Is(err, awsclient.ErrConditionalCheckFailed) {
			return err
		}

		if _, exists, getErr := s.db.GetItem(ctx, key); getErr != nil {
			return getErr
		} else if !exists {
			return nil
		}
	}
	return nil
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
	if share.PasswordHash != "" {
		attrs["passwordHash"] = awsclient.S(share.PasswordHash)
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
	pwHash := awsclient.GetS(attrs, "passwordHash")
	return ShareLink{
		Token:        awsclient.GetS(attrs, "shareToken"),
		OwnerSub:     awsclient.GetS(attrs, "ownerSub"),
		ItemID:       awsclient.GetS(attrs, "itemId"),
		HasPassword:  pwHash != "",
		PasswordHash: pwHash,
		CreatedAt:    awsclient.GetS(attrs, "createdAt"),
		ExpiresAt:    awsclient.GetS(attrs, "expiresAt"),
	}
}

func grantPK(ownerSub, itemID string) string {
	return "GRANT#" + ownerSub + "#" + itemID
}

func grantSK(recipientEmail string) string {
	return "EMAIL#" + strings.ToLower(strings.TrimSpace(recipientEmail))
}

func sharedWithGSI1PK(recipientEmail string) string {
	return "SHARED_WITH#" + strings.ToLower(strings.TrimSpace(recipientEmail))
}

func (s *Store) PutCollaboratorGrant(ctx context.Context, grant CollaboratorGrant) error {
	recipient := strings.ToLower(strings.TrimSpace(grant.RecipientEmail))
	attrs := map[string]awsclient.AttrValue{
		"PK":             awsclient.S(grantPK(grant.OwnerSub, grant.ItemID)),
		"SK":             awsclient.S(grantSK(recipient)),
		"GSI1PK":         awsclient.S(sharedWithGSI1PK(recipient)),
		"GSI1SK":         awsclient.S(grant.CreatedAt + "#" + grant.OwnerSub + "#" + grant.ItemID),
		"ownerSub":       awsclient.S(grant.OwnerSub),
		"ownerEmail":     awsclient.S(strings.ToLower(strings.TrimSpace(grant.OwnerEmail))),
		"itemId":         awsclient.S(grant.ItemID),
		"recipientEmail": awsclient.S(recipient),
		"role":           awsclient.S(grant.Role),
		"createdAt":      awsclient.S(grant.CreatedAt),
		"updatedAt":      awsclient.S(grant.UpdatedAt),
	}
	return s.db.PutItem(ctx, attrs, "")
}

func (s *Store) GetCollaboratorGrant(ctx context.Context, ownerSub, itemID, recipientEmail string) (CollaboratorGrant, bool, error) {
	raw, ok, err := s.db.GetItem(ctx, map[string]awsclient.AttrValue{
		"PK": awsclient.S(grantPK(ownerSub, itemID)),
		"SK": awsclient.S(grantSK(recipientEmail)),
	})
	if err != nil || !ok {
		return CollaboratorGrant{}, ok, err
	}
	return attrsToCollaboratorGrant(raw), true, nil
}

func (s *Store) ListCollaboratorsForItem(ctx context.Context, ownerSub, itemID string) ([]CollaboratorGrant, error) {
	rows, err := s.db.Query(ctx, awsclient.QueryInput{
		KeyConditionExpression: "PK = :pk",
		ExpressionAttributeValues: map[string]awsclient.AttrValue{
			":pk": awsclient.S(grantPK(ownerSub, itemID)),
		},
	})
	if err != nil {
		return nil, err
	}
	grants := make([]CollaboratorGrant, 0, len(rows))
	for _, row := range rows {
		grants = append(grants, attrsToCollaboratorGrant(row))
	}
	return grants, nil
}

func (s *Store) ListGrantsForRecipient(ctx context.Context, recipientEmail string) ([]CollaboratorGrant, error) {
	forward := false
	rows, err := s.db.Query(ctx, awsclient.QueryInput{
		IndexName:              "GSI1",
		KeyConditionExpression: "GSI1PK = :pk",
		ExpressionAttributeValues: map[string]awsclient.AttrValue{
			":pk": awsclient.S(sharedWithGSI1PK(recipientEmail)),
		},
		ScanIndexForward: &forward,
		Limit:            200,
	})
	if err != nil {
		return nil, err
	}
	grants := make([]CollaboratorGrant, 0, len(rows))
	for _, row := range rows {
		grants = append(grants, attrsToCollaboratorGrant(row))
	}
	return grants, nil
}

func (s *Store) DeleteCollaboratorGrant(ctx context.Context, ownerSub, itemID, recipientEmail string) error {
	return s.db.DeleteItem(ctx, map[string]awsclient.AttrValue{
		"PK": awsclient.S(grantPK(ownerSub, itemID)),
		"SK": awsclient.S(grantSK(recipientEmail)),
	})
}

func attrsToCollaboratorGrant(attrs map[string]awsclient.AttrValue) CollaboratorGrant {
	return CollaboratorGrant{
		OwnerSub:       awsclient.GetS(attrs, "ownerSub"),
		OwnerEmail:     awsclient.GetS(attrs, "ownerEmail"),
		ItemID:         awsclient.GetS(attrs, "itemId"),
		RecipientEmail: awsclient.GetS(attrs, "recipientEmail"),
		Role:           awsclient.GetS(attrs, "role"),
		CreatedAt:      awsclient.GetS(attrs, "createdAt"),
		UpdatedAt:      awsclient.GetS(attrs, "updatedAt"),
	}
}
