package auth

import (
	"context"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"strings"
	"sync"
	"time"

	"cloud-drive/backend/internal/config"
)

type CognitoIdentity struct {
	UserID       string `json:"userId"`
	ProviderName string `json:"providerName"`
	ProviderType string `json:"providerType,omitempty"`
	Issuer       string `json:"issuer,omitempty"`
}

type User struct {
	Sub           string            `json:"sub"`
	Email         string            `json:"email"`
	Name          string            `json:"name,omitempty"`
	Picture       string            `json:"picture,omitempty"`
	EmailVerified bool              `json:"emailVerified"`
	Username      string            `json:"username,omitempty"`
	HasPassword   bool              `json:"hasPassword"`
	MFAEnabled    bool              `json:"mfaEnabled"`
	Providers     []string          `json:"providers,omitempty"`
	Identities    []CognitoIdentity `json:"-"`
	AuthTime      int64             `json:"-"`
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Kid string `json:"kid"`
	Typ string `json:"typ"`
}

type idTokenClaims struct {
	Sub             string            `json:"sub"`
	Email           string            `json:"email"`
	Name            string            `json:"name"`
	GivenName       string            `json:"given_name"`
	FamilyName      string            `json:"family_name"`
	Picture         string            `json:"picture"`
	EmailVerified   bool              `json:"email_verified"`
	CognitoUsername string            `json:"cognito:username"`
	Identities      []CognitoIdentity `json:"identities"`
	AuthTime        int64             `json:"auth_time"`
	Aud             string            `json:"aud"`
	Iss             string            `json:"iss"`
	Exp             int64             `json:"exp"`
	Nonce           string            `json:"nonce"`
	TokenUse        string            `json:"token_use"`
}

type jwkKey struct {
	Kty string `json:"kty"`
	Kid string `json:"kid"`
	Use string `json:"use"`
	Alg string `json:"alg"`
	N   string `json:"n"`
	E   string `json:"e"`
}

type jwksResponse struct {
	Keys []jwkKey `json:"keys"`
}

type JWKSVerifier struct {
	cfg        config.Config
	httpClient *http.Client

	mu        sync.RWMutex
	keys      map[string]*rsa.PublicKey
	fallback  *rsa.PublicKey
	expiresAt time.Time
}

func NewJWKSVerifier(cfg config.Config, httpClient *http.Client) *JWKSVerifier {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &JWKSVerifier{
		cfg:        cfg,
		httpClient: httpClient,
		keys:       make(map[string]*rsa.PublicKey),
	}
}

func (v *JWKSVerifier) jwksURL() string {
	base := v.cfg.CognitoEndpoint
	if base == "" {
		base = fmt.Sprintf("https://cognito-idp.%s.amazonaws.com", v.cfg.CognitoRegion)
	}
	return fmt.Sprintf("%s/%s/.well-known/jwks.json", base, v.cfg.CognitoUserPoolID)
}

func (v *JWKSVerifier) isAllowedIssuer(iss string) bool {
	awsIssuer := fmt.Sprintf("https://cognito-idp.%s.amazonaws.com/%s", v.cfg.CognitoRegion, v.cfg.CognitoUserPoolID)
	if iss == awsIssuer {
		return true
	}
	if v.cfg.CognitoEndpoint != "" {
		localIssuer := fmt.Sprintf("%s/%s", v.cfg.CognitoEndpoint, v.cfg.CognitoUserPoolID)
		if iss == localIssuer {
			return true
		}
	}
	return false
}

func (v *JWKSVerifier) getPublicKey(ctx context.Context, kid string) (*rsa.PublicKey, error) {
	v.mu.RLock()
	valid := time.Now().Before(v.expiresAt)
	if valid {
		if key, ok := v.keys[kid]; ok {
			v.mu.RUnlock()
			return key, nil
		}
		if kid == "" && v.fallback != nil {
			key := v.fallback
			v.mu.RUnlock()
			return key, nil
		}
	}
	v.mu.RUnlock()

	if err := v.refreshKeys(ctx); err != nil {
		return nil, err
	}

	v.mu.RLock()
	defer v.mu.RUnlock()
	if key, ok := v.keys[kid]; ok {
		return key, nil
	}
	if kid == "" && v.fallback != nil {
		return v.fallback, nil
	}
	return nil, fmt.Errorf("no matching JWKS key found for kid %q", kid)
}

