package auth

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"cloud-drive/backend/internal/config"
)

func TestTOTPMFAEnrollLoginChallengeAndDisableFlow(t *testing.T) {
	baseEnv := newMockAuthEnv(t)
	defer baseEnv.Close()

	var (
		mu             sync.Mutex
		password       = "StrongPass123"
		secretCode     = "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP"
		validTOTP      = "482910"
		mfaSession     = "mfa-sess-abc-123"
		tokenVerified  = false
		mfaEnabled     = false
		expectedAccess = "access-mfa-user"
	)

	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/"+baseEnv.userPoolID+"/.well-known/jwks.json" {
			baseEnv.server.Config.Handler.ServeHTTP(w, r)
			return
		}
		action := strings.TrimPrefix(r.Header.Get("X-Amz-Target"), "AWSCognitoIdentityProviderService.")
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)

		mu.Lock()
		defer mu.Unlock()

		issueAuthResult := func() map[string]any {
			idToken := signTestJWT(t, baseEnv.privateKey, baseEnv.kid, idTokenClaims{
				Sub:             "sub-mfa-1",
				Email:           "mfa@example.com",
				Name:            "MFA User",
				EmailVerified:   true,
				CognitoUsername: "mfa@example.com",
				Aud:             baseEnv.clientID,
				Iss:             srv.URL + "/" + baseEnv.userPoolID,
				Exp:             time.Now().Add(time.Hour).Unix(),
				TokenUse:        "id",
			})
			return map[string]any{
				"AuthenticationResult": map[string]any{
					"IdToken":      idToken,
					"AccessToken":  expectedAccess,
					"RefreshToken": "refresh-mfa-1",
					"ExpiresIn":    3600,
					"TokenType":    "Bearer",
				},
			}
		}

		switch action {
		case "InitiateAuth":
			params, _ := body["AuthParameters"].(map[string]any)
			if params["PASSWORD"] != password {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"__type": "NotAuthorizedException", "message": "Incorrect username or password."})
				return
			}
			if mfaEnabled {
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ChallengeName": "SOFTWARE_TOKEN_MFA",
					"Session":       mfaSession,
				})
				return
			}
			_ = json.NewEncoder(w).Encode(issueAuthResult())

		case "RespondToAuthChallenge":
			if body["Session"] != mfaSession {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"__type": "NotAuthorizedException", "message": "Invalid session"})
				return
			}
			responses, _ := body["ChallengeResponses"].(map[string]any)
			if responses["SOFTWARE_TOKEN_MFA_CODE"] != validTOTP {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"__type": "CodeMismatchException", "message": "Invalid code"})
				return
			}
			_ = json.NewEncoder(w).Encode(issueAuthResult())

		case "AssociateSoftwareToken":
			if body["AccessToken"] != expectedAccess {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"__type": "NotAuthorizedException"})
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"SecretCode": secretCode})

		case "VerifySoftwareToken":
			if body["UserCode"] != validTOTP {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"__type": "EnableSoftwareTokenMFAException", "message": "Invalid code"})
				return
			}
			tokenVerified = true
			_ = json.NewEncoder(w).Encode(map[string]any{"Status": "SUCCESS"})

		case "SetUserMFAPreference":
			settings, _ := body["SoftwareTokenMfaSettings"].(map[string]any)
			wantEnabled, _ := settings["Enabled"].(bool)
			if wantEnabled && !tokenVerified {
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]any{"__type": "InvalidParameterException"})
				return
			}
			mfaEnabled = wantEnabled
			_ = json.NewEncoder(w).Encode(map[string]any{})

		case "GetUser":
			pref := ""
			var list []string
			if mfaEnabled {
				pref = "SOFTWARE_TOKEN_MFA"
				list = []string{"SOFTWARE_TOKEN_MFA"}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Username":            "mfa@example.com",
				"PreferredMfaSetting": pref,
				"UserMFASettingList":  list,
			})

		case "ListUsers":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"Users": []map[string]any{
					{
						"Username":   "mfa@example.com",
						"UserStatus": "CONFIRMED",
						"Enabled":    true,
						"Attributes": []map[string]string{
							{"Name": "email", "Value": "mfa@example.com"},
							{"Name": "email_verified", "Value": "true"},
						},
					},
				},
			})
		}
	}))
	defer srv.Close()

	cfg := config.Config{
		FrontendURL:        "http://localhost:3000",
		BackendURL:         "http://localhost:8080",
		CognitoRegion:      "us-east-1",
		CognitoUserPoolID:  baseEnv.userPoolID,
		CognitoClientID:    baseEnv.clientID,
		CognitoDomain:      srv.URL,
		CognitoEndpoint:    srv.URL,
		AWSAccessKeyID:     "test",
		AWSSecretAccessKey: "test",
	}
	cognito := NewCognitoClient(cfg, srv.Client())
	verifier := NewJWKSVerifier(cfg, srv.Client())
	handler := NewHandler(cfg, cognito, verifier)

	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	doJSON := func(method, path string, payload any, cookies []*http.Cookie) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if payload != nil {
			_ = json.NewEncoder(&buf).Encode(payload)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Origin", "http://localhost:3000")
		if method == http.MethodPost {
			req.Header.Set("Content-Type", "application/json")
		}
		for _, c := range cookies {
			req.AddCookie(c)
		}
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		return rec
	}

	// 1. Initial password login succeeds directly before MFA is enabled
	loginRec := doJSON(http.MethodPost, "/auth/login/password", map[string]any{
		"email":    "mfa@example.com",
		"password": password,
	}, nil)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 initial login, got %d: %s", loginRec.Code, loginRec.Body.String())
	}
	sessionCookies := loginRec.Result().Cookies()

	// 2. Start MFA enrollment
	setupRec := doJSON(http.MethodPost, "/auth/mfa/setup", map[string]any{}, sessionCookies)
	if setupRec.Code != http.StatusOK {
		t.Fatalf("expected 200 mfa setup, got %d: %s", setupRec.Code, setupRec.Body.String())
	}
	var setupResp struct {
		SecretCode string `json:"secretCode"`
		OtpauthURL string `json:"otpauthUrl"`
	}
	_ = json.Unmarshal(setupRec.Body.Bytes(), &setupResp)
	if setupResp.SecretCode != secretCode || !strings.HasPrefix(setupResp.OtpauthURL, "otpauth://totp/") {
		t.Fatalf("unexpected mfa setup response: %+v", setupResp)
	}

	// 3. Invalid 6-digit code rejected during verify
	badVerify := doJSON(http.MethodPost, "/auth/mfa/verify", map[string]any{"code": "000000"}, sessionCookies)
	if badVerify.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on wrong verify code, got %d", badVerify.Code)
	}

	// 4. Valid 6-digit code activates MFA
	okVerify := doJSON(http.MethodPost, "/auth/mfa/verify", map[string]any{"code": validTOTP}, sessionCookies)
	if okVerify.Code != http.StatusOK {
		t.Fatalf("expected 200 enabling MFA, got %d: %s", okVerify.Code, okVerify.Body.String())
	}

	// 5. /auth/me now reports mfaEnabled=true
	meRec := doJSON(http.MethodGet, "/auth/me", nil, sessionCookies)
	var meResp struct {
		User User `json:"user"`
	}
	_ = json.Unmarshal(meRec.Body.Bytes(), &meResp)
	if !meResp.User.MFAEnabled {
		t.Fatalf("expected /auth/me mfaEnabled=true, got %+v", meResp.User)
	}

	// 6. Fresh login now returns mfaRequired=true and HttpOnly cd_mfa_session (NO session cookies yet)
	mfaLoginRec := doJSON(http.MethodPost, "/auth/login/password", map[string]any{
		"email":    "mfa@example.com",
		"password": password,
	}, nil)
	if mfaLoginRec.Code != http.StatusOK {
		t.Fatalf("expected 200 MFA challenge, got %d: %s", mfaLoginRec.Code, mfaLoginRec.Body.String())
	}
	var challengeResp struct {
		Authenticated bool   `json:"authenticated"`
		MFARequired   bool   `json:"mfaRequired"`
		ChallengeName string `json:"challengeName"`
	}
	_ = json.Unmarshal(mfaLoginRec.Body.Bytes(), &challengeResp)
	if challengeResp.Authenticated || !challengeResp.MFARequired || challengeResp.ChallengeName != "SOFTWARE_TOKEN_MFA" {
		t.Fatalf("unexpected MFA challenge payload: %+v", challengeResp)
	}
	mfaCookies := mfaLoginRec.Result().Cookies()
	for _, c := range mfaCookies {
		if c.Name == cookieIDToken {
			t.Fatalf("must not issue cd_id_token before MFA challenge is verified")
		}
		if c.Name == cookieMFASession && !c.HttpOnly {
			t.Fatalf("cd_mfa_session cookie must be HttpOnly")
		}
	}

	// 7. Malformed & wrong TOTP codes rejected
	badFmt := doJSON(http.MethodPost, "/auth/login/mfa", map[string]any{"code": "abc"}, mfaCookies)
	if badFmt.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on malformed TOTP code, got %d", badFmt.Code)
	}
	wrongCode := doJSON(http.MethodPost, "/auth/login/mfa", map[string]any{"code": "111111"}, mfaCookies)
	if wrongCode.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on wrong TOTP code, got %d", wrongCode.Code)
	}

	// 8. Valid TOTP code completes login and sets verified session cookies
	completeMFA := doJSON(http.MethodPost, "/auth/login/mfa", map[string]any{"code": validTOTP}, mfaCookies)
	if completeMFA.Code != http.StatusOK {
		t.Fatalf("expected 200 completing MFA login, got %d: %s", completeMFA.Code, completeMFA.Body.String())
	}
	newSessionCookies := completeMFA.Result().Cookies()
	hasIDCookie := false
	for _, c := range newSessionCookies {
		if c.Name == cookieIDToken && c.Value != "" {
			hasIDCookie = true
		}
	}
	if !hasIDCookie {
		t.Fatalf("expected cd_id_token cookie after MFA login completion")
	}

	// 9. Disabling MFA requires valid current password (and validates TOTP if supplied)
	missingPwDisable := doJSON(http.MethodPost, "/auth/mfa/disable", map[string]any{}, newSessionCookies)
	if missingPwDisable.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 disabling MFA without password, got %d", missingPwDisable.Code)
	}
	wrongPwDisable := doJSON(http.MethodPost, "/auth/mfa/disable", map[string]any{"currentPassword": "wrong"}, newSessionCookies)
	if wrongPwDisable.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 disabling MFA with wrong password, got %d", wrongPwDisable.Code)
	}
	okDisable := doJSON(http.MethodPost, "/auth/mfa/disable", map[string]any{
		"currentPassword": password,
		"code":            validTOTP,
	}, newSessionCookies)
	if okDisable.Code != http.StatusOK {
		t.Fatalf("expected 200 disabling MFA, got %d: %s", okDisable.Code, okDisable.Body.String())
	}

	// 10. Subsequent login succeeds directly without MFA challenge
	finalLogin := doJSON(http.MethodPost, "/auth/login/password", map[string]any{
		"email":    "mfa@example.com",
		"password": password,
	}, nil)
	var finalResp struct {
		Authenticated bool `json:"authenticated"`
		MFARequired   bool `json:"mfaRequired"`
	}
	_ = json.Unmarshal(finalLogin.Body.Bytes(), &finalResp)
	if !finalResp.Authenticated || finalResp.MFARequired {
		t.Fatalf("expected direct authenticated login after disabling MFA, got %+v", finalResp)
	}
}

func TestMFALoginExpiredSessionAndRateLimiting(t *testing.T) {
	cfg := config.Config{
		FrontendURL:       "http://localhost:3000",
		CognitoRegion:     "us-east-1",
		CognitoUserPoolID: "us-east-1_test",
		CognitoClientID:   "client-test",
	}
	handler := NewHandler(cfg, NewCognitoClient(cfg, nil), NewJWKSVerifier(cfg, nil))
	handler.SetRateLimiter(NewRateLimiter(2, time.Minute))

	mux := http.NewServeMux()
	handler.RegisterRoutes(mux)

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/auth/login/mfa", strings.NewReader(`{"code":"123456"}`))
		req.Header.Set("Origin", "http://localhost:3000")
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "198.51.100.10:1234"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("attempt %d: expected 401 without MFA cookie, got %d", i+1, rec.Code)
		}
	}

	// 3rd attempt within window hits rate limit
	req := httptest.NewRequest(http.MethodPost, "/auth/login/mfa", strings.NewReader(`{"code":"123456"}`))
	req.Header.Set("Origin", "http://localhost:3000")
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "198.51.100.10:1234"
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 rate_limited on 3rd attempt, got %d", rec.Code)
	}
}
