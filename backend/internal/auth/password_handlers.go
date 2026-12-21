package auth

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"strings"
	"time"
)

const maxAuthBodyBytes = 16 * 1024

type passwordLoginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"`
}

type registerRequest struct {
	Name     string `json:"name"`
	Email    string `json:"email"`
	Password string `json:"password"`
}

type confirmSignUpRequest struct {
	Email string `json:"email"`
	Code  string `json:"code"`
}

type resendConfirmationRequest struct {
	Email string `json:"email"`
}

type passwordSetupRequest struct {
	Password string `json:"password"`
}

type forgotPasswordRequest struct {
	Email string `json:"email"`
}

type resetPasswordRequest struct {
	Email       string `json:"email"`
	Code        string `json:"code"`
	NewPassword string `json:"newPassword"`
}

type changePasswordRequest struct {
	CurrentPassword string `json:"currentPassword"`
	NewPassword     string `json:"newPassword"`
}

func (h *Handler) HandlePasswordLogin(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "password_login") {
		return
	}
	if missing := h.cfg.MissingCognitoIDPVars(); len(missing) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_config",
			"message": "Cognito environment variables are not configured.",
		})
		return
	}

	var req passwordLoginRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	email := normalizeEmail(req.Email)
	if !isValidEmail(email) || req.Password == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_request",
			"message": "Please enter a valid email address and password.",
		})
		return
	}

	tokens, err := h.cognito.InitiatePasswordAuth(r.Context(), email, req.Password)
	if err != nil {
		if chErr, ok := asAuthChallengeError(err); ok && chErr.ChallengeName == "SOFTWARE_TOKEN_MFA" && chErr.Session != "" {
			// Store Cognito's ephemeral MFA challenge session in HttpOnly cookies so JS never sees it.
			h.setCookie(w, cookieMFASession, chErr.Session, mfaChallengeMaxAge)
			h.setCookie(w, cookieMFAEmail, email, mfaChallengeMaxAge)
			writeJSON(w, http.StatusOK, map[string]any{
				"authenticated": false,
				"mfaRequired":   true,
				"challengeName": chErr.ChallengeName,
				"message":       "Enter the 6-digit code from your authenticator app.",
			})
			return
		}
		if apiErr, ok := asCognitoError(err); ok {
			switch {
			case apiErr.IsType("UserNotConfirmedException"):
				writeJSON(w, http.StatusForbidden, map[string]any{
					"code":    "email_not_verified",
					"email":   email,
					"message": "Please verify your email address before signing in.",
				})
				return
			case apiErr.IsType("TooManyRequestsException"), apiErr.IsType("LimitExceededException"):
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"code":    "rate_limited",
					"message": "Too many sign-in attempts. Please try again shortly.",
				})
				return
			}
		}

		// Generic 401 prevents leaking whether the email exists or is OAuth-only.
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "invalid_credentials",
			"message": "Invalid email or password.",
		})
		return
	}

	user, err := h.verifier.VerifyIDToken(r.Context(), tokens.IDToken, "")
	if err != nil {
		log.Printf("Password login ID token verification failed: %v", err)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "auth_failed",
			"message": "Could not verify Cognito session token.",
		})
		return
	}

	h.enrichUserAuthMethods(r.Context(), user)
	h.enrichUserMFAStatus(r.Context(), tokens.AccessToken, user)
	h.clearPasswordSetupCookie(w, r)
	h.clearMFACookies(w)
	h.setSessionCookies(w, tokens)

	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"user":          user,
	})
}

