package auth

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const cognitoServiceName = "cognito-idp"

type CognitoAPIError struct {
	StatusCode int
	Type       string
	Message    string
}

func (e *CognitoAPIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("cognito %s: %s", e.Type, e.Message)
	}
	return fmt.Sprintf("cognito %s (status %d)", e.Type, e.StatusCode)
}

func (e *CognitoAPIError) IsType(name string) bool {
	if e == nil {
		return false
	}
	return strings.EqualFold(e.Type, name) || strings.HasSuffix(e.Type, "#"+name)
}

func asCognitoError(err error) (*CognitoAPIError, bool) {
	var apiErr *CognitoAPIError
	if errors.As(err, &apiErr) {
		return apiErr, true
	}
	return nil, false
}

type CognitoAttribute struct {
	Name  string `json:"Name"`
	Value string `json:"Value"`
}

type CognitoUserRecord struct {
	Username   string             `json:"Username"`
	UserStatus string             `json:"UserStatus"`
	Enabled    bool               `json:"Enabled"`
	Attributes []CognitoAttribute `json:"Attributes"`
}

func (u CognitoUserRecord) Attr(name string) string {
	for _, a := range u.Attributes {
		if a.Name == name {
			return a.Value
		}
	}
	return ""
}

func (u CognitoUserRecord) IsExternalProvider() bool {
	return strings.EqualFold(u.UserStatus, "EXTERNAL_PROVIDER")
}

func (u CognitoUserRecord) EmailVerified() bool {
	return strings.EqualFold(u.Attr("email_verified"), "true")
}

func (u CognitoUserRecord) Identities() []CognitoIdentity {
	raw := strings.TrimSpace(u.Attr("identities"))
	if raw == "" {
		return nil
	}
	var ids []CognitoIdentity
	if err := json.Unmarshal([]byte(raw), &ids); err != nil {
		return nil
	}
	return ids
}

type SignUpResult struct {
	UserConfirmed bool   `json:"UserConfirmed"`
	UserSub       string `json:"UserSub"`
}

func (c *CognitoClient) idpEndpointURL() string {
	if c.cfg.CognitoEndpoint != "" {
		return c.cfg.CognitoEndpoint + "/"
	}
	return fmt.Sprintf("https://cognito-idp.%s.amazonaws.com/", c.cfg.CognitoRegion)
}

func (c *CognitoClient) secretHash(username string) string {
	if c.cfg.CognitoClientSecret == "" {
		return ""
	}
	mac := hmac.New(sha256.New, []byte(c.cfg.CognitoClientSecret))
	mac.Write([]byte(username + c.cfg.CognitoClientID))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil))
}

