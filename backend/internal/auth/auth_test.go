package auth

import (
	"bytes"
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
	"sync"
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
	env := newMockAuthEnv(t)
	defer env.Close()

	const nonce = "expected-nonce"
	env.onTokenExchange = func() idTokenClaims {
		return idTokenClaims{
			Sub:           "user-1",
			Email:         "user@example.com",
			Name:          "Test User",
			EmailVerified: true,
			Aud:           env.clientID,
			Iss:           env.server.URL + "/" + env.userPoolID,
			Exp:           time.Now().Add(time.Hour).Unix(),
			Nonce:         nonce,
			TokenUse:      "id",
		}
	}

	req := httptest.NewRequest(http.MethodGet, "/auth/callback?code=auth-code-999&state=state-xyz", nil)
	req.AddCookie(&http.Cookie{Name: cookieOAuthState, Value: "state-xyz"})
	req.AddCookie(&http.Cookie{Name: cookieOAuthVerif, Value: "verifier-123"})
	req.AddCookie(&http.Cookie{Name: cookieOAuthNonce, Value: nonce})

	rec := httptest.NewRecorder()
	env.handler.HandleCallback(rec, req)

	if rec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect, got %d", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "http://localhost:3000/drive" {
		t.Fatalf("expected redirect to http://localhost:3000/drive, got %q", loc)
	}

	idCookie := findCookie(rec.Result().Cookies(), cookieIDToken)
	if idCookie == nil || idCookie.Value == "" {
		t.Fatalf("expected %s cookie to be set", cookieIDToken)
	}

	user, err := env.verifier.VerifyIDToken(context.Background(), idCookie.Value, nonce)
	if err != nil {
		t.Fatalf("expected verified ID token, got error: %v", err)
	}
	if user.Email != "user@example.com" || user.Name != "Test User" {
		t.Fatalf("unexpected user claims: %+v", user)
	}
}

func TestPasswordRegisterConfirmAndLoginFlow(t *testing.T) {
	env := newMockAuthEnv(t)
	defer env.Close()

	// 1. Register new email/password user -> requires email confirmation
	regReq := newJSONPostRequest("/auth/register", map[string]string{
		"name":     "Alice Dev",
		"email":    "Alice@Example.com",
		"password": "Password123",
	})
	regRec := httptest.NewRecorder()
	env.handler.HandleRegister(regRec, regReq)

	if regRec.Code != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d: %s", regRec.Code, regRec.Body.String())
	}
	var regResp map[string]any
	_ = json.Unmarshal(regRec.Body.Bytes(), &regResp)
	if regResp["requiresConfirmation"] != true {
		t.Fatalf("expected requiresConfirmation=true, got %+v", regResp)
	}

	// 2. Attempting to log in before confirming returns 403 email_not_verified
	loginUnconfirmedReq := newJSONPostRequest("/auth/login/password", map[string]string{
		"email":    "alice@example.com",
		"password": "Password123",
	})
	loginUnconfirmedRec := httptest.NewRecorder()
	env.handler.HandlePasswordLogin(loginUnconfirmedRec, loginUnconfirmedReq)
	if loginUnconfirmedRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for unconfirmed user, got %d: %s", loginUnconfirmedRec.Code, loginUnconfirmedRec.Body.String())
	}

	// 3. Confirm signup code
	confirmReq := newJSONPostRequest("/auth/confirm", map[string]string{
		"email": "alice@example.com",
		"code":  "123456",
	})
	confirmRec := httptest.NewRecorder()
	env.handler.HandleConfirmSignUp(confirmRec, confirmReq)
	if confirmRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on confirm, got %d: %s", confirmRec.Code, confirmRec.Body.String())
	}

	// 4. Wrong password returns generic 401 invalid_credentials
	badLoginReq := newJSONPostRequest("/auth/login/password", map[string]string{
		"email":    "alice@example.com",
		"password": "WrongPassword1",
	})
	badLoginRec := httptest.NewRecorder()
	env.handler.HandlePasswordLogin(badLoginRec, badLoginReq)
	if badLoginRec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong password, got %d", badLoginRec.Code)
	}

	// 5. Correct password succeeds and sets HttpOnly session cookies
	goodLoginReq := newJSONPostRequest("/auth/login/password", map[string]string{
		"email":    "alice@example.com",
		"password": "Password123",
	})
	goodLoginRec := httptest.NewRecorder()
	env.handler.HandlePasswordLogin(goodLoginRec, goodLoginReq)
	if goodLoginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on login, got %d: %s", goodLoginRec.Code, goodLoginRec.Body.String())
	}
	if findCookie(goodLoginRec.Result().Cookies(), cookieIDToken) == nil {
		t.Fatalf("expected %s cookie to be set after password login", cookieIDToken)
	}
}

