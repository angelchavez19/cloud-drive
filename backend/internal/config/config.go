package config

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

type Config struct {
	Port                  string
	FrontendURL           string
	BackendURL            string
	CookieSecure          bool
	AWSRegion             string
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

	// CloudDrive storage (S3 + DynamoDB)
	S3BucketName            string
	S3Endpoint              string
	S3PublicEndpoint        string
	S3ForcePathStyle        bool
	DynamoDBTableName       string
	DynamoDBEndpoint        string
	MaxUploadBytes          int64
	DefaultQuotaBytes       int64
	MultipartThresholdBytes int64
	MultipartPartSizeBytes  int64

	// Asynchronous thumbnail pipeline (SQS)
	SQSThumbnailQueueURL          string
	ThumbnailMaxSourceBytes       int64
	EnableEmbeddedThumbnailWorker bool

	// Outbound email notifications (Amazon SES or SMTP + optional SQS queue)
	SQSEmailQueueURL string
	SESFromEmail     string
	SESEndpoint      string
	SMTPHost         string
	SMTPPort         string
	SMTPUsername     string
	SMTPPassword     string
	SMTPFromEmail    string
	SMTPTLSPolicy    string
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
	s3Endpoint := stripTrailingSlash(strings.TrimSpace(os.Getenv("S3_ENDPOINT")))
	s3PublicEndpoint := stripTrailingSlash(strings.TrimSpace(os.Getenv("S3_PUBLIC_ENDPOINT")))
	if s3PublicEndpoint == "" {
		s3PublicEndpoint = s3Endpoint
	}
	dynamoEndpoint := stripTrailingSlash(strings.TrimSpace(os.Getenv("DYNAMODB_ENDPOINT")))
	sqsQueueURL := strings.TrimSpace(os.Getenv("SQS_THUMBNAIL_QUEUE_URL"))
	sqsEmailQueueURL := strings.TrimSpace(os.Getenv("SQS_EMAIL_QUEUE_URL"))
	sesEndpoint := stripTrailingSlash(strings.TrimSpace(os.Getenv("SES_ENDPOINT")))

	awsAccessKey := strings.TrimSpace(os.Getenv("AWS_ACCESS_KEY_ID"))
	awsSecretKey := strings.TrimSpace(os.Getenv("AWS_SECRET_ACCESS_KEY"))
	awsSessionToken := strings.TrimSpace(os.Getenv("AWS_SESSION_TOKEN"))

	// LocalStack accepts dummy credentials when none are explicitly configured.
	if (cognitoEndpoint != "" || s3Endpoint != "" || dynamoEndpoint != "" || sesEndpoint != "" || isLocalEndpoint(sqsQueueURL) || isLocalEndpoint(sqsEmailQueueURL)) && awsAccessKey == "" && awsSecretKey == "" {
		awsAccessKey = "test"
		awsSecretKey = "test"
	}

	autoConfirmLocal := strings.EqualFold(strings.TrimSpace(os.Getenv("AUTO_CONFIRM_LOCAL")), "true") &&
		isLocalEndpoint(cognitoEndpoint)

	cognitoRegion := getEnvDefault("COGNITO_REGION", "us-east-1")
	awsRegion := getEnvDefault("AWS_REGION", cognitoRegion)

	s3ForcePathStyle := s3Endpoint != ""
	if raw, ok := os.LookupEnv("S3_FORCE_PATH_STYLE"); ok && strings.TrimSpace(raw) != "" {
		s3ForcePathStyle = strings.EqualFold(strings.TrimSpace(raw), "true")
	}

	maxUploadBytes := getEnvInt64("DRIVE_MAX_UPLOAD_BYTES", 2*1024*1024*1024)          // 2 GB
	defaultQuotaBytes := getEnvInt64("DRIVE_DEFAULT_QUOTA_BYTES", 5*1024*1024*1024)    // 5 GB
	multipartThreshold := getEnvInt64("DRIVE_MULTIPART_THRESHOLD_BYTES", 20*1024*1024) // 20 MB
	multipartPartSize := getEnvInt64("DRIVE_MULTIPART_PART_SIZE_BYTES", 8*1024*1024)   // 8 MB (S3 min is 5 MB)
	if multipartPartSize < 5*1024*1024 {
		multipartPartSize = 5 * 1024 * 1024
	}
	thumbnailMaxSourceBytes := getEnvInt64("DRIVE_THUMBNAIL_MAX_SOURCE_BYTES", 25*1024*1024) // 25 MB
	enableEmbeddedThumbnailWorker := getEnvBoolDefault("ENABLE_EMBEDDED_THUMBNAIL_WORKER", true)

	return Config{
		Port:                    port,
		FrontendURL:             frontendURL,
		BackendURL:              backendURL,
		CookieSecure:            cookieSecure,
		AWSRegion:               awsRegion,
		CognitoRegion:           cognitoRegion,
		CognitoUserPoolID:       strings.TrimSpace(os.Getenv("COGNITO_USER_POOL_ID")),
		CognitoClientID:         strings.TrimSpace(os.Getenv("COGNITO_CLIENT_ID")),
		CognitoClientSecret:     strings.TrimSpace(os.Getenv("COGNITO_CLIENT_SECRET")),
		CognitoDomain:           cognitoDomain,
		CognitoInternalDomain:   cognitoInternal,
		CognitoEndpoint:         cognitoEndpoint,
		CognitoIdentityProv:     provider,
		CognitoOAuthScopes:      getEnvDefault("COGNITO_OAUTH_SCOPES", "openid email profile"),
		CognitoOAuthPrompt:      strings.TrimSpace(os.Getenv("COGNITO_OAUTH_PROMPT")),
		CognitoRedirectURI:      redirectURI,
		CognitoLogoutURI:        logoutURI,
		AWSAccessKeyID:          awsAccessKey,
		AWSSecretAccessKey:      awsSecretKey,
		AWSSessionToken:         awsSessionToken,
		AutoConfirmLocal:        autoConfirmLocal,
		S3BucketName:            strings.TrimSpace(os.Getenv("S3_BUCKET_NAME")),
		S3Endpoint:              s3Endpoint,
		S3PublicEndpoint:        s3PublicEndpoint,
		S3ForcePathStyle:        s3ForcePathStyle,
		DynamoDBTableName:       getEnvDefault("DYNAMODB_TABLE_NAME", "cloud-drive-items"),
		DynamoDBEndpoint:        dynamoEndpoint,
		MaxUploadBytes:          maxUploadBytes,
		DefaultQuotaBytes:       defaultQuotaBytes,
		MultipartThresholdBytes: multipartThreshold,
		MultipartPartSizeBytes:  multipartPartSize,
		SQSThumbnailQueueURL:          sqsQueueURL,
		ThumbnailMaxSourceBytes:       thumbnailMaxSourceBytes,
		EnableEmbeddedThumbnailWorker: enableEmbeddedThumbnailWorker,
		SQSEmailQueueURL:        sqsEmailQueueURL,
		SESFromEmail:            strings.TrimSpace(os.Getenv("SES_FROM_EMAIL")),
		SESEndpoint:             sesEndpoint,
		SMTPHost:                strings.TrimSpace(os.Getenv("SMTP_HOST")),
		SMTPPort:                getEnvDefault("SMTP_PORT", "587"),
		SMTPUsername:            strings.TrimSpace(os.Getenv("SMTP_USERNAME")),
		SMTPPassword:            strings.TrimSpace(os.Getenv("SMTP_PASSWORD")),
		SMTPFromEmail:           strings.TrimSpace(os.Getenv("SMTP_FROM_EMAIL")),
		SMTPTLSPolicy:           strings.ToLower(getEnvDefault("SMTP_TLS_POLICY", "auto")),
	}
}

func (c Config) MissingStorageVars() []string {
	var missing []string
	if c.S3BucketName == "" {
		missing = append(missing, "S3_BUCKET_NAME")
	}
	if c.DynamoDBTableName == "" {
		missing = append(missing, "DYNAMODB_TABLE_NAME")
	}
	return missing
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
	if c.AWSAccessKeyID != "" && c.AWSSecretAccessKey != "" {
		return true
	}
	return strings.TrimSpace(os.Getenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI")) != "" ||
		strings.TrimSpace(os.Getenv("AWS_CONTAINER_CREDENTIALS_FULL_URI")) != ""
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

func getEnvInt64(key string, fallback int64) int64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	val, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || val <= 0 {
		return fallback
	}
	return val
}

func getEnvBoolDefault(key string, fallback bool) bool {
	raw, ok := os.LookupEnv(key)
	if !ok {
		return fallback
	}
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "1", "yes", "on":
		return true
	case "false", "0", "no", "off":
		return false
	default:
		return fallback
	}
}

func stripTrailingSlash(s string) string {
	return strings.TrimRight(s, "/")
}
