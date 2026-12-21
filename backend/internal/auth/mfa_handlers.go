package auth

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
)

type mfaCodeRequest struct {
	Code       string `json:"code"`
	DeviceName string `json:"deviceName"`
}

type mfaDisableRequest struct {
	CurrentPassword string `json:"currentPassword"`
	Code            string `json:"code"`
}

func isValidTOTPCode(code string) bool {
	if len(code) != 6 {
		return false
	}
	for i := 0; i < len(code); i++ {
		if code[i] < '0' || code[i] > '9' {
			return false
		}
	}
	return true
}

func (h *Handler) clearMFACookies(w http.ResponseWriter) {
	h.deleteCookie(w, cookieMFASession)
	h.deleteCookie(w, cookieMFAEmail)
}

func (h *Handler) enrichUserMFAStatus(ctx context.Context, accessToken string, user *User) {
	if user == nil || strings.TrimSpace(accessToken) == "" || len(h.cfg.MissingCognitoIDPVars()) > 0 {
		return
	}
	enabled, err := h.cognito.GetUserMFAStatus(ctx, accessToken)
	if err != nil {
		return
	}
	user.MFAEnabled = enabled
}

// HandleMFALoginVerify completes a Cognito SOFTWARE_TOKEN_MFA login challenge
// using the ephemeral session stored in HttpOnly cookies.
func (h *Handler) HandleMFALoginVerify(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "mfa_login") {
		return
	}
	if missing := h.cfg.MissingCognitoIDPVars(); len(missing) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_config",
			"message": "Cognito environment variables are not configured.",
		})
		return
	}

	session := readCookieValue(r, cookieMFASession)
	email := normalizeEmail(readCookieValue(r, cookieMFAEmail))
	if session == "" || email == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "mfa_session_expired",
			"message": "Your verification session expired. Please sign in again.",
		})
		return
	}

	var req mfaCodeRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	code := strings.TrimSpace(req.Code)
	if !isValidTOTPCode(code) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_code",
			"message": "Enter a valid 6-digit authenticator code.",
		})
		return
	}

	tokens, err := h.cognito.RespondToSoftwareTokenMFA(r.Context(), email, session, code)
	if err != nil {
		if apiErr, ok := asCognitoError(err); ok {
			switch {
			case apiErr.IsType("CodeMismatchException"), apiErr.IsType("EnableSoftwareTokenMFAException"):
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"code":    "invalid_mfa_code",
					"message": "Invalid authenticator code. Please try again.",
				})
				return
			case apiErr.IsType("NotAuthorizedException"), apiErr.IsType("ExpiredCodeException"):
				h.clearMFACookies(w)
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"code":    "mfa_session_expired",
					"message": "Your verification session expired. Please sign in again.",
				})
				return
			case apiErr.IsType("TooManyRequestsException"), apiErr.IsType("LimitExceededException"):
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"code":    "rate_limited",
					"message": "Too many attempts. Please try again shortly.",
				})
				return
			}
		}
		log.Printf("Cognito RespondToSoftwareTokenMFA failed: %v", err)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "invalid_mfa_code",
			"message": "Could not verify authenticator code. Please try again.",
		})
		return
	}

	user, err := h.verifier.VerifyIDToken(r.Context(), tokens.IDToken, "")
	if err != nil {
		log.Printf("MFA login ID token verification failed: %v", err)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "auth_failed",
			"message": "Could not verify Cognito session token.",
		})
		return
	}

	h.enrichUserAuthMethods(r.Context(), user)
	user.MFAEnabled = true
	h.clearPasswordSetupCookie(w, r)
	h.clearMFACookies(w)
	h.setSessionCookies(w, tokens)

	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}

// HandleMFASetup starts TOTP authenticator enrollment for the currently signed-in user.
func (h *Handler) HandleMFASetup(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "mfa_setup") {
		return
	}
	user, ok := h.authenticateRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "unauthorized",
			"message": "Please sign in first.",
		})
		return
	}
	accessToken := readCookieValue(r, cookieAccessToken)
	if accessToken == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "session_expired",
			"message": "Please sign in again before configuring two-factor authentication.",
		})
		return
	}

	secretCode, err := h.cognito.AssociateSoftwareToken(r.Context(), accessToken)
	if err != nil {
		log.Printf("Cognito AssociateSoftwareToken failed: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"code":    "mfa_setup_failed",
			"message": "Could not start authenticator setup. Please try again.",
		})
		return
	}

	label := url.PathEscape("CloudDrive:" + user.Email)
	otpauthURL := fmt.Sprintf("otpauth://totp/%s?secret=%s&issuer=CloudDrive", label, url.QueryEscape(secretCode))

	writeJSON(w, http.StatusOK, map[string]any{
		"secretCode": secretCode,
		"otpauthUrl": otpauthURL,
	})
}