func TestRegisterExistingOAuthEmailRequiresOAuthFirst(t *testing.T) {
	env := newMockAuthEnv(t)
	defer env.Close()

	env.seedUser(mockCognitoUser{
		Username:      "Google_109283",
		UserStatus:    "EXTERNAL_PROVIDER",
		Email:         "oauthuser@gmail.com",
		Name:          "OAuth User",
		EmailVerified: true,
		Identities: []CognitoIdentity{
			{ProviderName: "Google", ProviderType: "Google", UserID: "109283"},
		},
	})

	req := newJSONPostRequest("/auth/register", map[string]string{
		"email":    "oauthuser@gmail.com",
		"password": "AttackerPassword1",
	})
	rec := httptest.NewRecorder()
	env.handler.HandleRegister(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409 Conflict for existing OAuth email, got %d: %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp["code"] != "oauth_account_exists" {
		t.Fatalf("expected code=oauth_account_exists, got %+v", resp)
	}
	if resp["provider"] != "Google" {
		t.Fatalf("expected provider=Google, got %+v", resp)
	}

	// Ensure no native password user was created from the unauthenticated register request.
	if env.hasConfirmedNative("oauthuser@gmail.com") {
		t.Fatalf("password user must NOT be created before OAuth authentication")
	}
}

func TestSecureOAuthFirstPasswordSetupFlowAndReplayProtection(t *testing.T) {
	env := newMockAuthEnv(t)
	defer env.Close()

	const (
		nonce         = "nonce-setup-1"
		oauthSub      = "google-sub-uuid-1"
		oauthEmail    = "oauthuser@gmail.com"
		oauthUsername = "Google_109283"
	)

	env.seedUser(mockCognitoUser{
		Username:      oauthUsername,
		UserStatus:    "EXTERNAL_PROVIDER",
		Email:         oauthEmail,
		Name:          "OAuth User",
		Picture:       "https://example.com/pic.jpg",
		EmailVerified: true,
		Identities: []CognitoIdentity{
			{ProviderName: "Google", ProviderType: "Google", UserID: "109283"},
		},
	})

	env.onTokenExchange = func() idTokenClaims {
		return idTokenClaims{
			Sub:             oauthSub,
			Email:           oauthEmail,
			Name:            "OAuth User",
			Picture:         "https://example.com/pic.jpg",
			EmailVerified:   true,
			CognitoUsername: oauthUsername,
			Identities: []CognitoIdentity{
				{ProviderName: "Google", ProviderType: "Google", UserID: "109283"},
			},
			Aud:      env.clientID,
			Iss:      env.server.URL + "/" + env.userPoolID,
			Exp:      time.Now().Add(time.Hour).Unix(),
			Nonce:    nonce,
			TokenUse: "id",
		}
	}

	// 1. Start OAuth login with intent=set_password
	loginReq := httptest.NewRequest(http.MethodGet, "/auth/login?intent=set_password", nil)
	loginRec := httptest.NewRecorder()
	env.handler.HandleLogin(loginRec, loginReq)
	if loginRec.Code != http.StatusFound {
		t.Fatalf("expected 302 from HandleLogin, got %d", loginRec.Code)
	}
	intentCookie := findCookie(loginRec.Result().Cookies(), cookieOAuthIntent)
	if intentCookie == nil || intentCookie.Value != intentSetPassword {
		t.Fatalf("expected %s=%s cookie", cookieOAuthIntent, intentSetPassword)
	}

	// 2. Complete OAuth callback -> mints single-use setup token & redirects to /set-password
	cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=auth-code-999&state=state-xyz", nil)
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthState, Value: "state-xyz"})
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthVerif, Value: "verifier-123"})
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthNonce, Value: nonce})
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthIntent, Value: intentSetPassword})

	cbRec := httptest.NewRecorder()
	env.handler.HandleCallback(cbRec, cbReq)
	if cbRec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect, got %d", cbRec.Code)
	}
	if loc := cbRec.Header().Get("Location"); loc != "http://localhost:3000/set-password" {
		t.Fatalf("expected redirect to /set-password, got %q", loc)
	}

	idCookie := findCookie(cbRec.Result().Cookies(), cookieIDToken)
	setupCookie := findCookie(cbRec.Result().Cookies(), cookieSetPasswordToken)
	if idCookie == nil || setupCookie == nil || setupCookie.Value == "" {
		t.Fatalf("expected both session and %s cookies to be issued", cookieSetPasswordToken)
	}

	// 3. Direct setup attempt WITHOUT the fresh OAuth step-up cookie must be rejected (403)
	noTokenReq := newJSONPostRequest("/auth/password/setup", map[string]string{
		"password": "NewPassword123",
	})
	noTokenReq.AddCookie(idCookie)
	noTokenRec := httptest.NewRecorder()
	env.handler.HandlePasswordSetup(noTokenRec, noTokenReq)
	if noTokenRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 without step-up cookie, got %d", noTokenRec.Code)
	}

	// 4. Cross-origin CSRF attempt must be rejected (403)
	csrfReq := newJSONPostRequest("/auth/password/setup", map[string]string{
		"password": "NewPassword123",
	})
	csrfReq.Header.Set("Origin", "https://evil.example.com")
	csrfReq.AddCookie(idCookie)
	csrfReq.AddCookie(setupCookie)
	csrfRec := httptest.NewRecorder()
	env.handler.HandlePasswordSetup(csrfRec, csrfReq)
	if csrfRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on untrusted Origin, got %d", csrfRec.Code)
	}

	// 5. Status check confirms allowed=true
	statusReq := httptest.NewRequest(http.MethodGet, "/auth/password/setup/status", nil)
	statusReq.AddCookie(idCookie)
	statusReq.AddCookie(setupCookie)
	statusRec := httptest.NewRecorder()
	env.handler.HandlePasswordSetupStatus(statusRec, statusReq)
	if statusRec.Code != http.StatusOK {
		t.Fatalf("expected 200 from status endpoint, got %d", statusRec.Code)
	}
	var statusResp map[string]any
	_ = json.Unmarshal(statusRec.Body.Bytes(), &statusResp)
	if statusResp["allowed"] != true || statusResp["email"] != oauthEmail {
		t.Fatalf("unexpected setup status response: %+v", statusResp)
	}

	// 6. Weak password returns 400 WITHOUT burning the step-up token
	weakReq := newJSONPostRequest("/auth/password/setup", map[string]string{
		"password": "weak",
	})
	weakReq.AddCookie(idCookie)
	weakReq.AddCookie(setupCookie)
	weakRec := httptest.NewRecorder()
	env.handler.HandlePasswordSetup(weakRec, weakReq)
	if weakRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for weak password, got %d", weakRec.Code)
	}

	// 7. Valid password succeeds: creates native user, links Google provider, rotates session
	setupReq := newJSONPostRequest("/auth/password/setup", map[string]string{
		"password": "StrongPassword123",
	})
	setupReq.AddCookie(idCookie)
	setupReq.AddCookie(setupCookie)
	setupRec := httptest.NewRecorder()
	env.handler.HandlePasswordSetup(setupRec, setupReq)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK on password setup, got %d: %s", setupRec.Code, setupRec.Body.String())
	}

	if !env.hasConfirmedNative(oauthEmail) {
		t.Fatalf("expected confirmed native password user to be created")
	}
	if !env.isLinked("Google", "109283", oauthEmail) {
		t.Fatalf("expected Google provider to be linked to native user %s", oauthEmail)
	}

	// 8. Replaying the same step-up token MUST fail (single-use)
	replayReq := newJSONPostRequest("/auth/password/setup", map[string]string{
		"password": "AnotherPassword123",
	})
	replayReq.AddCookie(idCookie)
	replayReq.AddCookie(setupCookie)
	replayRec := httptest.NewRecorder()
	env.handler.HandlePasswordSetup(replayRec, replayReq)
	if replayRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 on step-up token replay, got %d", replayRec.Code)
	}

	// 9. Logging in with the newly created email & password succeeds
	pwLoginReq := newJSONPostRequest("/auth/login/password", map[string]string{
		"email":    oauthEmail,
		"password": "StrongPassword123",
	})
	pwLoginRec := httptest.NewRecorder()
	env.handler.HandlePasswordLogin(pwLoginRec, pwLoginReq)
	if pwLoginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK logging in with newly created password, got %d: %s", pwLoginRec.Code, pwLoginRec.Body.String())
	}
}