func (v *JWKSVerifier) refreshKeys(ctx context.Context) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.jwksURL(), nil)
	if err != nil {
		return err
	}

	resp, err := v.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetching Cognito JWKS: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching Cognito JWKS: unexpected status %d", resp.StatusCode)
	}

	var payload jwksResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return fmt.Errorf("decoding Cognito JWKS: %w", err)
	}
	if len(payload.Keys) == 0 {
		return errors.New("Cognito JWKS response contained no keys")
	}

	parsed := make(map[string]*rsa.PublicKey, len(payload.Keys))
	var fallback *rsa.PublicKey
	for _, k := range payload.Keys {
		if k.Kty != "RSA" {
			continue
		}
		pub, err := parseRSAPublicKey(k.N, k.E)
		if err != nil {
			continue
		}
		if fallback == nil {
			fallback = pub
		}
		if k.Kid != "" {
			parsed[k.Kid] = pub
		}
	}
	if fallback == nil {
		return errors.New("Cognito JWKS response contained no valid RSA keys")
	}

	v.mu.Lock()
	v.keys = parsed
	v.fallback = fallback
	v.expiresAt = time.Now().Add(10 * time.Minute)
	v.mu.Unlock()

	return nil
}

func parseRSAPublicKey(nStr, eStr string) (*rsa.PublicKey, error) {
	nBytes, err := base64.RawURLEncoding.DecodeString(nStr)
	if err != nil {
		return nil, err
	}
	eBytes, err := base64.RawURLEncoding.DecodeString(eStr)
	if err != nil {
		return nil, err
	}
	var e int
	for _, b := range eBytes {
		e = (e << 8) | int(b)
	}
	if e <= 0 {
		return nil, errors.New("invalid RSA exponent")
	}
	return &rsa.PublicKey{
		N: new(big.Int).SetBytes(nBytes),
		E: e,
	}, nil
}

func (v *JWKSVerifier) VerifyIDToken(ctx context.Context, rawToken, expectedNonce string) (*User, error) {
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return nil, errors.New("invalid JWT format")
	}

	headerBytes, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("decoding JWT header: %w", err)
	}
	var header jwtHeader
	if err := json.Unmarshal(headerBytes, &header); err != nil {
		return nil, fmt.Errorf("parsing JWT header: %w", err)
	}
	if header.Alg != "RS256" {
		return nil, fmt.Errorf("unsupported JWT algorithm: %s", header.Alg)
	}

	claimsBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("decoding JWT claims: %w", err)
	}
	var claims idTokenClaims
	if err := json.Unmarshal(claimsBytes, &claims); err != nil {
		return nil, fmt.Errorf("parsing JWT claims: %w", err)
	}

	if claims.Exp <= time.Now().Unix() {
		return nil, errors.New("ID token expired")
	}
	if claims.Aud != v.cfg.CognitoClientID {
		return nil, errors.New("ID token audience mismatch")
	}
	if claims.TokenUse != "" && claims.TokenUse != "id" {
		return nil, fmt.Errorf("unexpected token_use: %s", claims.TokenUse)
	}
	if !v.isAllowedIssuer(claims.Iss) {
		return nil, fmt.Errorf("ID token issuer mismatch: %s", claims.Iss)
	}
	if expectedNonce != "" && claims.Nonce != "" && !safeEqual(claims.Nonce, expectedNonce) {
		return nil, errors.New("ID token nonce mismatch")
	}

	sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("decoding JWT signature: %w", err)
	}

	pubKey, err := v.getPublicKey(ctx, header.Kid)
	if err != nil {
		return nil, err
	}

	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(pubKey, crypto.SHA256, digest[:], sigBytes); err != nil {
		return nil, errors.New("invalid ID token signature")
	}

	fullName := strings.TrimSpace(claims.Name)
	if fullName == "" {
		fullName = strings.TrimSpace(strings.TrimSpace(claims.GivenName) + " " + strings.TrimSpace(claims.FamilyName))
	}

	user := &User{
		Sub:           claims.Sub,
		Email:         normalizeEmail(claims.Email),
		Name:          fullName,
		Picture:       claims.Picture,
		EmailVerified: claims.EmailVerified,
		Username:      claims.CognitoUsername,
		Identities:    claims.Identities,
		AuthTime:      claims.AuthTime,
	}
	populateUserAuthMethodsFromToken(user)
	return user, nil
}

func populateUserAuthMethodsFromToken(user *User) {
	if user == nil {
		return
	}
	isFederatedOnly := false
	providerSet := make(map[string]struct{})
	var providers []string

	for _, id := range user.Identities {
		if id.ProviderName != "" {
			if _, seen := providerSet[id.ProviderName]; !seen {
				providerSet[id.ProviderName] = struct{}{}
				providers = append(providers, id.ProviderName)
			}
			prefix := strings.ToLower(id.ProviderName) + "_"
			if strings.HasPrefix(strings.ToLower(user.Username), prefix) {
				isFederatedOnly = true
			}
		}
	}

	// If no identities claim is present or username is not a federated-only prefix,
	// default to native password capability (refined by Cognito ListUsers when available).
	if len(user.Identities) == 0 || !isFederatedOnly {
		user.HasPassword = true
		providers = append([]string{"password"}, providers...)
	}
	user.Providers = providers
}