func (h *Handler) HandleRegister(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "register") {
		return
	}
	if missing := h.cfg.MissingCognitoIDPVars(); len(missing) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_config",
			"message": "Cognito environment variables are not configured.",
		})
		return
	}

	var req registerRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	email := normalizeEmail(req.Email)
	name := strings.TrimSpace(req.Name)
	if !isValidEmail(email) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_email",
			"message": "Please enter a valid email address.",
		})
		return
	}
	if err := validatePassword(req.Password); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_password",
			"message": err.Error(),
		})
		return
	}

	// Check existing accounts before SignUp so OAuth-only emails are strictly required
	// to authenticate with OAuth first before any password can be created.
	if h.cfg.HasAWSAdminCredentials() {
		existingUsers, err := h.cognito.ListUsersByEmail(r.Context(), email)
		if err != nil {
			log.Printf("ListUsersByEmail failed during register: %v", err)
		} else if len(existingUsers) > 0 {
			var confirmedNative, unconfirmedNative, externalUser *CognitoUserRecord
			for i := range existingUsers {
				u := &existingUsers[i]
				switch {
				case u.IsExternalProvider():
					externalUser = u
				case strings.EqualFold(u.UserStatus, "CONFIRMED"):
					confirmedNative = u
				case strings.EqualFold(u.UserStatus, "UNCONFIRMED"):
					unconfirmedNative = u
				}
			}

			if confirmedNative != nil {
				writeJSON(w, http.StatusConflict, map[string]any{
					"code":    "account_exists",
					"message": "An account with this email already exists. Please sign in instead.",
				})
				return
			}

			if externalUser != nil {
				provider := providerNameFromRecord(*externalUser, h.cfg.CognitoIdentityProv)
				// Security: discard the password submitted here; never persist or pass it
				// across OAuth redirects. Require fresh OAuth authentication first.
				writeJSON(w, http.StatusConflict, map[string]any{
					"code":     "oauth_account_exists",
					"provider": provider,
					"message":  "An account with this email already exists via " + provider + ". Sign in with " + provider + " first to securely create a password.",
				})
				return
			}

			if unconfirmedNative != nil {
				writeJSON(w, http.StatusConflict, map[string]any{
					"code":    "email_not_verified",
					"email":   email,
					"message": "This email is already registered and waiting for verification. Enter your code or request a new one.",
				})
				return
			}
		}
	}

	result, err := h.cognito.SignUp(r.Context(), email, req.Password, name)
	if err != nil {
		if apiErr, ok := asCognitoError(err); ok {
			switch {
			case apiErr.IsType("UsernameExistsException"):
				writeJSON(w, http.StatusConflict, map[string]any{
					"code":    "account_exists",
					"message": "An account with this email already exists. Please sign in instead.",
				})
				return
			case apiErr.IsType("InvalidPasswordException"):
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"code":    "invalid_password",
					"message": apiErr.Message,
				})
				return
			case apiErr.IsType("InvalidParameterException"):
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"code":    "invalid_request",
					"message": apiErr.Message,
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
		log.Printf("Cognito SignUp failed: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"code":    "signup_failed",
			"message": "Could not create account. Please try again.",
		})
		return
	}

	confirmed := result.UserConfirmed
	if !confirmed && h.cfg.AutoConfirmLocal && h.cfg.HasAWSAdminCredentials() {
		if err := h.cognito.AdminConfirmSignUp(r.Context(), email); err == nil {
			_ = h.cognito.AdminUpdateUserAttributes(r.Context(), email, []CognitoAttribute{
				{Name: "email_verified", Value: "true"},
			})
			confirmed = true
		} else {
			log.Printf("Local auto-confirm failed: %v", err)
		}
	}

	if confirmed {
		tokens, err := h.cognito.InitiatePasswordAuth(r.Context(), email, req.Password)
		if err == nil {
			if user, verifyErr := h.verifier.VerifyIDToken(r.Context(), tokens.IDToken, ""); verifyErr == nil {
				h.enrichUserAuthMethods(r.Context(), user)
				h.setSessionCookies(w, tokens)
				writeJSON(w, http.StatusCreated, map[string]any{
					"authenticated":        true,
					"requiresConfirmation": false,
					"user":                 user,
				})
				return
			}
		}
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"authenticated":        false,
		"requiresConfirmation": true,
		"email":                email,
		"message":              "Account created. Please enter the verification code sent to your email.",
	})
}

func (h *Handler) HandleConfirmSignUp(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "confirm_signup") {
		return
	}
	if missing := h.cfg.MissingCognitoIDPVars(); len(missing) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_config",
			"message": "Cognito environment variables are not configured.",
		})
		return
	}

	var req confirmSignUpRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	email := normalizeEmail(req.Email)
	code := strings.TrimSpace(req.Code)
	if !isValidEmail(email) || code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_request",
			"message": "Please provide a valid email and verification code.",
		})
		return
	}

	if err := h.cognito.ConfirmSignUp(r.Context(), email, code); err != nil {
		if apiErr, ok := asCognitoError(err); ok {
			switch {
			case apiErr.IsType("CodeMismatchException"):
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"code":    "invalid_code",
					"message": "Invalid verification code. Please check the code and try again.",
				})
				return
			case apiErr.IsType("ExpiredCodeException"):
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"code":    "expired_code",
					"message": "Verification code has expired. Please request a new code.",
				})
				return
			case apiErr.IsType("LimitExceededException"), apiErr.IsType("TooManyRequestsException"):
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"code":    "rate_limited",
					"message": "Too many attempts. Please try again shortly.",
				})
				return
			}
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "confirm_failed",
			"message": "Could not verify code. Please check your details and try again.",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"confirmed": true,
		"message":   "Email verified. You can now sign in with your email and password.",
	})
}