func (c *CognitoClient) callIDP(ctx context.Context, action string, reqBody any, respBody any, signAdmin bool) error {
	payload, err := json.Marshal(reqBody)
	if err != nil {
		return fmt.Errorf("marshaling Cognito %s request: %w", action, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.idpEndpointURL(), bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/x-amz-json-1.1")
	req.Header.Set("X-Amz-Target", "AWSCognitoIdentityProviderService."+action)

	if signAdmin {
		creds, err := c.credProv.Resolve(ctx)
		if err != nil {
			return errors.New("AWS IAM role or credentials are required for Cognito admin operations")
		}
		signAWSRequest(req, payload, c.cfg.CognitoRegion, cognitoServiceName, awsCredentials{
			AccessKeyID:     creds.AccessKeyID,
			SecretAccessKey: creds.SecretAccessKey,
			SessionToken:    creds.SessionToken,
		}, time.Now())
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("calling Cognito %s: %w", action, err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return fmt.Errorf("reading Cognito %s response: %w", action, err)
	}

	if resp.StatusCode != http.StatusOK {
		apiErr := parseCognitoAPIError(resp.StatusCode, resp.Header.Get("X-Amzn-Errortype"), body)
		return apiErr
	}

	if respBody != nil && len(bytes.TrimSpace(body)) > 0 {
		if err := json.Unmarshal(body, respBody); err != nil {
			return fmt.Errorf("decoding Cognito %s response: %w", action, err)
		}
	}
	return nil
}

func parseCognitoAPIError(status int, headerErrType string, body []byte) *CognitoAPIError {
	var parsed struct {
		Type    string `json:"__type"`
		Code    string `json:"code"`
		Message string `json:"message"`
		MsgAlt  string `json:"Message"`
	}
	_ = json.Unmarshal(body, &parsed)

	errType := parsed.Type
	if errType == "" {
		errType = parsed.Code
	}
	if errType == "" {
		errType = headerErrType
	}
	if idx := strings.LastIndex(errType, "#"); idx >= 0 {
		errType = errType[idx+1:]
	}
	if idx := strings.Index(errType, ":"); idx >= 0 {
		errType = errType[:idx]
	}

	msg := parsed.Message
	if msg == "" {
		msg = parsed.MsgAlt
	}
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}

	return &CognitoAPIError{
		StatusCode: status,
		Type:       errType,
		Message:    msg,
	}
}

func (c *CognitoClient) SignUp(ctx context.Context, email, password, name string) (*SignUpResult, error) {
	attrs := []CognitoAttribute{
		{Name: "email", Value: email},
	}
	if strings.TrimSpace(name) != "" {
		attrs = append(attrs, CognitoAttribute{Name: "name", Value: strings.TrimSpace(name)})
	}

	payload := map[string]any{
		"ClientId":       c.cfg.CognitoClientID,
		"Username":       email,
		"Password":       password,
		"UserAttributes": attrs,
	}
	if hash := c.secretHash(email); hash != "" {
		payload["SecretHash"] = hash
	}

	var result SignUpResult
	if err := c.callIDP(ctx, "SignUp", payload, &result, false); err != nil {
		return nil, err
	}
	return &result, nil
}

func (c *CognitoClient) ConfirmSignUp(ctx context.Context, email, code string) error {
	payload := map[string]any{
		"ClientId":         c.cfg.CognitoClientID,
		"Username":         email,
		"ConfirmationCode": code,
	}
	if hash := c.secretHash(email); hash != "" {
		payload["SecretHash"] = hash
	}
	return c.callIDP(ctx, "ConfirmSignUp", payload, nil, false)
}

func (c *CognitoClient) ResendConfirmationCode(ctx context.Context, email string) error {
	payload := map[string]any{
		"ClientId": c.cfg.CognitoClientID,
		"Username": email,
	}
	if hash := c.secretHash(email); hash != "" {
		payload["SecretHash"] = hash
	}
	return c.callIDP(ctx, "ResendConfirmationCode", payload, nil, false)
}

func (c *CognitoClient) ForgotPassword(ctx context.Context, email string) error {
	payload := map[string]any{
		"ClientId": c.cfg.CognitoClientID,
		"Username": email,
	}
	if hash := c.secretHash(email); hash != "" {
		payload["SecretHash"] = hash
	}
	return c.callIDP(ctx, "ForgotPassword", payload, nil, false)
}

func (c *CognitoClient) ConfirmForgotPassword(ctx context.Context, email, code, newPassword string) error {
	payload := map[string]any{
		"ClientId":         c.cfg.CognitoClientID,
		"Username":         email,
		"ConfirmationCode": code,
		"Password":         newPassword,
	}
	if hash := c.secretHash(email); hash != "" {
		payload["SecretHash"] = hash
	}
	return c.callIDP(ctx, "ConfirmForgotPassword", payload, nil, false)
}

func (c *CognitoClient) ChangePassword(ctx context.Context, accessToken, previousPassword, proposedPassword string) error {
	payload := map[string]any{
		"AccessToken":      accessToken,
		"PreviousPassword": previousPassword,
		"ProposedPassword": proposedPassword,
	}
	return c.callIDP(ctx, "ChangePassword", payload, nil, false)
}

func (c *CognitoClient) GlobalSignOut(ctx context.Context, accessToken string) error {
	if strings.TrimSpace(accessToken) == "" {
		return nil
	}
	payload := map[string]any{
		"AccessToken": accessToken,
	}
	return c.callIDP(ctx, "GlobalSignOut", payload, nil, false)
}

type AuthChallengeError struct {
	ChallengeName string
	Session       string
}

func (e *AuthChallengeError) Error() string {
	return fmt.Sprintf("cognito auth challenge required: %s", e.ChallengeName)
}

func asAuthChallengeError(err error) (*AuthChallengeError, bool) {
	var chErr *AuthChallengeError
	if errors.As(err, &chErr) {
		return chErr, true
	}
	return nil, false
}

func (c *CognitoClient) InitiatePasswordAuth(ctx context.Context, email, password string) (*TokenResponse, error) {
	authParams := map[string]string{
		"USERNAME": email,
		"PASSWORD": password,
	}
	if hash := c.secretHash(email); hash != "" {
		authParams["SECRET_HASH"] = hash
	}

	payload := map[string]any{
		"AuthFlow":       "USER_PASSWORD_AUTH",
		"ClientId":       c.cfg.CognitoClientID,
		"AuthParameters": authParams,
	}

	var raw struct {
		ChallengeName        string `json:"ChallengeName"`
		Session              string `json:"Session"`
		AuthenticationResult *struct {
			IDToken      string `json:"IdToken"`
			AccessToken  string `json:"AccessToken"`
			RefreshToken string `json:"RefreshToken"`
			ExpiresIn    int    `json:"ExpiresIn"`
			TokenType    string `json:"TokenType"`
		} `json:"AuthenticationResult"`
	}
	if err := c.callIDP(ctx, "InitiateAuth", payload, &raw, false); err != nil {
		return nil, err
	}
	if raw.AuthenticationResult == nil || raw.AuthenticationResult.IDToken == "" {
		if raw.ChallengeName != "" {
			return nil, &AuthChallengeError{
				ChallengeName: raw.ChallengeName,
				Session:       raw.Session,
			}
		}
		return nil, errors.New("Cognito InitiateAuth returned no tokens")
	}

	return &TokenResponse{
		IDToken:      raw.AuthenticationResult.IDToken,
		AccessToken:  raw.AuthenticationResult.AccessToken,
		RefreshToken: raw.AuthenticationResult.RefreshToken,
		ExpiresIn:    raw.AuthenticationResult.ExpiresIn,
		TokenType:    raw.AuthenticationResult.TokenType,
	}, nil
}

func (c *CognitoClient) RespondToSoftwareTokenMFA(ctx context.Context, email, session, totpCode string) (*TokenResponse, error) {
	responses := map[string]string{
		"USERNAME":                email,
		"SOFTWARE_TOKEN_MFA_CODE": totpCode,
	}
	if hash := c.secretHash(email); hash != "" {
		responses["SECRET_HASH"] = hash
	}

	payload := map[string]any{
		"ClientId":           c.cfg.CognitoClientID,
		"ChallengeName":      "SOFTWARE_TOKEN_MFA",
		"Session":            session,
		"ChallengeResponses": responses,
	}

	var raw struct {
		ChallengeName        string `json:"ChallengeName"`
		AuthenticationResult *struct {
			IDToken      string `json:"IdToken"`
			AccessToken  string `json:"AccessToken"`
			RefreshToken string `json:"RefreshToken"`
			ExpiresIn    int    `json:"ExpiresIn"`
			TokenType    string `json:"TokenType"`
		} `json:"AuthenticationResult"`
	}
	if err := c.callIDP(ctx, "RespondToAuthChallenge", payload, &raw, false); err != nil {
		return nil, err
	}
	if raw.AuthenticationResult == nil || raw.AuthenticationResult.IDToken == "" {
		return nil, errors.New("Cognito RespondToAuthChallenge returned no tokens")
	}

	return &TokenResponse{
		IDToken:      raw.AuthenticationResult.IDToken,
		AccessToken:  raw.AuthenticationResult.AccessToken,
		RefreshToken: raw.AuthenticationResult.RefreshToken,
		ExpiresIn:    raw.AuthenticationResult.ExpiresIn,
		TokenType:    raw.AuthenticationResult.TokenType,
	}, nil
}

func (c *CognitoClient) AssociateSoftwareToken(ctx context.Context, accessToken string) (string, error) {
	payload := map[string]any{
		"AccessToken": accessToken,
	}
	var resp struct {
		SecretCode string `json:"SecretCode"`
	}
	if err := c.callIDP(ctx, "AssociateSoftwareToken", payload, &resp, false); err != nil {
		return "", err
	}
	if strings.TrimSpace(resp.SecretCode) == "" {
		return "", errors.New("Cognito AssociateSoftwareToken returned empty SecretCode")
	}
	return strings.TrimSpace(resp.SecretCode), nil
}

func (c *CognitoClient) VerifySoftwareToken(ctx context.Context, accessToken, userCode, friendlyDeviceName string) error {
	payload := map[string]any{
		"AccessToken": accessToken,
		"UserCode":    userCode,
	}
	if strings.TrimSpace(friendlyDeviceName) != "" {
		payload["FriendlyDeviceName"] = strings.TrimSpace(friendlyDeviceName)
	}
	var resp struct {
		Status string `json:"Status"`
	}
	if err := c.callIDP(ctx, "VerifySoftwareToken", payload, &resp, false); err != nil {
		return err
	}
	if resp.Status != "" && !strings.EqualFold(resp.Status, "SUCCESS") {
		return errors.New("software token verification failed")
	}
	return nil
}

func (c *CognitoClient) SetUserMFAPreference(ctx context.Context, accessToken string, enabled bool) error {
	payload := map[string]any{
		"AccessToken": accessToken,
		"SoftwareTokenMfaSettings": map[string]any{
			"Enabled":      enabled,
			"PreferredMfa": enabled,
		},
	}
	return c.callIDP(ctx, "SetUserMFAPreference", payload, nil, false)
}

func (c *CognitoClient) GetUserMFAStatus(ctx context.Context, accessToken string) (bool, error) {
	if strings.TrimSpace(accessToken) == "" {
		return false, nil
	}
	payload := map[string]any{
		"AccessToken": accessToken,
	}
	var resp struct {
		PreferredMfaSetting string   `json:"PreferredMfaSetting"`
		UserMFASettingList  []string `json:"UserMFASettingList"`
	}
	if err := c.callIDP(ctx, "GetUser", payload, &resp, false); err != nil {
		return false, err
	}
	if strings.EqualFold(resp.PreferredMfaSetting, "SOFTWARE_TOKEN_MFA") {
		return true, nil
	}
	for _, setting := range resp.UserMFASettingList {
		if strings.EqualFold(setting, "SOFTWARE_TOKEN_MFA") {
			return true, nil
		}
	}
	return false, nil
}

func escapeCognitoFilter(val string) string {
	val = strings.ReplaceAll(val, `\`, `\\`)
	val = strings.ReplaceAll(val, `"`, `\"`)
	return val
}

func (c *CognitoClient) ListUsersByEmail(ctx context.Context, email string) ([]CognitoUserRecord, error) {
	normalized := normalizeEmail(email)
	payload := map[string]any{
		"UserPoolId": c.cfg.CognitoUserPoolID,
		"Filter":     fmt.Sprintf(`email = "%s"`, escapeCognitoFilter(normalized)),
	}
	var resp struct {
		Users []CognitoUserRecord `json:"Users"`
	}
	if err := c.callIDP(ctx, "ListUsers", payload, &resp, true); err != nil {
		return nil, err
	}

	matched := make([]CognitoUserRecord, 0, len(resp.Users))
	for _, u := range resp.Users {
		if normalizeEmail(u.Attr("email")) == normalized {
			matched = append(matched, u)
		}
	}
	return matched, nil
}

func (c *CognitoClient) AdminCreateUser(ctx context.Context, email, name, picture string) (*CognitoUserRecord, error) {
	attrs := []CognitoAttribute{
		{Name: "email", Value: email},
		{Name: "email_verified", Value: "true"},
	}
	if strings.TrimSpace(name) != "" {
		attrs = append(attrs, CognitoAttribute{Name: "name", Value: strings.TrimSpace(name)})
	}
	if strings.TrimSpace(picture) != "" {
		attrs = append(attrs, CognitoAttribute{Name: "picture", Value: strings.TrimSpace(picture)})
	}

	payload := map[string]any{
		"UserPoolId":     c.cfg.CognitoUserPoolID,
		"Username":       email,
		"UserAttributes": attrs,
		"MessageAction":  "SUPPRESS",
	}

	var resp struct {
		User CognitoUserRecord `json:"User"`
	}
	if err := c.callIDP(ctx, "AdminCreateUser", payload, &resp, true); err != nil {
		return nil, err
	}
	if resp.User.Username == "" {
		resp.User.Username = email
	}
	return &resp.User, nil
}

func (c *CognitoClient) AdminSetUserPassword(ctx context.Context, username, password string, permanent bool) error {
	payload := map[string]any{
		"UserPoolId": c.cfg.CognitoUserPoolID,
		"Username":   username,
		"Password":   password,
		"Permanent":  permanent,
	}
	return c.callIDP(ctx, "AdminSetUserPassword", payload, nil, true)
}

func (c *CognitoClient) AdminConfirmSignUp(ctx context.Context, username string) error {
	payload := map[string]any{
		"UserPoolId": c.cfg.CognitoUserPoolID,
		"Username":   username,
	}
	return c.callIDP(ctx, "AdminConfirmSignUp", payload, nil, true)
}

func (c *CognitoClient) AdminUpdateUserAttributes(ctx context.Context, username string, attrs []CognitoAttribute) error {
	payload := map[string]any{
		"UserPoolId":     c.cfg.CognitoUserPoolID,
		"Username":       username,
		"UserAttributes": attrs,
	}
	return c.callIDP(ctx, "AdminUpdateUserAttributes", payload, nil, true)
}

func (c *CognitoClient) AdminDeleteUser(ctx context.Context, username string) error {
	payload := map[string]any{
		"UserPoolId": c.cfg.CognitoUserPoolID,
		"Username":   username,
	}
	return c.callIDP(ctx, "AdminDeleteUser", payload, nil, true)
}

func (c *CognitoClient) AdminDisableProviderForUser(ctx context.Context, providerName, providerUserID string) error {
	payload := map[string]any{
		"UserPoolId": c.cfg.CognitoUserPoolID,
		"User": map[string]string{
			"ProviderName":           providerName,
			"ProviderAttributeName":  "Cognito_Subject",
			"ProviderAttributeValue": providerUserID,
		},
	}
	return c.callIDP(ctx, "AdminDisableProviderForUser", payload, nil, true)
}

func (c *CognitoClient) AdminLinkProviderForUser(ctx context.Context, nativeUsername, providerName, providerUserID string) error {
	payload := map[string]any{
		"UserPoolId": c.cfg.CognitoUserPoolID,
		"DestinationUser": map[string]string{
			"ProviderName":           "Cognito",
			"ProviderAttributeValue": nativeUsername,
		},
		"SourceUser": map[string]string{
			"ProviderName":           providerName,
			"ProviderAttributeName":  "Cognito_Subject",
			"ProviderAttributeValue": providerUserID,
		},
	}
	return c.callIDP(ctx, "AdminLinkProviderForUser", payload, nil, true)
}
