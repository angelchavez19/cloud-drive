package auth

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"cloud-drive/backend/internal/awsclient"
)

const (
	pwSetupPKPrefix   = "PWSETUP#"
	rateLimitPKPrefix = "RATELIMIT#"
	ttlGraceSeconds   = 60
)

// DynamoPasswordSetupStore persists single-use OAuth step-up password setup
// challenges in DynamoDB so multiple Go backend instances share state cleanly.
// Raw tokens are never stored; DynamoDB is keyed by SHA-256(token).
type DynamoPasswordSetupStore struct {
	db      *awsclient.DynamoDBClient
	nowFunc func() time.Time
	logger  *slog.Logger
}

func NewDynamoPasswordSetupStore(db *awsclient.DynamoDBClient, logger *slog.Logger) *DynamoPasswordSetupStore {
	if logger == nil {
		logger = slog.Default()
	}
	return &DynamoPasswordSetupStore{
		db:      db,
		nowFunc: time.Now,
		logger:  logger,
	}
}

func pwSetupKey(rawToken string) map[string]awsclient.AttrValue {
	sum := sha256.Sum256([]byte(rawToken))
	return map[string]awsclient.AttrValue{
		"PK": awsclient.S(pwSetupPKPrefix + hex.EncodeToString(sum[:])),
		"SK": awsclient.S("META"),
	}
}

func (s *DynamoPasswordSetupStore) Issue(ctx context.Context, challenge PasswordSetupChallenge) (string, time.Time, error) {
	rawToken, err := generateRandomToken(32)
	if err != nil {
		return "", time.Time{}, err
	}

	now := s.nowFunc().UTC()
	expiresAt := now.Add(passwordSetupTTL)
	expUnix := expiresAt.Unix()
	key := pwSetupKey(rawToken)

	item := map[string]awsclient.AttrValue{
		"PK":        key["PK"],
		"SK":        key["SK"],
		"sub":       awsclient.S(challenge.Sub),
		"email":     awsclient.S(normalizeEmail(challenge.Email)),
		"expiresAt": awsclient.N(expUnix),
		"ttl":       awsclient.N(expUnix + ttlGraceSeconds),
	}
	if challenge.Name != "" {
		item["name"] = awsclient.S(challenge.Name)
	}
	if challenge.Picture != "" {
		item["picture"] = awsclient.S(challenge.Picture)
	}
	if challenge.OAuthUsername != "" {
		item["oauthUsername"] = awsclient.S(challenge.OAuthUsername)
	}
	if challenge.ProviderName != "" {
		item["providerName"] = awsclient.S(challenge.ProviderName)
	}
	if challenge.ProviderUserID != "" {
		item["providerUserId"] = awsclient.S(challenge.ProviderUserID)
	}

	if err := s.db.PutItem(ctx, item, "attribute_not_exists(PK)"); err != nil {
		return "", time.Time{}, err
	}
	return rawToken, expiresAt, nil
}

func (s *DynamoPasswordSetupStore) Peek(ctx context.Context, token, expectedSub, expectedEmail string) (PasswordSetupChallenge, bool) {
	if token == "" {
		return PasswordSetupChallenge{}, false
	}

	attrs, ok, err := s.db.GetItem(ctx, pwSetupKey(token))
	if err != nil {
		s.logger.Warn("DynamoDB Peek password setup token failed", "error", err)
		return PasswordSetupChallenge{}, false
	}
	if !ok {
		return PasswordSetupChallenge{}, false
	}

	challenge := attrsToPasswordChallenge(attrs)
	if s.nowFunc().UTC().After(challenge.ExpiresAt) {
		_ = s.db.DeleteItem(ctx, pwSetupKey(token))
		return PasswordSetupChallenge{}, false
	}
	if !safeEqual(challenge.Sub, expectedSub) || !strings.EqualFold(challenge.Email, expectedEmail) {
		return PasswordSetupChallenge{}, false
	}
	return challenge, true
}

