package auth

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/config"
)

type TokenResponse struct {
	IDToken      string `json:"id_token"`
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	TokenType    string `json:"token_type"`
}

type CognitoClient struct {
	cfg        config.Config
	httpClient *http.Client
	credProv   awsclient.CredentialProvider
}

func NewCognitoClient(cfg config.Config, httpClient *http.Client) *CognitoClient {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 10 * time.Second}
	}
	return &CognitoClient{
		cfg:        cfg,
		httpClient: httpClient,
		credProv: awsclient.NewDefaultCredentialsProvider(awsclient.Credentials{
			AccessKeyID:     cfg.AWSAccessKeyID,
			SecretAccessKey: cfg.AWSSecretAccessKey,
			SessionToken:    cfg.AWSSessionToken,
		}, nil),
	}
}

func (c *CognitoClient) SetCredentialProvider(provider awsclient.CredentialProvider) {
	if provider != nil {
		c.credProv = provider
	}
}

func (c *CognitoClient) BuildAuthorizeURL(state, nonce, codeChallenge, providerOverride string) string {
	return c.BuildAuthorizeURLWithPrompt(state, nonce, codeChallenge, providerOverride, "")
}

func (c *CognitoClient) BuildAuthorizeURLWithPrompt(state, nonce, codeChallenge, providerOverride, prompt string) string {
	query := url.Values{}
	query.Set("response_type", "code")
	query.Set("client_id", c.cfg.CognitoClientID)
	query.Set("redirect_uri", c.cfg.CognitoRedirectURI)
	query.Set("scope", c.cfg.CognitoOAuthScopes)
	query.Set("state", state)
	query.Set("nonce", nonce)
	query.Set("code_challenge", codeChallenge)
	query.Set("code_challenge_method", "S256")

	provider := providerOverride
	if provider == "" {
		provider = c.cfg.CognitoIdentityProv
	}
	if provider != "" {
		// Passing identity_provider skips Cognito's Hosted UI and goes straight to the provider (e.g. Google).
		query.Set("identity_provider", provider)
	}
	if prompt != "" {
		query.Set("prompt", prompt)
	}

	return c.cfg.CognitoDomain + "/oauth2/authorize?" + query.Encode()
}

func (c *CognitoClient) BuildLogoutURL() string {
	query := url.Values{}
	query.Set("client_id", c.cfg.CognitoClientID)
	query.Set("logout_uri", c.cfg.CognitoLogoutURI)
	return c.cfg.CognitoDomain + "/logout?" + query.Encode()
}

func (c *CognitoClient) ExchangeCode(ctx context.Context, code, codeVerifier string) (*TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("client_id", c.cfg.CognitoClientID)
	form.Set("code", code)
	form.Set("redirect_uri", c.cfg.CognitoRedirectURI)
	form.Set("code_verifier", codeVerifier)

	return c.postToken(ctx, form)
}

func (c *CognitoClient) RefreshTokens(ctx context.Context, refreshToken string) (*TokenResponse, error) {
	form := url.Values{}
	form.Set("grant_type", "refresh_token")
	form.Set("client_id", c.cfg.CognitoClientID)
	form.Set("refresh_token", refreshToken)

	return c.postToken(ctx, form)
}

func (c *CognitoClient) postToken(ctx context.Context, form url.Values) (*TokenResponse, error) {
	endpoint := c.cfg.CognitoInternalDomain + "/oauth2/token"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}

	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if c.cfg.CognitoClientSecret != "" {
		basic := base64.StdEncoding.EncodeToString([]byte(c.cfg.CognitoClientID + ":" + c.cfg.CognitoClientSecret))
		req.Header.Set("Authorization", "Basic "+basic)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("calling Cognito token endpoint: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("reading Cognito token response: %w", err)
	}

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Cognito token endpoint returned %d: %s", resp.StatusCode, string(body))
	}

	var tokens TokenResponse
	if err := json.Unmarshal(body, &tokens); err != nil {
		return nil, fmt.Errorf("decoding Cognito token response: %w", err)
	}
	return &tokens, nil
}