func (h *Handler) HandleResendConfirmation(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "resend_confirm") {
		return
	}
	if missing := h.cfg.MissingCognitoIDPVars(); len(missing) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_config",
			"message": "Cognito environment variables are not configured.",
		})
		return
	}

	var req resendConfirmationRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	email := normalizeEmail(req.Email)
	if !isValidEmail(email) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_email",
			"message": "Please provide a valid email address.",
		})
		return
	}

	if err := h.cognito.ResendConfirmationCode(r.Context(), email); err != nil {
		if apiErr, ok := asCognitoError(err); ok && (apiErr.IsType("LimitExceededException") || apiErr.IsType("TooManyRequestsException")) {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"code":    "rate_limited",
				"message": "Too many requests. Please wait before requesting another code.",
			})
			return
		}
		// Return generic success otherwise so this endpoint cannot be used for email enumeration.
		log.Printf("ResendConfirmationCode error for %s: %v", email, err)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"sent":    true,
		"message": "If an unverified account exists for this email, a new verification code has been sent.",
	})
}

func (h *Handler) HandleForgotPassword(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "forgot_password") {
		return
	}
	if missing := h.cfg.MissingCognitoIDPVars(); len(missing) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_config",
			"message": "Cognito environment variables are not configured.",
		})
		return
	}

	var req forgotPasswordRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	email := normalizeEmail(req.Email)
	if !isValidEmail(email) {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_email",
			"message": "Please provide a valid email address.",
		})
		return
	}

	if err := h.cognito.ForgotPassword(r.Context(), email); err != nil {
		if apiErr, ok := asCognitoError(err); ok && (apiErr.IsType("LimitExceededException") || apiErr.IsType("TooManyRequestsException")) {
			writeJSON(w, http.StatusTooManyRequests, map[string]any{
				"code":    "rate_limited",
				"message": "Too many reset requests. Please wait before trying again.",
			})
			return
		}
		// Generic response avoids leaking whether the email exists or is OAuth-only.
		log.Printf("ForgotPassword error for %s: %v", email, err)
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"sent":    true,
		"message": "If a password-enabled account exists for this email, a reset code has been sent.",
	})
}

func (h *Handler) HandleResetPassword(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "reset_password") {
		return
	}
	if missing := h.cfg.MissingCognitoIDPVars(); len(missing) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_config",
			"message": "Cognito environment variables are not configured.",
		})
		return
	}

	var req resetPasswordRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	email := normalizeEmail(req.Email)
	code := strings.TrimSpace(req.Code)
	if !isValidEmail(email) || code == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_request",
			"message": "Please provide your email and reset code.",
		})
		return
	}
	if err := validatePassword(req.NewPassword); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_password",
			"message": err.Error(),
		})
		return
	}

	if err := h.cognito.ConfirmForgotPassword(r.Context(), email, code, req.NewPassword); err != nil {
		if apiErr, ok := asCognitoError(err); ok {
			switch {
			case apiErr.IsType("CodeMismatchException"):
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"code":    "invalid_code",
					"message": "Invalid reset code. Please check the code and try again.",
				})
				return
			case apiErr.IsType("ExpiredCodeException"):
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"code":    "expired_code",
					"message": "Reset code has expired. Please request a new one.",
				})
				return
			case apiErr.IsType("InvalidPasswordException"):
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"code":    "invalid_password",
					"message": apiErr.Message,
				})
				return
			case apiErr.IsType("LimitExceededException"), apiErr.IsType("TooManyRequestsException"):
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"code":    "rate_limited",
					"message": "Too many attempts. Please try again shortly.",
				})
				return
			}
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "reset_failed",
			"message": "Could not reset password. Please check your code and try again.",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"reset":   true,
		"message": "Password reset successfully. You can now sign in with your new password.",
	})
}