func TestExistingPasswordUserCanSignInWithOAuthAndLinksSafely(t *testing.T) {
	env := newMockAuthEnv(t)
	defer env.Close()

	const (
		email = "existing@example.com"
		nonce = "nonce-link-1"
	)

	// Existing confirmed native password user + duplicate external user created during OAuth (LocalStack scenario)
	env.seedUser(mockCognitoUser{
		Username:      email,
		UserStatus:    "CONFIRMED",
		Email:         email,
		Password:      "NativePass123",
		EmailVerified: true,
	})
	env.seedUser(mockCognitoUser{
		Username:      "Google_555666",
		UserStatus:    "EXTERNAL_PROVIDER",
		Email:         email,
		Name:          "Existing User",
		EmailVerified: true,
		Identities: []CognitoIdentity{
			{ProviderName: "Google", ProviderType: "Google", UserID: "555666"},
		},
	})

	env.onTokenExchange = func() idTokenClaims {
		return idTokenClaims{
			Sub:             "ext-sub-1",
			Email:           email,
			Name:            "Existing User",
			EmailVerified:   true,
			CognitoUsername: "Google_555666",
			Identities: []CognitoIdentity{
				{ProviderName: "Google", ProviderType: "Google", UserID: "555666"},
			},
			Aud:      env.clientID,
			Iss:      env.server.URL + "/" + env.userPoolID,
			Exp:      time.Now().Add(time.Hour).Unix(),
			Nonce:    nonce,
			TokenUse: "id",
		}
	}

	cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=auth-code-999&state=state-xyz", nil)
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthState, Value: "state-xyz"})
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthVerif, Value: "verifier-123"})
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthNonce, Value: nonce})

	cbRec := httptest.NewRecorder()
	env.handler.HandleCallback(cbRec, cbReq)

	if cbRec.Code != http.StatusFound || cbRec.Header().Get("Location") != "http://localhost:3000/drive" {
		t.Fatalf("expected 302 redirect to /drive, got %d -> %s", cbRec.Code, cbRec.Header().Get("Location"))
	}
	if !env.isLinked("Google", "555666", email) {
		t.Fatalf("expected Google_555666 to be linked onto existing confirmed native user %s", email)
	}
}

