package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"cloud-drive/backend/internal/awsclient"
)

func TestDynamoPasswordSetupStoreMultiInstanceAtomicConsumeAndHashing(t *testing.T) {
	mock := newMockAuthDynamo(t)
	defer mock.Close()

	baseTime := time.Date(2026, 12, 20, 21, 0, 0, 0, time.UTC)

	// Simulate two independent Go backend replicas sharing the same DynamoDB table.
	replicaA := NewDynamoPasswordSetupStore(mock.client, nil)
	replicaB := NewDynamoPasswordSetupStore(mock.client, nil)
	replicaA.nowFunc = func() time.Time { return baseTime }
	replicaB.nowFunc = func() time.Time { return baseTime.Add(30 * time.Second) }

	token, _, err := replicaA.Issue(context.Background(), PasswordSetupChallenge{
		Sub:            "oauth-sub-1",
		Email:          "Alice@Gmail.com",
		Name:           "Alice",
		OAuthUsername:  "Google_12345",
		ProviderName:   "Google",
		ProviderUserID: "12345",
	})
	if err != nil {
		t.Fatalf("replicaA.Issue failed: %v", err)
	}

	// Security check: raw token must NEVER appear in DynamoDB keys or values.
	if mock.containsRawString(token) {
		t.Fatalf("raw step-up token must be hashed before storing in DynamoDB")
	}

	// Replica B can peek the token issued by Replica A
	peeked, ok := replicaB.Peek(context.Background(), token, "oauth-sub-1", "alice@gmail.com")
	if !ok || peeked.ProviderName != "Google" {
		t.Fatalf("expected replicaB.Peek to succeed, got ok=%v challenge=%+v", ok, peeked)
	}

	// Wrong sub or email must fail Peek and Consume
	if _, ok := replicaB.Peek(context.Background(), token, "other-sub", "alice@gmail.com"); ok {
		t.Fatalf("expected Peek to fail for mismatched sub")
	}
	if _, ok := replicaB.Consume(context.Background(), token, "other-sub", "alice@gmail.com"); ok {
		t.Fatalf("expected Consume to fail for mismatched sub")
	}

	// Concurrent Consume across Replica A and Replica B: strictly ONE may succeed!
	var successes atomic.Int32
	var wg sync.WaitGroup
	for _, store := range []*DynamoPasswordSetupStore{replicaA, replicaB, replicaA, replicaB} {
		wg.Add(1)
		go func(s *DynamoPasswordSetupStore) {
			defer wg.Done()
			if _, consumed := s.Consume(context.Background(), token, "oauth-sub-1", "alice@gmail.com"); consumed {
				successes.Add(1)
			}
		}(store)
	}
	wg.Wait()

	if got := successes.Load(); got != 1 {
		t.Fatalf("expected strictly 1 atomic Consume across replicas, got %d", got)
	}

	// Expired token cannot be consumed
	expToken, _, err := replicaA.Issue(context.Background(), PasswordSetupChallenge{
		Sub:   "oauth-sub-2",
		Email: "bob@gmail.com",
	})
	if err != nil {
		t.Fatalf("Issue second token failed: %v", err)
	}
	replicaB.nowFunc = func() time.Time { return baseTime.Add(passwordSetupTTL + time.Minute) }
	if _, ok := replicaB.Consume(context.Background(), expToken, "oauth-sub-2", "bob@gmail.com"); ok {
		t.Fatalf("expected expired token to be rejected")
	}
}

func TestDynamoRateLimiterSharedAcrossReplicasAndResetsPerWindow(t *testing.T) {
	mock := newMockAuthDynamo(t)
	defer mock.Close()

	now := time.Date(2026, 12, 20, 21, 0, 10, 0, time.UTC)
	replicaA := NewDynamoRateLimiter(mock.client, 3, time.Minute, nil)
	replicaB := NewDynamoRateLimiter(mock.client, 3, time.Minute, nil)
	replicaA.nowFunc = func() time.Time { return now }
	replicaB.nowFunc = func() time.Time { return now }

	ctx := context.Background()
	key := "password_login:203.0.113.10"

	// Requests alternate across Replica A and Replica B: 3 allowed, 4th denied.
	if !replicaA.Allow(ctx, key) {
		t.Fatalf("request 1 should be allowed")
	}
	if !replicaB.Allow(ctx, key) {
		t.Fatalf("request 2 should be allowed")
	}
	if !replicaA.Allow(ctx, key) {
		t.Fatalf("request 3 should be allowed")
	}
	if replicaB.Allow(ctx, key) {
		t.Fatalf("request 4 should be rate-limited across replicas")
	}

	// Next minute window resets cleanly
	nextMinute := now.Add(time.Minute)
	replicaA.nowFunc = func() time.Time { return nextMinute }
	replicaB.nowFunc = func() time.Time { return nextMinute }
	if !replicaB.Allow(ctx, key) {
		t.Fatalf("request in next window should be allowed")
	}
}