func (h *Handler) HandleChangePassword(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "change_password") {
		return
	}
	if missing := h.cfg.MissingCognitoIDPVars(); len(missing) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_config",
			"message": "Cognito environment variables are not configured.",
		})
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
			"code":    "unauthorized",
			"message": "Missing access token. Please sign in again.",
		})
		return
	}

	var req changePasswordRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	if req.CurrentPassword == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_request",
			"message": "Please enter your current password.",
		})
		return
	}
	if err := validatePassword(req.NewPassword); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_password",
			"message": err.Error(),
		})
		return
	}
	if req.CurrentPassword == req.NewPassword {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_password",
			"message": "New password must be different from your current password.",
		})
		return
	}

	if err := h.cognito.ChangePassword(r.Context(), accessToken, req.CurrentPassword, req.NewPassword); err != nil {
		if apiErr, ok := asCognitoError(err); ok {
			switch {
			case apiErr.IsType("NotAuthorizedException"):
				writeJSON(w, http.StatusUnauthorized, map[string]any{
					"code":    "invalid_current_password",
					"message": "Current password is incorrect.",
				})
				return
			case apiErr.IsType("InvalidPasswordException"):
				writeJSON(w, http.StatusBadRequest, map[string]any{
					"code":    "invalid_password",
					"message": apiErr.Message,
				})
				return
			case apiErr.IsType("LimitExceededException"), apiErr.IsType("TooManyRequestsException"):
				writeJSON(w, http.StatusTooManyRequests, map[string]any{
					"code":    "rate_limited",
					"message": "Too many attempts. Please try again shortly.",
				})
				return
			}
		}
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "change_failed",
			"message": "Could not update password. Make sure you signed in with email and password or re-authenticate.",
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"changed": true,
		"message": "Password updated successfully.",
	})
}

func (h *Handler) HandlePasswordSetupStatus(w http.ResponseWriter, r *http.Request) {
	user, ok := h.authenticateRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"authenticated": false,
			"allowed":       false,
			"requiresOAuth": true,
		})
		return
	}

	h.enrichUserAuthMethods(r.Context(), user)
	if user.HasPassword {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"allowed":       false,
			"hasPassword":   true,
			"email":         user.Email,
		})
		return
	}

	token := readCookieValue(r, cookieSetPasswordToken)
	challenge, valid := h.setupStore.Peek(r.Context(), token, user.Sub, user.Email)
	if !valid {
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"allowed":       false,
			"requiresOAuth": true,
			"hasPassword":   false,
			"email":         user.Email,
		})
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"allowed":       true,
		"hasPassword":   false,
		"email":         challenge.Email,
		"provider":      challenge.ProviderName,
		"expiresAt":     challenge.ExpiresAt.UTC().Format(time.RFC3339),
	})
}