func TestCallbackDeletesUnconfirmedSquatterOnVerifiedOAuthLogin(t *testing.T) {
	env := newMockAuthEnv(t)
	defer env.Close()

	const (
		email = "victim@gmail.com"
		nonce = "nonce-squat-1"
	)

	// Attacker created an UNCONFIRMED password user before victim logged in with Google
	env.seedUser(mockCognitoUser{
		Username:      email,
		UserStatus:    "UNCONFIRMED",
		Email:         email,
		Password:      "AttackerPass1",
		EmailVerified: false,
	})
	env.seedUser(mockCognitoUser{
		Username:      "Google_777888",
		UserStatus:    "EXTERNAL_PROVIDER",
		Email:         email,
		EmailVerified: true,
		Identities: []CognitoIdentity{
			{ProviderName: "Google", ProviderType: "Google", UserID: "777888"},
		},
	})

	env.onTokenExchange = func() idTokenClaims {
		return idTokenClaims{
			Sub:             "victim-sub",
			Email:           email,
			EmailVerified:   true,
			CognitoUsername: "Google_777888",
			Identities: []CognitoIdentity{
				{ProviderName: "Google", ProviderType: "Google", UserID: "777888"},
			},
			Aud:      env.clientID,
			Iss:      env.server.URL + "/" + env.userPoolID,
			Exp:      time.Now().Add(time.Hour).Unix(),
			Nonce:    nonce,
			TokenUse: "id",
		}
	}

	cbReq := httptest.NewRequest(http.MethodGet, "/auth/callback?code=auth-code-999&state=state-xyz", nil)
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthState, Value: "state-xyz"})
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthVerif, Value: "verifier-123"})
	cbReq.AddCookie(&http.Cookie{Name: cookieOAuthNonce, Value: nonce})

	cbRec := httptest.NewRecorder()
	env.handler.HandleCallback(cbRec, cbReq)

	if cbRec.Code != http.StatusFound {
		t.Fatalf("expected 302 redirect, got %d", cbRec.Code)
	}
	if env.userExists(email) {
		t.Fatalf("unconfirmed squatter user %s must be deleted on verified OAuth login", email)
	}
}

