package auth

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cloud-drive/backend/internal/config"
)

const (
	cookieIDToken          = "cd_id_token"
	cookieAccessToken      = "cd_access_token"
	cookieRefreshToken     = "cd_refresh_token"
	cookieOAuthState       = "cd_oauth_state"
	cookieOAuthVerif       = "cd_oauth_verifier"
	cookieOAuthNonce       = "cd_oauth_nonce"
	cookieOAuthIntent      = "cd_oauth_intent"
	cookieOAuthProvider    = "cd_oauth_provider"
	cookieOAuthLinkRetry   = "cd_oauth_link_retry"
	cookieSetPasswordToken = "cd_set_password_token"
	cookieMFASession       = "cd_mfa_session"
	cookieMFAEmail         = "cd_mfa_email"

	intentSetPassword = "set_password"

	oauthTransientMaxAge = 60 * 10           // 10 minutes
	oauthRetryMaxAge     = 60 * 2            // 2 minutes
	setPasswordMaxAge    = 60 * 5            // 5 minutes
	mfaChallengeMaxAge   = 60 * 3            // 3 minutes
	refreshTokenMaxAge   = 60 * 60 * 24 * 30 // 30 days
)

type userContextKey struct{}

type Handler struct {
	cfg         config.Config
	cognito     *CognitoClient
	verifier    *JWKSVerifier
	setupStore  PasswordSetupRepository
	rateLimiter RequestRateLimiter
}

func NewHandler(cfg config.Config, cognito *CognitoClient, verifier *JWKSVerifier) *Handler {
	return &Handler{
		cfg:         cfg,
		cognito:     cognito,
		verifier:    verifier,
		setupStore:  NewPasswordSetupStore(),
		rateLimiter: NewRateLimiter(20, time.Minute),
	}
}

func (h *Handler) SetPasswordSetupStore(store PasswordSetupRepository) {
	if store != nil {
		h.setupStore = store
	}
}

func (h *Handler) SetRateLimiter(limiter RequestRateLimiter) {
	if limiter != nil {
		h.rateLimiter = limiter
	}
}

func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", h.HandleLogin)
	mux.HandleFunc("GET /auth/callback", h.HandleCallback)
	mux.HandleFunc("GET /auth/logout", h.HandleLogout)
	mux.HandleFunc("POST /auth/logout", h.HandleLogout)
	mux.HandleFunc("GET /auth/me", h.HandleMe)
	mux.HandleFunc("POST /auth/refresh", h.HandleRefresh)

	// Email & password + OAuth-first password setup + TOTP MFA routes
	mux.HandleFunc("POST /auth/login/password", h.HandlePasswordLogin)
	mux.HandleFunc("POST /auth/login/mfa", h.HandleMFALoginVerify)
	mux.HandleFunc("POST /auth/register", h.HandleRegister)
	mux.HandleFunc("POST /auth/confirm", h.HandleConfirmSignUp)
	mux.HandleFunc("POST /auth/confirm/resend", h.HandleResendConfirmation)
	mux.HandleFunc("POST /auth/password/forgot", h.HandleForgotPassword)
	mux.HandleFunc("POST /auth/password/reset", h.HandleResetPassword)
	mux.HandleFunc("POST /auth/password/change", h.HandleChangePassword)
	mux.HandleFunc("GET /auth/password/setup/status", h.HandlePasswordSetupStatus)
	mux.HandleFunc("POST /auth/password/setup", h.HandlePasswordSetup)
	mux.HandleFunc("POST /auth/mfa/setup", h.HandleMFASetup)
	mux.HandleFunc("POST /auth/mfa/verify", h.HandleMFAVerify)
	mux.HandleFunc("POST /auth/mfa/disable", h.HandleMFADisable)
}