func (h *Handler) HandlePasswordSetup(w http.ResponseWriter, r *http.Request) {
	if !h.enforcePostSecurity(w, r, "password_setup") {
		return
	}
	if missing := h.cfg.MissingCognitoIDPVars(); len(missing) > 0 {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_config",
			"message": "Cognito environment variables are not configured.",
		})
		return
	}
	if !h.cfg.HasAWSAdminCredentials() {
		writeJSON(w, http.StatusInternalServerError, map[string]any{
			"code":    "missing_admin_credentials",
			"message": "Backend AWS admin credentials are required to create a password for OAuth accounts.",
		})
		return
	}

	user, ok := h.authenticateRequest(r)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"code":    "unauthorized",
			"message": "Please sign in with your OAuth provider first.",
		})
		return
	}

	token := readCookieValue(r, cookieSetPasswordToken)
	if _, valid := h.setupStore.Peek(r.Context(), token, user.Sub, user.Email); !valid {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"code":    "oauth_reauth_required",
			"message": "Please re-authenticate with your OAuth provider before creating a password.",
		})
		return
	}

	var req passwordSetupRequest
	if !decodeJSONBody(w, r, &req) {
		return
	}

	if err := validatePassword(req.Password); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_password",
			"message": err.Error(),
		})
		return
	}

	// Atomically consume the single-use step-up OAuth proof right before mutating Cognito.
	challenge, consumed := h.setupStore.Consume(r.Context(), token, user.Sub, user.Email)
	h.deleteCookie(w, cookieSetPasswordToken)
	if !consumed {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"code":    "oauth_reauth_required",
			"message": "Your OAuth verification expired or was already used. Please sign in with OAuth again.",
		})
		return
	}

	existingUsers, err := h.cognito.ListUsersByEmail(r.Context(), challenge.Email)
	if err != nil {
		log.Printf("ListUsersByEmail failed during password setup: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"code":    "setup_failed",
			"message": "Could not inspect account state in Cognito.",
		})
		return
	}

	var externalUser *CognitoUserRecord
	for i := range existingUsers {
		u := &existingUsers[i]
		switch {
		case !u.IsExternalProvider() && strings.EqualFold(u.UserStatus, "CONFIRMED"):
			writeJSON(w, http.StatusConflict, map[string]any{
				"code":    "password_already_set",
				"message": "A password is already configured for this account.",
			})
			return
		case !u.IsExternalProvider() && strings.EqualFold(u.UserStatus, "UNCONFIRMED"):
			// Remove any unconfirmed squatter account so we can safely create the verified native account.
			if delErr := h.cognito.AdminDeleteUser(r.Context(), u.Username); delErr != nil {
				log.Printf("Failed deleting unconfirmed squatter %s: %v", u.Username, delErr)
			}
		case u.IsExternalProvider():
			externalUser = u
		}
	}

	providerName := challenge.ProviderName
	providerUserID := challenge.ProviderUserID
	externalUsername := challenge.OAuthUsername
	if externalUser != nil {
		if externalUsername == "" {
			externalUsername = externalUser.Username
		}
		if providerName == "" || providerUserID == "" {
			if ids := externalUser.Identities(); len(ids) > 0 {
				providerName = ids[0].ProviderName
				providerUserID = ids[0].UserID
			} else if pName, pUID, ok := splitExternalUsername(externalUser.Username); ok {
				providerName = pName
				providerUserID = pUID
			}
		}
	}

	// 1. Create the native Cognito user with verified email and copied profile attributes.
	nativeUser, err := h.cognito.AdminCreateUser(r.Context(), challenge.Email, challenge.Name, challenge.Picture)
	if err != nil {
		log.Printf("AdminCreateUser failed during password setup: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"code":    "setup_failed",
			"message": "Could not create password credentials for this account.",
		})
		return
	}

	// 2. Set the user's permanent password. Roll back the native user if rejected.
	if err := h.cognito.AdminSetUserPassword(r.Context(), nativeUser.Username, req.Password, true); err != nil {
		_ = h.cognito.AdminDeleteUser(r.Context(), nativeUser.Username)
		if apiErr, ok := asCognitoError(err); ok && apiErr.IsType("InvalidPasswordException") {
			writeJSON(w, http.StatusBadRequest, map[string]any{
				"code":    "invalid_password",
				"message": apiErr.Message,
			})
			return
		}
		log.Printf("AdminSetUserPassword failed during password setup: %v", err)
		writeJSON(w, http.StatusBadGateway, map[string]any{
			"code":    "setup_failed",
			"message": "Could not set password in Cognito.",
		})
		return
	}

	// 3. Migrate/link the OAuth identity onto the new native user so both OAuth and password
	// resolve to the same unified Cognito account going forward.
	if providerName != "" && providerUserID != "" {
		if err := h.cognito.AdminDisableProviderForUser(r.Context(), providerName, providerUserID); err != nil {
			if apiErr, ok := asCognitoError(err); !ok || !apiErr.IsType("UserNotFoundException") {
				log.Printf("AdminDisableProviderForUser warning during migration: %v", err)
			}
		}
		if externalUsername != "" && externalUsername != nativeUser.Username {
			if err := h.cognito.AdminDeleteUser(r.Context(), externalUsername); err != nil {
				if apiErr, ok := asCognitoError(err); !ok || !apiErr.IsType("UserNotFoundException") {
					log.Printf("AdminDeleteUser(%s) warning during migration: %v", externalUsername, err)
				}
			}
		}
		if err := h.cognito.AdminLinkProviderForUser(r.Context(), nativeUser.Username, providerName, providerUserID); err != nil {
			log.Printf("AdminLinkProviderForUser failed during password setup: %v", err)
			_ = h.cognito.AdminDeleteUser(r.Context(), nativeUser.Username)
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"code":    "link_failed",
				"message": "Could not link your OAuth account to the new password credentials. Please try again.",
			})
			return
		}
	}

	// 4. Immediately rotate session cookies to the unified native account.
	tokens, err := h.cognito.InitiatePasswordAuth(r.Context(), challenge.Email, req.Password)
	if err != nil {
		log.Printf("Post-setup InitiatePasswordAuth failed: %v", err)
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated":   true,
			"passwordCreated": true,
			"user":            user,
		})
		return
	}

	verifiedUser, err := h.verifier.VerifyIDToken(r.Context(), tokens.IDToken, "")
	if err != nil {
		log.Printf("Post-setup ID token verification failed: %v", err)
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated":   true,
			"passwordCreated": true,
			"user":            user,
		})
		return
	}

	verifiedUser.HasPassword = true
	verifiedUser.Providers = buildProviderList(true, providerName)
	h.setSessionCookies(w, tokens)

	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated":   true,
		"passwordCreated": true,
		"user":            verifiedUser,
	})
}

