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
	CognitoRedirectURI    string
	CognitoLogoutURI      string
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
		CognitoEndpoint:       stripTrailingSlash(strings.TrimSpace(os.Getenv("COGNITO_ENDPOINT"))),
		CognitoIdentityProv:   provider,
		CognitoOAuthScopes:    getEnvDefault("COGNITO_OAUTH_SCOPES", "openid email profile"),
		CognitoRedirectURI:    redirectURI,
		CognitoLogoutURI:      logoutURI,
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

func getEnvDefault(key, fallback string) string {
	if val := strings.TrimSpace(os.Getenv(key)); val != "" {
		return val
	}
	return fallback
}

func stripTrailingSlash(s string) string {
	return strings.TrimRight(s, "/")
}