func TestDynamoPasswordSetupStoreConcurrentExpirationBeforeTTLCleanup(t *testing.T) {
	mock := newMockAuthDynamo(t)
	defer mock.Close()

	baseTime := time.Date(2026, 12, 20, 21, 0, 0, 0, time.UTC)
	issuer := NewDynamoPasswordSetupStore(mock.client, nil)
	issuer.nowFunc = func() time.Time { return baseTime }

	// 1. Token past expiresAt MUST be rejected under concurrent Consume even while
	// the item still sits in DynamoDB waiting for eventual background TTL deletion.
	expiredToken, expiresAt, err := issuer.Issue(context.Background(), PasswordSetupChallenge{
		Sub:   "oauth-sub-exp",
		Email: "expired@example.com",
	})
	if err != nil {
		t.Fatalf("Issue expired test token failed: %v", err)
	}
	if mock.itemCount() != 1 {
		t.Fatalf("expected token item to exist in DynamoDB before TTL GC, got %d items", mock.itemCount())
	}

	const workers = 10
	startExpired := make(chan struct{})
	var expiredSuccesses atomic.Int32
	var wgExpired sync.WaitGroup
	for i := 0; i < workers; i++ {
		replica := NewDynamoPasswordSetupStore(mock.client, nil)
		replica.nowFunc = func() time.Time { return expiresAt.Add(time.Second) }
		wgExpired.Add(1)
		go func(s *DynamoPasswordSetupStore) {
			defer wgExpired.Done()
			<-startExpired
			if _, ok := s.Consume(context.Background(), expiredToken, "oauth-sub-exp", "expired@example.com"); ok {
				expiredSuccesses.Add(1)
			}
		}(replica)
	}
	close(startExpired)
	wgExpired.Wait()

	if got := expiredSuccesses.Load(); got != 0 {
		t.Fatalf("expected 0 successful consumes after expiresAt before TTL cleanup, got %d", got)
	}

	// 2. Concurrent Consume across the exact expiry boundary: expired callers must
	// NEVER succeed, and at most ONE non-expired caller may win the atomic DeleteItem.
	boundaryToken, boundaryExp, err := issuer.Issue(context.Background(), PasswordSetupChallenge{
		Sub:   "oauth-sub-boundary",
		Email: "boundary@example.com",
	})
	if err != nil {
		t.Fatalf("Issue boundary test token failed: %v", err)
	}

	startBoundary := make(chan struct{})
	var validWins, expiredWins atomic.Int32
	var wgBoundary sync.WaitGroup
	for i := 0; i < 12; i++ {
		isExpiredCaller := i%2 == 0
		replica := NewDynamoPasswordSetupStore(mock.client, nil)
		if isExpiredCaller {
			replica.nowFunc = func() time.Time { return boundaryExp.Add(time.Second) }
		} else {
			replica.nowFunc = func() time.Time { return boundaryExp }
		}
		wgBoundary.Add(1)
		go func(s *DynamoPasswordSetupStore, expired bool) {
			defer wgBoundary.Done()
			<-startBoundary
			if _, ok := s.Consume(context.Background(), boundaryToken, "oauth-sub-boundary", "boundary@example.com"); ok {
				if expired {
					expiredWins.Add(1)
				} else {
					validWins.Add(1)
				}
			}
		}(replica, isExpiredCaller)
	}
	close(startBoundary)
	wgBoundary.Wait()

	if got := expiredWins.Load(); got != 0 {
		t.Fatalf("expected 0 wins from expired replicas at boundary, got %d", got)
	}
	if got := validWins.Load(); got != 1 {
		t.Fatalf("expected strictly 1 win from valid replicas at boundary, got %d", got)
	}
}

func TestDynamoRateLimiterConcurrentBurstAndWindowRolloverBeforeTTLCleanup(t *testing.T) {
	mock := newMockAuthDynamo(t)
	defer mock.Close()

	windowStart := time.Date(2026, 12, 20, 21, 0, 10, 0, time.UTC)
	replicaA := NewDynamoRateLimiter(mock.client, 5, time.Minute, nil)
	replicaB := NewDynamoRateLimiter(mock.client, 5, time.Minute, nil)
	replicaA.nowFunc = func() time.Time { return windowStart }
	replicaB.nowFunc = func() time.Time { return windowStart }

	runBurst := func(limiters ...*DynamoRateLimiter) int32 {
		start := make(chan struct{})
		var allowed atomic.Int32
		var wg sync.WaitGroup
		for i := 0; i < 20; i++ {
			rl := limiters[i%len(limiters)]
			wg.Add(1)
			go func(limiter *DynamoRateLimiter) {
				defer wg.Done()
				<-start
				if limiter.Allow(context.Background(), "login:198.51.100.7") {
					allowed.Add(1)
				}
			}(rl)
		}
		close(start)
		wg.Wait()
		return allowed.Load()
	}

	// Window 1: 20 concurrent requests across 2 replicas -> strictly 5 allowed.
	if got := runBurst(replicaA, replicaB); got != 5 {
		t.Fatalf("expected strictly 5 allowed requests under concurrent burst, got %d", got)
	}

	// Window 2: old bucket item is still in DynamoDB (TTL GC hasn't run yet),
	// yet new window bucket allows strictly 5 concurrent requests cleanly.
	nextWindow := windowStart.Add(time.Minute)
	replicaA.nowFunc = func() time.Time { return nextWindow }
	replicaB.nowFunc = func() time.Time { return nextWindow }

	if got := runBurst(replicaA, replicaB); got != 5 {
		t.Fatalf("expected strictly 5 allowed requests in next window before TTL GC, got %d", got)
	}
	if mock.itemCount() != 2 {
		t.Fatalf("expected both old (un-GC'd) and new window buckets in DynamoDB, got %d", mock.itemCount())
	}
}