func TestCallbackAutoRetriesOnceOnCognitoPreSignUpLinkRace(t *testing.T) {
	env := newMockAuthEnv(t)
	defer env.Close()

	// First attempt returns Cognito's "Already found an entry for username" error -> retries once
	req1 := httptest.NewRequest(
		http.MethodGet,
		"/auth/callback?error=invalid_request&error_description=Already+found+an+entry+for+username+Google_123",
		nil,
	)
	req1.AddCookie(&http.Cookie{Name: cookieOAuthProvider, Value: "Google"})
	rec1 := httptest.NewRecorder()
	env.handler.HandleCallback(rec1, req1)

	if rec1.Code != http.StatusFound {
		t.Fatalf("expected 302 retry redirect, got %d", rec1.Code)
	}
	if loc := rec1.Header().Get("Location"); loc != "/auth/login?provider=Google" {
		t.Fatalf("expected automatic retry to /auth/login?provider=Google, got %q", loc)
	}
	retryCookie := findCookie(rec1.Result().Cookies(), cookieOAuthLinkRetry)
	if retryCookie == nil || retryCookie.Value != "1" {
		t.Fatalf("expected %s=1 cookie to prevent retry loops", cookieOAuthLinkRetry)
	}

	// Second attempt with retry cookie already set must NOT loop -> redirects to frontend error
	req2 := httptest.NewRequest(
		http.MethodGet,
		"/auth/callback?error=invalid_request&error_description=Already+found+an+entry+for+username+Google_123",
		nil,
	)
	req2.AddCookie(&http.Cookie{Name: cookieOAuthLinkRetry, Value: "1"})
	rec2 := httptest.NewRecorder()
	env.handler.HandleCallback(rec2, req2)

	if loc := rec2.Header().Get("Location"); !strings.HasPrefix(loc, "http://localhost:3000/?") {
		t.Fatalf("expected frontend error redirect when retry already attempted, got %q", loc)
	}
}

func TestSigV4SigningAddsExpectedAuthorizationHeader(t *testing.T) {
	body := []byte(`{"UserPoolId":"us-east-1_test"}`)
	req := httptest.NewRequest(http.MethodPost, "https://cognito-idp.us-east-1.amazonaws.com/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "AWSCognitoIdentityProviderService.ListUsers")

	fixedTime := time.Date(2026, 12, 20, 15, 0, 0, 0, time.UTC)
	signAWSRequest(req, body, "us-east-1", "cognito-idp", awsCredentials{
		AccessKeyID:     "AKIAEXAMPLE",
		SecretAccessKey: "secret-example",
	}, fixedTime)

	authHeader := req.Header.Get("Authorization")
	if !strings.HasPrefix(authHeader, "AWS4-HMAC-SHA256 Credential=AKIAEXAMPLE/20261220/us-east-1/cognito-idp/aws4_request, ") {
		t.Fatalf("unexpected Authorization header: %q", authHeader)
	}
	if !strings.Contains(authHeader, "SignedHeaders=content-type;host;x-amz-date;x-amz-target, Signature=") {
		t.Fatalf("missing signed headers/signature in %q", authHeader)
	}
	if got := req.Header.Get("X-Amz-Date"); got != "20261220T150000Z" {
		t.Fatalf("unexpected X-Amz-Date: %q", got)
	}
}

func TestForgotResetChangePasswordAndGlobalSignOut(t *testing.T) {
	env := newMockAuthEnv(t)
	defer env.Close()

	env.seedUser(mockCognitoUser{
		Username:      "bob@example.com",
		UserStatus:    "CONFIRMED",
		Email:         "bob@example.com",
		Password:      "OldPassword1",
		EmailVerified: true,
	})

	// 1. Forgot password returns generic 200 even for non-existent email
	forgotMissing := newJSONPostRequest("/auth/password/forgot", map[string]string{
		"email": "nobody@example.com",
	})
	forgotMissingRec := httptest.NewRecorder()
	env.handler.HandleForgotPassword(forgotMissingRec, forgotMissing)
	if forgotMissingRec.Code != http.StatusOK {
		t.Fatalf("expected generic 200 on forgot password, got %d", forgotMissingRec.Code)
	}

	forgotReq := newJSONPostRequest("/auth/password/forgot", map[string]string{
		"email": "bob@example.com",
	})
	forgotRec := httptest.NewRecorder()
	env.handler.HandleForgotPassword(forgotRec, forgotReq)
	if forgotRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on forgot password, got %d", forgotRec.Code)
	}

	// 2. Confirm reset with code updates password
	resetReq := newJSONPostRequest("/auth/password/reset", map[string]string{
		"email":       "bob@example.com",
		"code":        "654321",
		"newPassword": "ResetPassword1",
	})
	resetRec := httptest.NewRecorder()
	env.handler.HandleResetPassword(resetRec, resetReq)
	if resetRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on reset password, got %d: %s", resetRec.Code, resetRec.Body.String())
	}

	// 3. Login with the reset password
	loginReq := newJSONPostRequest("/auth/login/password", map[string]string{
		"email":    "bob@example.com",
		"password": "ResetPassword1",
	})
	loginRec := httptest.NewRecorder()
	env.handler.HandlePasswordLogin(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 logging in with reset password, got %d", loginRec.Code)
	}
	idCookie := findCookie(loginRec.Result().Cookies(), cookieIDToken)
	accessCookie := findCookie(loginRec.Result().Cookies(), cookieAccessToken)

	// 4. Authenticated change password succeeds
	changeReq := newJSONPostRequest("/auth/password/change", map[string]string{
		"currentPassword": "ResetPassword1",
		"newPassword":     "FinalPassword1",
	})
	changeReq.AddCookie(idCookie)
	changeReq.AddCookie(accessCookie)
	changeRec := httptest.NewRecorder()
	env.handler.HandleChangePassword(changeRec, changeReq)
	if changeRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on change password, got %d: %s", changeRec.Code, changeRec.Body.String())
	}

	// 5. Logout triggers GlobalSignOut and clears session cookies
	logoutReq := httptest.NewRequest(http.MethodPost, "/auth/logout", nil)
	logoutReq.AddCookie(accessCookie)
	logoutRec := httptest.NewRecorder()
	env.handler.HandleLogout(logoutRec, logoutReq)
	if logoutRec.Code != http.StatusFound {
		t.Fatalf("expected 302 on logout, got %d", logoutRec.Code)
	}
	if !env.globalSignedOut {
		t.Fatalf("expected GlobalSignOut to be called on logout")
	}
}

