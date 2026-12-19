package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"cloud-drive/backend/internal/config"
)

func TestBuildAuthorizeURLIncludesPKCEAndGoogleProvider(t *testing.T) {
	cfg := config.Config{
		CognitoDomain:       "http://cloud-drive-auth.auth.us-east-1.localhost.localstack.cloud:4566",
		CognitoClientID:     "client-123",
		CognitoRedirectURI:  "http://localhost:8080/auth/callback",
		CognitoOAuthScopes:  "openid email profile",
		CognitoIdentityProv: "Google",
	}

	client := NewCognitoClient(cfg, nil)
	rawURL := client.BuildAuthorizeURL("state-abc", "nonce-xyz", "challenge-123", "")

	parsed, err := url.Parse(rawURL)
	if err != nil {
		t.Fatalf("failed to parse authorize URL: %v", err)
	}

	q := parsed.Query()
	if got := q.Get("response_type"); got != "code" {
		t.Fatalf("expected response_type=code, got %q", got)
	}
	if got := q.Get("identity_provider"); got != "Google" {
		t.Fatalf("expected identity_provider=Google, got %q", got)
	}
	if got := q.Get("code_challenge_method"); got != "S256" {
		t.Fatalf("expected code_challenge_method=S256, got %q", got)
	}
	if got := q.Get("code_challenge"); got != "challenge-123" {
		t.Fatalf("expected code_challenge=challenge-123, got %q", got)
	}
	if got := q.Get("redirect_uri"); got != "http://localhost:8080/auth/callback" {
		t.Fatalf("unexpected redirect_uri: %q", got)
	}
}

func TestVerifyIDTokenAndCallbackFlow(t *testing.T) {
	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating RSA key: %v", err)
	}

	const (
		userPoolID = "us-east-1_testpool"
		clientID   = "client-abc"
		kid        = "test-kid-1"
		nonce      = "expected-nonce"
	)

	var mockServer *httptest.Server
	mockServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/" + userPoolID + "/.well-known/jwks.json":
			eBytes := big.NewInt(int64(privateKey.PublicKey.E)).Bytes()
			resp := jwksResponse{
				Keys: []jwkKey{
					{
						Kty: "RSA",
						Kid: kid,
						Use: "sig",
						Alg: "RS256",
						N:   base64.RawURLEncoding.EncodeToString(privateKey.PublicKey.N.Bytes()),
						E:   base64.RawURLEncoding.EncodeToString(eBytes),
					},
				},
			}
			_ = json.NewEncoder(w).Encode(resp)

		case "/oauth2/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if r.Form.Get("code") != "auth-code-999" || r.Form.Get("code_verifier") != "verifier-123" {
				http.Error(w, "invalid code or verifier", http.StatusBadRequest)
				return
			}
			idToken := signTestJWT(t, privateKey, kid, idTokenClaims{
				Sub:           "user-1",
				Email:         "user@example.com",
				Name:          "Test User",
				EmailVerified: true,
				Aud:           clientID,
				Iss:           mockServer.URL + "/" + userPoolID,
				Exp:           time.Now().Add(time.Hour).Unix(),
				Nonce:         nonce,
				TokenUse:      "id",
			})
			_ = json.NewEncoder(w).Encode(TokenResponse{
				IDToken:      idToken,
				AccessToken:  "access-token-123",
				RefreshToken: "refresh-token-123",
				ExpiresIn:    3600,
				TokenType:    "Bearer",
			})

		default:
			http.NotFound(w, r)
		}
	}))
	defer mockServer.Close()

	cfg := config.Config{
		FrontendURL:           "http://localhost:3000",
		BackendURL:            "http://localhost:8080",
		CognitoRegion:         "us-east-1",
		CognitoUserPoolID:     userPoolID,
		CognitoClientID:       clientID,
		CognitoDomain:         mockServer.URL,
		CognitoInternalDomain: mockServer.URL,
		CognitoEndpoint:       mockServer.URL,
		CognitoRedirectURI:    "http://localhost:8080/auth/callback",
		CognitoLogoutURI:      "http://localhost:3000",
	}

	cognitoClient := NewCognitoClient(cfg, mockServer.Client())
	verifier := NewJWKSVerifier(cfg, mockServer.Client())
	handler := NewHandler(cfg, cognitoClient, verifier)

	req := httptest.NewRequest(http.MethodGet, "/auth/callback?code=auth-code-999&state=state-xyz", nil)
	req.AddCookie(&http.Cookie{Name: cookieOAuthState, Value: "state-xyz"})
	req.AddCookie(&http.Cookie{Name: cookieOAuthVerif, Value: "verifier-123"})
	req.AddCookie(&http.Cookie{Name: cookieOAuthNonce, Value: nonce})

	rec := httptest.NewRecorder()
	handler.HandleCallback(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "http://localhost:3000/drive" {
		t.Fatalf("expected redirect to http://localhost:3000/drive, got %q", loc)
	}

	var idCookie *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == cookieIDToken {
			idCookie = c
		}
	}
	if idCookie == nil || idCookie.Value == "" {
		t.Fatalf("expected %s cookie to be set", cookieIDToken)
	}

	user, err := verifier.VerifyIDToken(context.Background(), idCookie.Value, nonce)
	if err != nil {
		t.Fatalf("expected verified ID token, got error: %v", err)
	}
	if user.Email != "user@example.com" || user.Name != "Test User" {
		t.Fatalf("unexpected user claims: %+v", user)
	}
}

func signTestJWT(t *testing.T, key *rsa.PrivateKey, kid string, claims idTokenClaims) string {
	t.Helper()
	headerBytes, _ := json.Marshal(jwtHeader{Alg: "RS256", Kid: kid, Typ: "JWT"})
	claimsBytes, _ := json.Marshal(claims)

	signingInput := base64.RawURLEncoding.EncodeToString(headerBytes) + "." + base64.RawURLEncoding.EncodeToString(claimsBytes)
	digest := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatalf("signing test JWT: %v", err)
	}

	return strings.Join([]string{
		base64.RawURLEncoding.EncodeToString(headerBytes),
		base64.RawURLEncoding.EncodeToString(claimsBytes),
		base64.RawURLEncoding.EncodeToString(sig),
	}, ".")
}