func (h *Handler) HandleLogin(w http.ResponseWriter, r *http.Request) {
	if missing := h.cfg.MissingCognitoVars(); len(missing) > 0 {
		h.redirectFrontendError(w, r, "missing_config", "Missing environment variables: "+strings.Join(missing, ", "))
		return
	}

	state, err := generateRandomToken(32)
	if err != nil {
		h.redirectFrontendError(w, r, "auth_failed", "Could not initialize OAuth2 state.")
		return
	}

	nonce, err := generateRandomToken(32)
	if err != nil {
		h.redirectFrontendError(w, r, "auth_failed", "Could not initialize OAuth2 nonce.")
		return
	}

	verifier, challenge, err := createPKCEPair()
	if err != nil {
		h.redirectFrontendError(w, r, "auth_failed", "Could not initialize PKCE challenge.")
		return
	}

	intent := strings.TrimSpace(r.URL.Query().Get("intent"))
	if intent != "" && intent != intentSetPassword {
		intent = ""
	}
	provider := strings.TrimSpace(r.URL.Query().Get("provider"))

	h.setCookie(w, cookieOAuthState, state, oauthTransientMaxAge)
	h.setCookie(w, cookieOAuthVerif, verifier, oauthTransientMaxAge)
	h.setCookie(w, cookieOAuthNonce, nonce, oauthTransientMaxAge)
	if intent != "" {
		h.setCookie(w, cookieOAuthIntent, intent, oauthTransientMaxAge)
	} else {
		h.deleteCookie(w, cookieOAuthIntent)
	}
	if provider != "" {
		h.setCookie(w, cookieOAuthProvider, provider, oauthTransientMaxAge)
	} else {
		h.deleteCookie(w, cookieOAuthProvider)
	}

	prompt := ""
	if intent == intentSetPassword && h.cfg.CognitoOAuthPrompt != "" {
		prompt = h.cfg.CognitoOAuthPrompt
	}

	authorizeURL := h.cognito.BuildAuthorizeURLWithPrompt(state, nonce, challenge, provider, prompt)
	http.Redirect(w, r, authorizeURL, http.StatusFound)
}

func (h *Handler) HandleCallback(w http.ResponseWriter, r *http.Request) {
	if missing := h.cfg.MissingCognitoVars(); len(missing) > 0 {
		h.redirectFrontendError(w, r, "missing_config", "Missing environment variables: "+strings.Join(missing, ", "))
		return
	}

	query := r.URL.Query()
	intent := readCookieValue(r, cookieOAuthIntent)
	savedProvider := readCookieValue(r, cookieOAuthProvider)

	if oauthErr := query.Get("error"); oauthErr != "" {
		errDesc := query.Get("error_description")
		// Cognito's first-time PreSignUp_ExternalProvider account linking can return
		// "Already found an entry for username" even though the provider link succeeded.
		// Automatically retry OAuth login once so the user lands in their linked account seamlessly.
		if isFirstLinkRaceError(oauthErr, errDesc) && readCookieValue(r, cookieOAuthLinkRetry) != "1" {
			h.clearTransientCookies(w)
			h.setCookie(w, cookieOAuthLinkRetry, "1", oauthRetryMaxAge)
			retryURL := h.buildLocalLoginRetryURL(intent, savedProvider)
			http.Redirect(w, r, retryURL, http.StatusFound)
			return
		}

		h.clearTransientCookies(w)
		h.deleteCookie(w, cookieOAuthLinkRetry)
		h.redirectFrontendError(w, r, oauthErr, errDesc)
		return
	}

	code := query.Get("code")
	returnedState := query.Get("state")

	expectedState := readCookieValue(r, cookieOAuthState)
	codeVerifier := readCookieValue(r, cookieOAuthVerif)
	expectedNonce := readCookieValue(r, cookieOAuthNonce)

	if code == "" || returnedState == "" || expectedState == "" || codeVerifier == "" {
		h.clearTransientCookies(w)
		h.deleteCookie(w, cookieOAuthLinkRetry)
		h.redirectFrontendError(w, r, "invalid_callback", "Missing OAuth2 callback parameters or expired login session.")
		return
	}

	if !safeEqual(returnedState, expectedState) {
		h.clearTransientCookies(w)
		h.deleteCookie(w, cookieOAuthLinkRetry)
		h.redirectFrontendError(w, r, "invalid_state", "OAuth2 state verification failed.")
		return
	}

	tokens, err := h.cognito.ExchangeCode(r.Context(), code, codeVerifier)
	if err != nil {
		log.Printf("OAuth2 token exchange failed: %v", err)
		h.clearTransientCookies(w)
		h.deleteCookie(w, cookieOAuthLinkRetry)
		h.redirectFrontendError(w, r, "auth_failed", "Could not exchange Cognito authorization code for tokens.")
		return
	}

	user, err := h.verifier.VerifyIDToken(r.Context(), tokens.IDToken, expectedNonce)
	if err != nil {
		log.Printf("ID token verification failed: %v", err)
		h.clearTransientCookies(w)
		h.deleteCookie(w, cookieOAuthLinkRetry)
		h.redirectFrontendError(w, r, "auth_failed", "Cognito ID token verification failed.")
		return
	}

	h.clearTransientCookies(w)
	h.deleteCookie(w, cookieOAuthLinkRetry)

	// Reconcile verified OAuth logins against existing native accounts (pre-hijacking defense +
	// automatic linking for email/password users when running without PreSignUp Lambda, e.g. LocalStack).
	hasConfirmedNative := h.reconcileOAuthCallbackUser(r.Context(), user)

	h.setSessionCookies(w, tokens)

	if intent == intentSetPassword {
		if hasConfirmedNative {
			h.clearPasswordSetupCookie(w, r)
			http.Redirect(w, r, h.cfg.FrontendURL+"/drive?notice=password_already_set", http.StatusFound)
			return
		}
		if !user.EmailVerified || user.Email == "" {
			h.clearPasswordSetupCookie(w, r)
			h.redirectFrontendError(w, r, "email_not_verified", "Your OAuth provider must verify your email address before you can create a password.")
			return
		}

		providerName, providerUserID := extractOAuthProviderIdentity(user)
		setupToken, _, err := h.setupStore.Issue(r.Context(), PasswordSetupChallenge{
			Sub:            user.Sub,
			Email:          user.Email,
			Name:           user.Name,
			Picture:        user.Picture,
			OAuthUsername:  user.Username,
			ProviderName:   providerName,
			ProviderUserID: providerUserID,
		})
		if err != nil {
			log.Printf("Failed to issue password setup challenge: %v", err)
			h.redirectFrontendError(w, r, "auth_failed", "Could not initialize secure password setup session.")
			return
		}

		h.setCookie(w, cookieSetPasswordToken, setupToken, setPasswordMaxAge)
		http.Redirect(w, r, h.cfg.FrontendURL+"/set-password", http.StatusFound)
		return
	}

	h.clearPasswordSetupCookie(w, r)
	http.Redirect(w, r, h.cfg.FrontendURL+"/drive", http.StatusFound)
}