// reconcileOAuthCallbackUser provides defense-in-depth account linking and pre-hijacking cleanup
// during OAuth callback (essential for LocalStack and when PreSignUp Lambda wasn't triggered).
// It returns true if a confirmed native password user exists for this email.
func (h *Handler) reconcileOAuthCallbackUser(ctx context.Context, user *User) bool {
	if user == nil || user.Email == "" {
		return false
	}
	if !h.cfg.HasAWSAdminCredentials() {
		return user.HasPassword
	}

	records, err := h.cognito.ListUsersByEmail(ctx, user.Email)
	if err != nil {
		log.Printf("ListUsersByEmail failed during callback reconciliation: %v", err)
		return user.HasPassword
	}

	var confirmedNative *CognitoUserRecord
	for i := range records {
		u := &records[i]
		switch {
		case !u.IsExternalProvider() && strings.EqualFold(u.UserStatus, "UNCONFIRMED") && user.EmailVerified:
			// Pre-hijacking defense: delete unconfirmed native squatter once email is verified via OAuth.
			if delErr := h.cognito.AdminDeleteUser(ctx, u.Username); delErr != nil {
				log.Printf("Failed deleting unconfirmed squatter %s: %v", u.Username, delErr)
			}
		case !u.IsExternalProvider() && strings.EqualFold(u.UserStatus, "CONFIRMED") && u.EmailVerified():
			confirmedNative = u
		}
	}

	if confirmedNative == nil {
		return false
	}

	// If the OAuth callback produced a separate EXTERNAL_PROVIDER user alongside an existing
	// confirmed native password user (e.g., LocalStack without PreSignUp trigger), merge them now.
	providerName, providerUserID := extractOAuthProviderIdentity(user)
	if user.EmailVerified && providerName != "" && providerUserID != "" && user.Username != "" && user.Username != confirmedNative.Username {
		if err := h.cognito.AdminDisableProviderForUser(ctx, providerName, providerUserID); err != nil {
			if apiErr, ok := asCognitoError(err); !ok || !apiErr.IsType("UserNotFoundException") {
				log.Printf("Callback AdminDisableProviderForUser warning: %v", err)
			}
		}
		if err := h.cognito.AdminDeleteUser(ctx, user.Username); err != nil {
			if apiErr, ok := asCognitoError(err); !ok || !apiErr.IsType("UserNotFoundException") {
				log.Printf("Callback AdminDeleteUser(%s) warning: %v", user.Username, err)
			}
		}
		if err := h.cognito.AdminLinkProviderForUser(ctx, confirmedNative.Username, providerName, providerUserID); err != nil {
			log.Printf("Callback AdminLinkProviderForUser failed: %v", err)
		} else {
			var updates []CognitoAttribute
			if confirmedNative.Attr("name") == "" && user.Name != "" {
				updates = append(updates, CognitoAttribute{Name: "name", Value: user.Name})
			}
			if confirmedNative.Attr("picture") == "" && user.Picture != "" {
				updates = append(updates, CognitoAttribute{Name: "picture", Value: user.Picture})
			}
			if len(updates) > 0 {
				_ = h.cognito.AdminUpdateUserAttributes(ctx, confirmedNative.Username, updates)
			}
		}
	}

	return true
}