// --- Test Harness ---

type mockCognitoUser struct {
	Username      string
	UserStatus    string
	Email         string
	Name          string
	Picture       string
	Password      string
	EmailVerified bool
	Identities    []CognitoIdentity
}

type mockAuthEnv struct {
	t          *testing.T
	privateKey *rsa.PrivateKey
	userPoolID string
	clientID   string
	kid        string
	server     *httptest.Server
	client     *CognitoClient
	verifier   *JWKSVerifier
	handler    *Handler

	mu              sync.Mutex
	users           map[string]*mockCognitoUser
	links           map[string]string // "ProviderName:ProviderUserID" -> nativeUsername
	globalSignedOut bool
	onTokenExchange func() idTokenClaims
}

func newMockAuthEnv(t *testing.T) *mockAuthEnv {
	t.Helper()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("generating RSA key: %v", err)
	}

	env := &mockAuthEnv{
		t:          t,
		privateKey: privateKey,
		userPoolID: "us-east-1_testpool",
		clientID:   "client-abc",
		kid:        "test-kid-1",
		users:      make(map[string]*mockCognitoUser),
		links:      make(map[string]string),
	}

	env.server = httptest.NewServer(http.HandlerFunc(env.serveHTTP))

	cfg := config.Config{
		FrontendURL:           "http://localhost:3000",
		BackendURL:            "http://localhost:8080",
		CognitoRegion:         "us-east-1",
		CognitoUserPoolID:     env.userPoolID,
		CognitoClientID:       env.clientID,
		CognitoDomain:         env.server.URL,
		CognitoInternalDomain: env.server.URL,
		CognitoEndpoint:       env.server.URL,
		CognitoIdentityProv:   "Google",
		CognitoOAuthScopes:    "openid email profile",
		CognitoRedirectURI:    "http://localhost:8080/auth/callback",
		CognitoLogoutURI:      "http://localhost:3000",
		AWSAccessKeyID:        "test",
		AWSSecretAccessKey:    "test",
	}

	env.client = NewCognitoClient(cfg, env.server.Client())
	env.verifier = NewJWKSVerifier(cfg, env.server.Client())
	env.handler = NewHandler(cfg, env.client, env.verifier)
	return env
}

func (e *mockAuthEnv) Close() {
	e.server.Close()
}

func (e *mockAuthEnv) seedUser(u mockCognitoUser) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cp := u
	e.users[u.Username] = &cp
}

func (e *mockAuthEnv) hasConfirmedNative(email string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, u := range e.users {
		if normalizeEmail(u.Email) == normalizeEmail(email) && u.UserStatus == "CONFIRMED" {
			return true
		}
	}
	return false
}

func (e *mockAuthEnv) userExists(username string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	_, ok := e.users[username]
	return ok
}