func (h *Handler) HandleLogout(w http.ResponseWriter, r *http.Request) {
	if accessToken := readCookieValue(r, cookieAccessToken); accessToken != "" && len(h.cfg.MissingCognitoIDPVars()) == 0 {
		if err := h.cognito.GlobalSignOut(r.Context(), accessToken); err != nil {
			log.Printf("GlobalSignOut warning during logout: %v", err)
		}
	}

	h.clearPasswordSetupCookie(w, r)
	h.clearMFACookies(w)
	h.clearSessionCookies(w)

	if len(h.cfg.MissingCognitoVars()) == 0 {
		http.Redirect(w, r, h.cognito.BuildLogoutURL(), http.StatusFound)
		return
	}

	http.Redirect(w, r, h.cfg.FrontendURL, http.StatusFound)
}

func (h *Handler) HandleMe(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authenticateRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"authenticated": false,
		})
		return
	}

	h.enrichUserAuthMethods(r.Context(), user)
	h.enrichUserMFAStatus(r.Context(), readCookieValue(r, cookieAccessToken), user)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}

func (h *Handler) HandleRefresh(w http.ResponseWriter, r *http.Request) {
	if len(h.cfg.MissingCognitoVars()) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"error": "Cognito is not configured",
		})
		return
	}

	refreshToken := readCookieValue(r, cookieRefreshToken)
	if refreshToken == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "Missing refresh token",
		})
		return
	}

	tokens, err := h.cognito.RefreshTokens(r.Context(), refreshToken)
	if err != nil {
		h.clearSessionCookies(w)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "Refresh token is invalid or expired",
		})
		return
	}

	user, err := h.verifier.VerifyIDToken(r.Context(), tokens.IDToken, "")
	if err != nil {
		h.clearSessionCookies(w)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"error": "Refreshed ID token failed verification",
		})
		return
	}

	h.enrichUserAuthMethods(r.Context(), user)
	h.enrichUserMFAStatus(r.Context(), tokens.AccessToken, user)
	h.setSessionCookies(w, tokens)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}

// RequireAuth protects future Drive API routes (S3 upload/download/list) using the verified Cognito session.
func (h *Handler) RequireAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, ok := h.authenticateRequest(r)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]any{
				"error": "Unauthorized",
			})
			return
		}
		ctx := context.WithValue(r.Context(), userContextKey{}, user)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