// --- Minimal Mock DynamoDB supporting PutItem, GetItem, UpdateItem (ADD/condition), DeleteItem (conditional + ALL_OLD) ---

type mockAuthDynamo struct {
	server *httptest.Server
	client *awsclient.DynamoDBClient

	mu    sync.Mutex
	table map[string]map[string]awsclient.AttrValue
}

func newMockAuthDynamo(t *testing.T) *mockAuthDynamo {
	t.Helper()
	m := &mockAuthDynamo{
		table: make(map[string]map[string]awsclient.AttrValue),
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.serve))
	m.client = awsclient.NewDynamoDBClient(awsclient.DynamoConfig{
		Region:    "us-east-1",
		TableName: "cloud-drive-items",
		Endpoint:  m.server.URL,
		Credentials: awsclient.Credentials{
			AccessKeyID:     "test",
			SecretAccessKey: "test",
		},
	}, m.server.Client())
	return m
}

func (m *mockAuthDynamo) Close() {
	m.server.Close()
}

func (m *mockAuthDynamo) containsRawString(needle string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	raw, _ := json.Marshal(m.table)
	return strings.Contains(string(raw), needle)
}

func (m *mockAuthDynamo) itemCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.table)
}

func (m *mockAuthDynamo) serve(w http.ResponseWriter, r *http.Request) {
	action := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "DynamoDB_20120810.")
	var body map[string]json.RawMessage
	_ = json.NewDecoder(r.Body).Decode(&body)

	m.mu.Lock()
	defer m.mu.Unlock()

	switch action {
	case "PutItem":
		var item map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["Item"], &item)
		var cond string
		_ = json.Unmarshal(body["ConditionExpression"], &cond)
		k := awsclient.GetS(item, "PK") + "|" + awsclient.GetS(item, "SK")
		if strings.Contains(cond, "attribute_not_exists(PK)") {
			if _, exists := m.table[k]; exists {
				writeConditionalFail(w)
				return
			}
		}
		m.table[k] = item
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "GetItem":
		var key map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["Key"], &key)
		k := awsclient.GetS(key, "PK") + "|" + awsclient.GetS(key, "SK")
		if item, ok := m.table[k]; ok {
			_ = json.NewEncoder(w).Encode(map[string]any{"Item": item})
		} else {
			_ = json.NewEncoder(w).Encode(map[string]any{})
		}

	case "DeleteItem":
		var key map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["Key"], &key)
		var cond string
		_ = json.Unmarshal(body["ConditionExpression"], &cond)
		var vals map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["ExpressionAttributeValues"], &vals)
		var retVals string
		_ = json.Unmarshal(body["ReturnValues"], &retVals)

		k := awsclient.GetS(key, "PK") + "|" + awsclient.GetS(key, "SK")
		item, exists := m.table[k]
		if cond != "" {
			if !exists {
				writeConditionalFail(w)
				return
			}
			nowVal := awsclient.GetN(vals, ":now")
			expVal := awsclient.GetN(item, "expiresAt")
			if expVal < nowVal ||
				awsclient.GetS(item, "sub") != awsclient.GetS(vals, ":sub") ||
				awsclient.GetS(item, "email") != awsclient.GetS(vals, ":email") {
				writeConditionalFail(w)
				return
			}
		}
		delete(m.table, k)
		if retVals == "ALL_OLD" && exists {
			_ = json.NewEncoder(w).Encode(map[string]any{"Attributes": item})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "UpdateItem":
		var key map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["Key"], &key)
		var vals map[string]awsclient.AttrValue
		_ = json.Unmarshal(body["ExpressionAttributeValues"], &vals)

		k := awsclient.GetS(key, "PK") + "|" + awsclient.GetS(key, "SK")
		item, exists := m.table[k]
		var currentCount int64
		if exists {
			currentCount = awsclient.GetN(item, "count")
		}
		limit := awsclient.GetN(vals, ":limit")
		if exists && currentCount >= limit {
			writeConditionalFail(w)
			return
		}
		if !exists {
			item = map[string]awsclient.AttrValue{
				"PK":  key["PK"],
				"SK":  key["SK"],
				"ttl": vals[":ttl"],
			}
		}
		item["count"] = awsclient.N(currentCount + awsclient.GetN(vals, ":one"))
		m.table[k] = item
		_ = json.NewEncoder(w).Encode(map[string]any{})
	}
}

func writeConditionalFail(w http.ResponseWriter) {
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"__type":  "com.amazonaws.dynamodb.v20120810#ConditionalCheckFailedException",
		"message": "The conditional request failed",
	})
}
