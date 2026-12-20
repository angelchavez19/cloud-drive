package config

import (
	"bufio"
	"os"
	"strings"
)

type Config struct {
	Port                  string
	FrontendURL           string
	BackendURL            string
	CookieSecure          bool
	CognitoRegion         string
	CognitoUserPoolID     string
	CognitoClientID       string
	CognitoClientSecret   string
	CognitoDomain         string
	CognitoInternalDomain string
	CognitoEndpoint       string
	CognitoIdentityProv   string
	CognitoOAuthScopes    string
	CognitoOAuthPrompt    string
	CognitoRedirectURI    string
	CognitoLogoutURI      string
	AWSAccessKeyID        string
	AWSSecretAccessKey    string
	AWSSessionToken       string
	AutoConfirmLocal      bool
}

// LoadDotEnv loads KEY=VALUE pairs from a .env file if it exists without
// overriding environment variables already present in the process.
func LoadDotEnv(path string) {
	file, err := os.Open(path)
	if err != nil {
		return
	}
	defer file.Close()

	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		val = strings.TrimSpace(val)
		val = strings.Trim(val, `"'`)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); !exists {
			_ = os.Setenv(key, val)
		}
	}
}

func Load() Config {
	LoadDotEnv(".env")

	port := getEnvDefault("PORT", "8080")
	frontendURL := stripTrailingSlash(getEnvDefault("FRONTEND_URL", "http://localhost:3000"))
	backendURL := stripTrailingSlash(getEnvDefault("BACKEND_URL", "http://localhost:"+port))

	cognitoDomain := stripTrailingSlash(strings.TrimSpace(os.Getenv("COGNITO_DOMAIN")))
	cognitoInternal := stripTrailingSlash(strings.TrimSpace(os.Getenv("COGNITO_INTERNAL_DOMAIN")))
	if cognitoInternal == "" {
		cognitoInternal = cognitoDomain
	}

	// Default to "Google" so Cognito skips Hosted UI and redirects directly to Google.
	// If COGNITO_IDENTITY_PROVIDER is explicitly set to empty string, omit identity_provider.
	provider := "Google"
	if raw, ok := os.LookupEnv("COGNITO_IDENTITY_PROVIDER"); ok {
		provider = strings.TrimSpace(raw)
	}

	redirectURI := strings.TrimSpace(os.Getenv("COGNITO_REDIRECT_URI"))
	if redirectURI == "" {
		redirectURI = backendURL + "/auth/callback"
	}

	logoutURI := strings.TrimSpace(os.Getenv("COGNITO_LOGOUT_URI"))
	if logoutURI == "" {
		logoutURI = frontendURL
	}

	cookieSecure := strings.EqualFold(strings.TrimSpace(os.Getenv("COOKIE_SECURE")), "true") ||
		strings.HasPrefix(frontendURL, "https://")

	cognitoEndpoint := stripTrailingSlash(strings.TrimSpace(os.Getenv("COGNITO_ENDPOINT")))

	awsAccessKey := strings.TrimSpace(os.Getenv("AWS_ACCESS_KEY_ID"))
	awsSecretKey := strings.TrimSpace(os.Getenv("AWS_SECRET_ACCESS_KEY"))
	awsSessionToken := strings.TrimSpace(os.Getenv("AWS_SESSION_TOKEN"))

	// LocalStack accepts dummy credentials when none are explicitly configured.
	if cognitoEndpoint != "" && awsAccessKey == "" && awsSecretKey == "" {
		awsAccessKey = "test"
		awsSecretKey = "test"
	}

	autoConfirmLocal := strings.EqualFold(strings.TrimSpace(os.Getenv("AUTO_CONFIRM_LOCAL")), "true") &&
		isLocalEndpoint(cognitoEndpoint)

	return Config{
		Port:                  port,
		FrontendURL:           frontendURL,
		BackendURL:            backendURL,
		CookieSecure:          cookieSecure,
		CognitoRegion:         getEnvDefault("COGNITO_REGION", "us-east-1"),
		CognitoUserPoolID:     strings.TrimSpace(os.Getenv("COGNITO_USER_POOL_ID")),
		CognitoClientID:       strings.TrimSpace(os.Getenv("COGNITO_CLIENT_ID")),
		CognitoClientSecret:   strings.TrimSpace(os.Getenv("COGNITO_CLIENT_SECRET")),
		CognitoDomain:         cognitoDomain,
		CognitoInternalDomain: cognitoInternal,
		CognitoEndpoint:       cognitoEndpoint,
		CognitoIdentityProv:   provider,
		CognitoOAuthScopes:    getEnvDefault("COGNITO_OAUTH_SCOPES", "openid email profile"),
		CognitoOAuthPrompt:    strings.TrimSpace(os.Getenv("COGNITO_OAUTH_PROMPT")),
		CognitoRedirectURI:    redirectURI,
		CognitoLogoutURI:      logoutURI,
		AWSAccessKeyID:        awsAccessKey,
		AWSSecretAccessKey:    awsSecretKey,
		AWSSessionToken:       awsSessionToken,
		AutoConfirmLocal:      autoConfirmLocal,
	}
}

func (c Config) MissingCognitoVars() []string {
	var missing []string
	if c.CognitoUserPoolID == "" {
		missing = append(missing, "COGNITO_USER_POOL_ID")
	}
	if c.CognitoClientID == "" {
		missing = append(missing, "COGNITO_CLIENT_ID")
	}
	if c.CognitoDomain == "" {
		missing = append(missing, "COGNITO_DOMAIN")
	}
	return missing
}

func (c Config) MissingCognitoIDPVars() []string {
	var missing []string
	if c.CognitoUserPoolID == "" {
		missing = append(missing, "COGNITO_USER_POOL_ID")
	}
	if c.CognitoClientID == "" {
		missing = append(missing, "COGNITO_CLIENT_ID")
	}
	return missing
}

func (c Config) HasAWSAdminCredentials() bool {
	return c.AWSAccessKeyID != "" && c.AWSSecretAccessKey != ""
}

func isLocalEndpoint(endpoint string) bool {
	if endpoint == "" {
		return false
	}
	lower := strings.ToLower(endpoint)
	return strings.Contains(lower, "://localhost") ||
		strings.Contains(lower, "://127.0.0.1") ||
		strings.Contains(lower, "localstack")
}

func getEnvDefault(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return fallback
}

func stripTrailingSlash(s string) string {
	return strings.TrimRight(s, "/")
}