func UserFromContext(ctx context.Context) (*User, bool) {
	user, ok := ctx.Value(userContextKey{}).(*User)
	return user, ok
}

func WithUser(ctx context.Context, user *User) context.Context {
	return context.WithValue(ctx, userContextKey{}, user)
}

func (h *Handler) authenticateRequest(r *http.Request) (*User, bool) {
	if len(h.cfg.MissingCognitoIDPVars()) > 0 {
		return nil, false
	}

	token := readCookieValue(r, cookieIDToken)
	if token == "" {
		if authHeader := r.Header.Get("Authorization"); strings.HasPrefix(authHeader, "Bearer ") {
			token = strings.TrimSpace(strings.TrimPrefix(authHeader, "Bearer "))
		}
	}
	if token == "" {
		return nil, false
	}

	user, err := h.verifier.VerifyIDToken(r.Context(), token, "")
	if err != nil {
		return nil, false
	}
	return user, true
}

func (h *Handler) setSessionCookies(w http.ResponseWriter, tokens *TokenResponse) {
	maxAge := tokens.ExpiresIn
	if maxAge <= 0 {
		maxAge = 3600
	}
	h.setCookie(w, cookieIDToken, tokens.IDToken, maxAge)
	h.setCookie(w, cookieAccessToken, tokens.AccessToken, maxAge)
	if tokens.RefreshToken != "" {
		h.setCookie(w, cookieRefreshToken, tokens.RefreshToken, refreshTokenMaxAge)
	}
}

func (h *Handler) clearSessionCookies(w http.ResponseWriter) {
	h.deleteCookie(w, cookieIDToken)
	h.deleteCookie(w, cookieAccessToken)
	h.deleteCookie(w, cookieRefreshToken)
	h.clearTransientCookies(w)
	h.deleteCookie(w, cookieOAuthLinkRetry)
	h.deleteCookie(w, cookieSetPasswordToken)
}

func (h *Handler) clearTransientCookies(w http.ResponseWriter) {
	h.deleteCookie(w, cookieOAuthState)
	h.deleteCookie(w, cookieOAuthVerif)
	h.deleteCookie(w, cookieOAuthNonce)
	h.deleteCookie(w, cookieOAuthIntent)
	h.deleteCookie(w, cookieOAuthProvider)
}

func (h *Handler) clearPasswordSetupCookie(w http.ResponseWriter, r *http.Request) {
	if token := readCookieValue(r, cookieSetPasswordToken); token != "" {
		h.setupStore.Revoke(r.Context(), token)
	}
	h.deleteCookie(w, cookieSetPasswordToken)
}

func (h *Handler) setCookie(w http.ResponseWriter, name, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) deleteCookie(w http.ResponseWriter, name string) {
	http.SetCookie(w, &http.Cookie{
		Name:     name,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   h.cfg.CookieSecure,
		SameSite: http.SameSiteLaxMode,
	})
}

func (h *Handler) redirectFrontendError(w http.ResponseWriter, r *http.Request, code, description string) {
	target, err := url.Parse(h.cfg.FrontendURL + "/")
	if err != nil {
		http.Error(w, code, http.StatusBadRequest)
		return
	}
	q := target.Query()
	q.Set("error", code)
	if description != "" {
		q.Set("error_description", description)
	}
	target.RawQuery = q.Encode()
	http.Redirect(w, r, target.String(), http.StatusFound)
}

func (h *Handler) buildLocalLoginRetryURL(intent, provider string) string {
	q := url.Values{}
	if intent != "" {
		q.Set("intent", intent)
	}
	if provider != "" {
		q.Set("provider", provider)
	}
	path := "/auth/login"
	if encoded := q.Encode(); encoded != "" {
		path += "?" + encoded
	}
	return path
}

func isFirstLinkRaceError(oauthErr, errDesc string) bool {
	if !strings.EqualFold(oauthErr, "invalid_request") && !strings.EqualFold(oauthErr, "server_error") {
		return false
	}
	lower := strings.ToLower(errDesc)
	return strings.Contains(lower, "already found an entry") || strings.Contains(lower, "already linked")
}

func readCookieValue(r *http.Request, name string) string {
	cookie, err := r.Cookie(name)
	if err != nil {
		return ""
	}
	return cookie.Value
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}