// HandleMFAVerify verifies the initial 6-digit TOTP code and activates SOFTWARE_TOKEN_MFA.
func (h *Handler) HandleMFAVerify(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "mfa_verify") {
		return
	}
	if _, ok := h.authenticateRequest(r); !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "unauthorized",
			"message": "Please sign in first.",
		})
		return
	}
	accessToken := readCookieValue(r, cookieAccessToken)
	if accessToken == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "session_expired",
			"message": "Please sign in again before enabling two-factor authentication.",
		})
		return
	}

	var req mfaCodeRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}
	code := strings.TrimSpace(req.Code)
	if !isValidTOTPCode(code) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_code",
			"message": "Enter a valid 6-digit authenticator code.",
		})
		return
	}

	deviceName := strings.TrimSpace(req.DeviceName)
	if deviceName == "" {
		deviceName = "Authenticator App"
	}

	if err := h.cognito.VerifySoftwareToken(r.Context(), accessToken, code, deviceName); err != nil {
		if apiErr, ok := asCognitoError(err); ok {
			if apiErr.IsType("EnableSoftwareTokenMFAException") || apiErr.IsType("CodeMismatchException") {
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"code":    "invalid_mfa_code",
					"message": "The 6-digit code is incorrect. Check your authenticator app and try again.",
				})
				return
			}
		}
		log.Printf("Cognito VerifySoftwareToken failed: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"code":    "mfa_verify_failed",
			"message": "Could not verify authenticator code. Please try again.",
		})
		return
	}

	if err := h.cognito.SetUserMFAPreference(r.Context(), accessToken, true); err != nil {
		log.Printf("Cognito SetUserMFAPreference(enable) failed: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"code":    "mfa_enable_failed",
			"message": "Could not enable two-factor authentication. Please try again.",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"mfaEnabled": true,
		"message":    "Two-factor authentication (TOTP) is now enabled.",
	})
}

// HandleMFADisable disables SOFTWARE_TOKEN_MFA after confirming current credentials.
func (h *Handler) HandleMFADisable(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "mfa_disable") {
		return
	}
	user, ok := h.authenticateRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "unauthorized",
			"message": "Please sign in first.",
		})
		return
	}
	accessToken := readCookieValue(r, cookieAccessToken)
	if accessToken == "" {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "session_expired",
			"message": "Please sign in again before changing MFA settings.",
		})
		return
	}

	var req mfaDisableRequest
	if r.ContentLength > 0 {
		if !decodeJSONBody(w, r, &req) {
			return
		}
	}

	h.enrichUserAuthMethods(r.Context(), user)
	if user.HasPassword {
		if req.CurrentPassword == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"code":    "password_required",
				"message": "Enter your current password to disable two-factor authentication.",
			})
			return
		}
		_, err := h.cognito.InitiatePasswordAuth(r.Context(), user.Email, req.CurrentPassword)
		if err != nil {
			if chErr, isChallenge := asAuthChallengeError(err); isChallenge && chErr.ChallengeName == "SOFTWARE_TOKEN_MFA" {
				// Password verified; if a TOTP code was also supplied, verify it too.
				if code := strings.TrimSpace(req.Code); code != "" {
					if !isValidTOTPCode(code) {
						writeJSON(w, http.StatusBadRequest, map[string]any{
							"code":    "invalid_code",
							"message": "Enter a valid 6-digit authenticator code.",
						})
						return
					}
					if _, mfaErr := h.cognito.RespondToSoftwareTokenMFA(r.Context(), user.Email, chErr.Session, code); mfaErr != nil {
						writeJSON(w, http.StatusUnauthorized, map[string]any{
							"code":    "invalid_mfa_code",
							"message": "Invalid authenticator code.",
						})
						return
					}
				}
			} else {
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"code":    "invalid_credentials",
					"message": "Current password is incorrect.",
				})
				return
			}
		}
	}

	if err := h.cognito.SetUserMFAPreference(r.Context(), accessToken, false); err != nil {
		log.Printf("Cognito SetUserMFAPreference(disable) failed: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"code":    "mfa_disable_failed",
			"message": "Could not disable two-factor authentication. Please try again.",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"mfaEnabled": false,
		"message":    "Two-factor authentication has been disabled.",
	})
}
