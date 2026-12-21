package awsclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestDefaultCredentialsProviderFetchesCachesAndRefreshesECSContainerRole(t *testing.T) {
	var calls atomic.Int32
	baseTime := time.Date(2026, 12, 20, 22, 0, 0, 0, time.UTC)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "ecs-secret-token" {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		n := calls.Add(1)
		exp := baseTime.Add(time.Duration(n) * time.Hour)
		_ = json.NewEncoder(w).Encode(awsMetadataCredResponse{
			AccessKeyID:     "ASIAEXAMPLE",
			SecretAccessKey: "secret-key",
			Token:           "session-token",
			Expiration:      exp.Format(time.RFC3339),
		})
	}))
	defer srv.Close()

	provider := NewDefaultCredentialsProvider(Credentials{}, srv.Client())
	provider.containerURI = srv.URL + "/v2/credentials/abc"
	provider.containerAuthToken = "ecs-secret-token"
	provider.nowFunc = func() time.Time { return baseTime }

	if !provider.Available() {
		t.Fatalf("expected provider to be available when containerURI is set")
	}

	c1, err := provider.Resolve(context.Background())
	if err != nil {
		t.Fatalf("first Resolve failed: %v", err)
	}
	if c1.AccessKeyID != "ASIAEXAMPLE" || c1.SessionToken != "session-token" {
		t.Fatalf("unexpected credentials: %+v", c1)
	}

	// Second Resolve within expiry window should use cache (still 1 HTTP call)
	if _, err := provider.Resolve(context.Background()); err != nil {
		t.Fatalf("cached Resolve failed: %v", err)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 container metadata fetch (cached), got %d", calls.Load())
	}

	// Advancing within 5 minutes of expiration must refresh credentials
	provider.nowFunc = func() time.Time { return baseTime.Add(56 * time.Minute) }
	if _, err := provider.Resolve(context.Background()); err != nil {
		t.Fatalf("refresh Resolve failed: %v", err)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected 2 container metadata fetches after expiry skew, got %d", calls.Load())
	}
}