// Consume atomically validates and deletes the step-up token in DynamoDB via a
// conditional DeleteItem (ReturnValues=ALL_OLD), guaranteeing strict single-use
// semantics even under concurrent requests across multiple backend replicas.
func (s *DynamoPasswordSetupStore) Consume(ctx context.Context, token, expectedSub, expectedEmail string) (PasswordSetupChallenge, bool) {
	if token == "" {
		return PasswordSetupChallenge{}, false
	}

	nowUnix := s.nowFunc().UTC().Unix()
	oldAttrs, err := s.db.DeleteItemConditional(ctx, awsclient.DeleteItemInput{
		Key:                 pwSetupKey(token),
		ConditionExpression: "attribute_exists(PK) AND expiresAt >= :now AND #sub = :sub AND email = :email",
		ExpressionAttributeNames: map[string]string{
			"#sub": "sub",
		},
		ExpressionAttributeValues: map[string]awsclient.AttrValue{
			":now":   awsclient.N(nowUnix),
			":sub":   awsclient.S(expectedSub),
			":email": awsclient.S(normalizeEmail(expectedEmail)),
		},
		ReturnValues: "ALL_OLD",
	})
	if err != nil {
		if !errors.Is(err, awsclient.ErrConditionalCheckFailed) {
			s.logger.Warn("DynamoDB Consume password setup token failed", "error", err)
		}
		return PasswordSetupChallenge{}, false
	}
	if len(oldAttrs) == 0 {
		return PasswordSetupChallenge{}, false
	}
	return attrsToPasswordChallenge(oldAttrs), true
}

func (s *DynamoPasswordSetupStore) Revoke(ctx context.Context, token string) {
	if token == "" {
		return
	}
	if err := s.db.DeleteItem(ctx, pwSetupKey(token)); err != nil {
		s.logger.Warn("DynamoDB Revoke password setup token warning", "error", err)
	}
}

func attrsToPasswordChallenge(attrs map[string]awsclient.AttrValue) PasswordSetupChallenge {
	return PasswordSetupChallenge{
		Sub:            awsclient.GetS(attrs, "sub"),
		Email:          awsclient.GetS(attrs, "email"),
		Name:           awsclient.GetS(attrs, "name"),
		Picture:        awsclient.GetS(attrs, "picture"),
		OAuthUsername:  awsclient.GetS(attrs, "oauthUsername"),
		ProviderName:   awsclient.GetS(attrs, "providerName"),
		ProviderUserID: awsclient.GetS(attrs, "providerUserId"),
		ExpiresAt:      time.Unix(awsclient.GetN(attrs, "expiresAt"), 0).UTC(),
	}
}

// DynamoRateLimiter enforces fixed-window rate limits atomically across multiple
// backend replicas using DynamoDB conditional ADD updates with automatic TTL cleanup.
type DynamoRateLimiter struct {
	db       *awsclient.DynamoDBClient
	limit    int64
	window   time.Duration
	fallback *RateLimiter
	nowFunc  func() time.Time
	logger   *slog.Logger
}

func NewDynamoRateLimiter(db *awsclient.DynamoDBClient, limit int, window time.Duration, logger *slog.Logger) *DynamoRateLimiter {
	if logger == nil {
		logger = slog.Default()
	}
	return &DynamoRateLimiter{
		db:       db,
		limit:    int64(limit),
		window:   window,
		fallback: NewRateLimiter(limit, window),
		nowFunc:  time.Now,
		logger:   logger,
	}
}

func (rl *DynamoRateLimiter) Allow(ctx context.Context, key string) bool {
	if rl == nil || rl.limit <= 0 {
		return true
	}

	windowSec := int64(rl.window.Seconds())
	if windowSec <= 0 {
		windowSec = 60
	}

	now := rl.nowFunc().UTC()
	bucket := now.Unix() / windowSec
	ttlEpoch := (bucket+1)*windowSec + ttlGraceSeconds

	err := rl.db.UpdateItem(ctx, awsclient.UpdateItemInput{
		Key: map[string]awsclient.AttrValue{
			"PK": awsclient.S(rateLimitPKPrefix + key),
			"SK": awsclient.S("W#" + strconv.FormatInt(bucket, 10)),
		},
		UpdateExpression:    "ADD #count :one SET #ttl = if_not_exists(#ttl, :ttl)",
		ConditionExpression: "attribute_not_exists(#count) OR #count < :limit",
		ExpressionAttributeNames: map[string]string{
			"#count": "count",
			"#ttl":   "ttl",
		},
		ExpressionAttributeValues: map[string]awsclient.AttrValue{
			":one":   awsclient.N(1),
			":limit": awsclient.N(rl.limit),
			":ttl":   awsclient.N(ttlEpoch),
		},
	})
	if err == nil {
		return true
	}
	if errors.Is(err, awsclient.ErrConditionalCheckFailed) {
		return false
	}

	// Fail-safe: fall back to local in-memory limiter if DynamoDB is transiently unreachable.
	rl.logger.Warn("DynamoDB rate limiter error; falling back to local limiter", "key", key, "error", err)
	return rl.fallback.Allow(ctx, key)
}
