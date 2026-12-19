package auth

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/url"
	"strings"

	"cloud-drive/backend/internal/config"
)

const (
	cookieIDToken      = "cd_id_token"
	cookieAccessToken  = "cd_access_token"
	cookieRefreshToken = "cd_refresh_token"
	cookieOAuthState   = "cd_oauth_state"
	cookieOAuthVerif   = "cd_oauth_verifier"
	cookieOAuthNonce   = "cd_oauth_nonce"

	oauthTransientMaxAge = 60 * 10           // 10 minutes
	refreshTokenMaxAge   = 60 * 60 * 24 * 30 // 30 days
)

type userContextKey struct{}

type Handler struct {
	cfg      config.Config
	cognito  *CognitoClient
	verifier *JWKSVerifier
}

func NewHandler(cfg config.Config, cognito *CognitoClient, verifier *JWKSVerifier) *Handler {
	return &Handler{
		cfg:      cfg,
		cognito:  cognito,
		verifier: verifier,
	}
}

func (h *Handler) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /auth/login", h.HandleLogin)
	mux.HandleFunc("GET /auth/callback", h.HandleCallback)
	mux.HandleFunc("GET /auth/logout", h.HandleLogout)
	mux.HandleFunc("POST /auth/logout", h.HandleLogout)
	mux.HandleFunc("GET /auth/me", h.HandleMe)
	mux.HandleFunc("POST /auth/refresh", h.HandleRefresh)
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

	h.setCookie(w, cookieOAuthState, state, oauthTransientMaxAge)
	h.setCookie(w, cookieOAuthVerif, verifier, oauthTransientMaxAge)
	h.setCookie(w, cookieOAuthNonce, nonce, oauthTransientMaxAge)

	provider := strings.TrimSpace(r.URL.Query().Get("provider"))
	authorizeURL := h.cognito.BuildAuthorizeURL(state, nonce, challenge, provider)
	http.Redirect(w, r, authorizeURL, http.StatusFound)
}

func (h *Handler) HandleCallback(w http.ResponseWriter, r *http.Request) {
	if missing := h.cfg.MissingCognitoVars(); len(missing) > 0 {
		h.redirectFrontendError(w, r, "missing_config", "Missing environment variables: "+strings.Join(missing, ", "))
		return
	}

	query := r.URL.Query()
	if oauthErr := query.Get("error"); oauthErr != "" {
		h.clearTransientCookies(w)
		h.redirectFrontendError(w, r, oauthErr, query.Get("error_description"))
		return
	}

	code := query.Get("code")
	returnedState := query.Get("state")

	expectedState := readCookieValue(r, cookieOAuthState)
	codeVerifier := readCookieValue(r, cookieOAuthVerif)
	expectedNonce := readCookieValue(r, cookieOAuthNonce)

	if code == "" || returnedState == "" || expectedState == "" || codeVerifier == "" {
		h.clearTransientCookies(w)
		h.redirectFrontendError(w, r, "invalid_callback", "Missing OAuth2 callback parameters or expired login session.")
		return
	}

	if !safeEqual(returnedState, expectedState) {
		h.clearTransientCookies(w)
		h.redirectFrontendError(w, r, "invalid_state", "OAuth2 state verification failed.")
		return
	}

	tokens, err := h.cognito.ExchangeCode(r.Context(), code, codeVerifier)
	if err != nil {
		log.Printf("OAuth2 token exchange failed: %v", err)
		h.clearTransientCookies(w)
		h.redirectFrontendError(w, r, "auth_failed", "Could not exchange Cognito authorization code for tokens.")
		return
	}

	if _, err := h.verifier.VerifyIDToken(r.Context(), tokens.IDToken, expectedNonce); err != nil {
		log.Printf("ID token verification failed: %v", err)
		h.clearTransientCookies(w)
		h.redirectFrontendError(w, r, "auth_failed", "Cognito ID token verification failed.")
		return
	}

	h.clearTransientCookies(w)
	h.setSessionCookies(w, tokens)
	http.Redirect(w, r, h.cfg.FrontendURL+"/drive", http.StatusFound)
}

func (h *Handler) HandleLogout(w http.ResponseWriter, r *http.Request) {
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

func (h *Handler) authenticateRequest(r *http.Request) (*User, bool) {
	if len(h.cfg.MissingCognitoVars()) > 0 {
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
}

func (h *Handler) clearTransientCookies(w http.ResponseWriter) {
	h.deleteCookie(w, cookieOAuthState)
	h.deleteCookie(w, cookieOAuthVerif)
	h.deleteCookie(w, cookieOAuthNonce)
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