func (h *Handler) enrichUserAuthMethods(ctx context.Context, user *User) {
	if user == nil || user.Email == "" || !h.cfg.HasAWSAdminCredentials() {
		return
	}

	records, err := h.cognito.ListUsersByEmail(ctx, user.Email)
	if err != nil || len(records) == 0 {
		return
	}

	hasPassword := false
	providerSet := make(map[string]struct{})
	var oauthProviders []string

	for _, rec := range records {
		if !rec.IsExternalProvider() && strings.EqualFold(rec.UserStatus, "CONFIRMED") {
			hasPassword = true
		}
		for _, id := range rec.Identities() {
			if id.ProviderName != "" {
				if _, seen := providerSet[id.ProviderName]; !seen {
					providerSet[id.ProviderName] = struct{}{}
					oauthProviders = append(oauthProviders, id.ProviderName)
				}
			}
		}
		if rec.IsExternalProvider() && len(rec.Identities()) == 0 {
			if pName, _, ok := splitExternalUsername(rec.Username); ok {
				if _, seen := providerSet[pName]; !seen {
					providerSet[pName] = struct{}{}
					oauthProviders = append(oauthProviders, pName)
				}
			}
		}
	}

	user.HasPassword = hasPassword
	providers := make([]string, 0, len(oauthProviders)+1)
	if hasPassword {
		providers = append(providers, "password")
	}
	providers = append(providers, oauthProviders...)
	user.Providers = providers
}

func (h *Handler) enforcePostSecurity(w http.ResponseWriter, r *http.Request, action string) bool {
	if !h.isTrustedOrigin(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{
			"code":    "invalid_origin",
			"message": "Request origin is not allowed.",
		})
		return false
	}

	ct := strings.ToLower(strings.TrimSpace(r.Header.Get("Content-Type")))
	if !strings.HasPrefix(ct, "application/json") {
		writeJSON(w, http.StatusUnsupportedMediaType, map[string]any{
			"code":    "invalid_content_type",
			"message": "Content-Type must be application/json.",
		})
		return false
	}

	if !h.rateLimiter.Allow(r.Context(), action+":"+clientIP(r)) {
		writeJSON(w, http.StatusTooManyRequests, map[string]any{
			"code":    "rate_limited",
			"message": "Too many requests. Please wait a moment and try again.",
		})
		return false
	}

	return true
}

func (h *Handler) isTrustedOrigin(r *http.Request) bool {
	if origin := strings.TrimSpace(r.Header.Get("Origin")); origin != "" {
		return origin == h.cfg.FrontendURL
	}
	if fetchSite := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); fetchSite != "" {
		return fetchSite == "same-origin" || fetchSite == "same-site" || fetchSite == "none"
	}
	return true
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxAuthBodyBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{
			"code":    "invalid_json",
			"message": "Invalid JSON request body.",
		})
		return false
	}
	return true
}

func extractOAuthProviderIdentity(user *User) (providerName, providerUserID string) {
	if user == nil {
		return "", ""
	}
	if len(user.Identities) > 0 {
		id := user.Identities[0]
		if id.ProviderName != "" && id.UserID != "" {
			return id.ProviderName, id.UserID
		}
	}
	if pName, pUID, ok := splitExternalUsername(user.Username); ok {
		return pName, pUID
	}
	return "", ""
}

func splitExternalUsername(username string) (providerName, providerUserID string, ok bool) {
	sep := strings.IndexByte(username, '_')
	if sep <= 0 || sep == len(username)-1 {
		return "", "", false
	}
	rawProvider := username[:sep]
	uid := username[sep+1:]
	switch strings.ToLower(rawProvider) {
	case "google":
		return "Google", uid, true
	case "facebook":
		return "Facebook", uid, true
	case "loginwithamazon":
		return "LoginWithAmazon", uid, true
	case "signinwithapple":
		return "SignInWithApple", uid, true
	default:
		return rawProvider, uid, true
	}
}

func providerNameFromRecord(rec CognitoUserRecord, fallback string) string {
	if ids := rec.Identities(); len(ids) > 0 && ids[0].ProviderName != "" {
		return ids[0].ProviderName
	}
	if pName, _, ok := splitExternalUsername(rec.Username); ok {
		return pName
	}
	if fallback != "" {
		return fallback
	}
	return "OAuth"
}

func buildProviderList(hasPassword bool, oauthProvider string) []string {
	var providers []string
	if hasPassword {
		providers = append(providers, "password")
	}
	if oauthProvider != "" {
		providers = append(providers, oauthProvider)
	}
	return providers
}