func (e *mockAuthEnv) isLinked(providerName, providerUserID, expectedUsername string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.links[providerName+":"+providerUserID] == expectedUsername
}

func (e *mockAuthEnv) serveHTTP(w http.ResponseWriter, r *http.Request) {
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		e.handleCognitoIDP(w, r, strings.TrimPrefix(target, "AWSCognitoIdentityProviderService."))
		return
	}

	switch r.URL.Path {
	case "/" + e.userPoolID + "/.well-known/jwks.json":
		eBytes := big.NewInt(int64(e.privateKey.PublicKey.E)).Bytes()
		resp := jwksResponse{
			Keys: []jwkKey{
				{
					Kty: "RSA",
					Kid: e.kid,
					Use: "sig",
					Alg: "RS256",
					N:   base64.RawURLEncoding.EncodeToString(e.privateKey.PublicKey.N.Bytes()),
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
		var claims idTokenClaims
		if e.onTokenExchange != nil {
			claims = e.onTokenExchange()
		}
		idToken := signTestJWT(e.t, e.privateKey, e.kid, claims)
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
}

func (e *mockAuthEnv) handleCognitoIDP(w http.ResponseWriter, r *http.Request, action string) {
	var body map[string]any
	_ = json.NewDecoder(r.Body).Decode(&body)

	e.mu.Lock()
	defer e.mu.Unlock()

	switch action {
	case "ListUsers":
		filter, _ := body["Filter"].(string)
		var out []CognitoUserRecord
		for _, u := range e.users {
			if filter != "" && !strings.Contains(filter, `"`+normalizeEmail(u.Email)+`"`) {
				continue
			}
			attrs := []CognitoAttribute{
				{Name: "email", Value: u.Email},
				{Name: "email_verified", Value: boolStr(u.EmailVerified)},
			}
			if u.Name != "" {
				attrs = append(attrs, CognitoAttribute{Name: "name", Value: u.Name})
			}
			if u.Picture != "" {
				attrs = append(attrs, CognitoAttribute{Name: "picture", Value: u.Picture})
			}
			if len(u.Identities) > 0 {
				raw, _ := json.Marshal(u.Identities)
				attrs = append(attrs, CognitoAttribute{Name: "identities", Value: string(raw)})
			}
			out = append(out, CognitoUserRecord{
				Username:   u.Username,
				UserStatus: u.UserStatus,
				Enabled:    true,
				Attributes: attrs,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"Users": out})

	case "SignUp":
		username, _ := body["Username"].(string)
		password, _ := body["Password"].(string)
		if _, exists := e.users[username]; exists {
			writeMockCognitoError(w, "UsernameExistsException", "User already exists")
			return
		}
		e.users[username] = &mockCognitoUser{
			Username:   username,
			UserStatus: "UNCONFIRMED",
			Email:      normalizeEmail(username),
			Password:   password,
		}
		_ = json.NewEncoder(w).Encode(SignUpResult{UserConfirmed: false, UserSub: "sub-" + username})

	case "ConfirmSignUp":
		username, _ := body["Username"].(string)
		code, _ := body["ConfirmationCode"].(string)
		u, ok := e.users[username]
		if !ok || code != "123456" {
			writeMockCognitoError(w, "CodeMismatchException", "Invalid verification code")
			return
		}
		u.UserStatus = "CONFIRMED"
		u.EmailVerified = true
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "InitiateAuth":
		params, _ := body["AuthParameters"].(map[string]any)
		username, _ := params["USERNAME"].(string)
		password, _ := params["PASSWORD"].(string)
		u, ok := e.users[username]
		if !ok {
			writeMockCognitoError(w, "NotAuthorizedException", "Incorrect username or password.")
			return
		}
		if u.UserStatus == "UNCONFIRMED" {
			writeMockCognitoError(w, "UserNotConfirmedException", "User is not confirmed.")
			return
		}
		if u.Password != password {
			writeMockCognitoError(w, "NotAuthorizedException", "Incorrect username or password.")
			return
		}
		idToken := signTestJWT(e.t, e.privateKey, e.kid, idTokenClaims{
			Sub:             "native-sub-" + u.Username,
			Email:           u.Email,
			Name:            u.Name,
			Picture:         u.Picture,
			EmailVerified:   u.EmailVerified,
			CognitoUsername: u.Username,
			Identities:      u.Identities,
			Aud:             e.clientID,
			Iss:             e.server.URL + "/" + e.userPoolID,
			Exp:             time.Now().Add(time.Hour).Unix(),
			TokenUse:        "id",
		})
		_ = json.NewEncoder(w).Encode(map[string]any{
			"AuthenticationResult": map[string]any{
				"IdToken":      idToken,
				"AccessToken":  "native-access-token",
				"RefreshToken": "native-refresh-token",
				"ExpiresIn":    3600,
				"TokenType":    "Bearer",
			},
		})

	case "AdminCreateUser":
		username, _ := body["Username"].(string)
		if _, exists := e.users[username]; exists {
			writeMockCognitoError(w, "UsernameExistsException", "User already exists")
			return
		}
		u := &mockCognitoUser{
			Username:      username,
			UserStatus:    "FORCE_CHANGE_PASSWORD",
			Email:         normalizeEmail(username),
			EmailVerified: true,
		}
		if rawAttrs, ok := body["UserAttributes"].([]any); ok {
			for _, item := range rawAttrs {
				m, _ := item.(map[string]any)
				name, _ := m["Name"].(string)
				val, _ := m["Value"].(string)
				switch name {
				case "name":
					u.Name = val
				case "picture":
					u.Picture = val
				case "email":
					u.Email = normalizeEmail(val)
				}
			}
		}
		e.users[username] = u
		_ = json.NewEncoder(w).Encode(map[string]any{
			"User": CognitoUserRecord{Username: username, UserStatus: u.UserStatus, Enabled: true},
		})

	case "AdminSetUserPassword":
		username, _ := body["Username"].(string)
		password, _ := body["Password"].(string)
		u, ok := e.users[username]
		if !ok {
			writeMockCognitoError(w, "UserNotFoundException", "User not found")
			return
		}
		u.Password = password
		u.UserStatus = "CONFIRMED"
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "AdminDeleteUser":
		username, _ := body["Username"].(string)
		delete(e.users, username)
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "AdminDisableProviderForUser":
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "AdminLinkProviderForUser":
		dest, _ := body["DestinationUser"].(map[string]any)
		src, _ := body["SourceUser"].(map[string]any)
		destUser, _ := dest["ProviderAttributeValue"].(string)
		srcProv, _ := src["ProviderName"].(string)
		srcUID, _ := src["ProviderAttributeValue"].(string)
		e.links[srcProv+":"+srcUID] = destUser
		if u, ok := e.users[destUser]; ok {
			u.Identities = append(u.Identities, CognitoIdentity{
				ProviderName: srcProv,
				ProviderType: srcProv,
				UserID:       srcUID,
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "AdminUpdateUserAttributes":
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "ForgotPassword":
		username, _ := body["Username"].(string)
		if _, ok := e.users[username]; !ok {
			writeMockCognitoError(w, "UserNotFoundException", "User not found")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "ConfirmForgotPassword":
		username, _ := body["Username"].(string)
		code, _ := body["ConfirmationCode"].(string)
		password, _ := body["Password"].(string)
		u, ok := e.users[username]
		if !ok || code != "654321" {
			writeMockCognitoError(w, "CodeMismatchException", "Invalid reset code")
			return
		}
		u.Password = password
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "ChangePassword":
		prev, _ := body["PreviousPassword"].(string)
		next, _ := body["ProposedPassword"].(string)
		var matched *mockCognitoUser
		for _, u := range e.users {
			if u.Password == prev {
				matched = u
				break
			}
		}
		if matched == nil {
			writeMockCognitoError(w, "NotAuthorizedException", "Incorrect username or password.")
			return
		}
		matched.Password = next
		_ = json.NewEncoder(w).Encode(map[string]any{})

	case "GlobalSignOut":
		e.globalSignedOut = true
		_ = json.NewEncoder(w).Encode(map[string]any{})

	default:
		writeMockCognitoError(w, "UnknownOperationException", "Unsupported action "+action)
	}
}

func writeMockCognitoError(w http.ResponseWriter, errType, msg string) {
	w.Header().Set("Content-Type", "application/x-amz-json-1.1")
	w.WriteHeader(http.StatusBadRequest)
	_ = json.NewEncoder(w).Encode(map[string]string{
		"__type":  errType,
		"message": msg,
	})
}

func newJSONPostRequest(path string, payload any) *http.Request {
	data, _ := json.Marshal(payload)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(data))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", "http://localhost:3000")
	req.RemoteAddr = "127.0.0.1:54321"
	return req
}

func findCookie(cookies []*http.Cookie, name string) *http.Cookie {
	for _, c := range cookies {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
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
