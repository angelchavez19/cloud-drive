package awsclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

const credentialRefreshSkew = 5 * time.Minute

// CredentialProvider resolves AWS SigV4 credentials from static configuration
// or native AWS compute IAM roles (ECS Fargate, App Runner, EC2 IMDSv2).
type CredentialProvider interface {
	Resolve(ctx context.Context) (Credentials, error)
	Available() bool
}

type staticProvider struct {
	creds Credentials
}

func NewStaticCredentialsProvider(creds Credentials) CredentialProvider {
	return staticProvider{creds: creds}
}

func (p staticProvider) Resolve(_ context.Context) (Credentials, error) {
	if !p.creds.Valid() {
		return Credentials{}, errors.New("static AWS credentials are not configured")
	}
	return p.creds, nil
}

func (p staticProvider) Available() bool {
	return p.creds.Valid()
}

// DefaultCredentialsProvider implements the standard AWS credential chain:
// 1. Static credentials (env vars / LocalStack)
// 2. ECS Fargate / App Runner container credentials endpoint
// 3. EC2 IMDSv2 instance role metadata
type DefaultCredentialsProvider struct {
	static             Credentials
	containerURI       string
	containerAuthToken string
	imdsBaseURL        string
	httpClient         *http.Client
	nowFunc            func() time.Time

	mu        sync.RWMutex
	cached    Credentials
	expiresAt time.Time
}

func NewDefaultCredentialsProvider(static Credentials, httpClient *http.Client) *DefaultCredentialsProvider {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 3 * time.Second}
	}

	containerURI := resolveContainerCredentialsURI()
	authToken := resolveContainerAuthToken()

	return &DefaultCredentialsProvider{
		static:             static,
		containerURI:       containerURI,
		containerAuthToken: authToken,
		imdsBaseURL:        "http://169.254.169.254",
		httpClient:         httpClient,
		nowFunc:            time.Now,
	}
}

func (p *DefaultCredentialsProvider) Available() bool {
	return p.static.Valid() || p.containerURI != ""
}

func (p *DefaultCredentialsProvider) Resolve(ctx context.Context) (Credentials, error) {
	if p.static.Valid() {
		return p.static, nil
	}

	now := p.nowFunc().UTC()
	p.mu.RLock()
	if p.cached.Valid() && (p.expiresAt.IsZero() || now.Add(credentialRefreshSkew).Before(p.expiresAt)) {
		creds := p.cached
		p.mu.RUnlock()
		return creds, nil
	}
	p.mu.RUnlock()

	var (
		creds Credentials
		exp   time.Time
		err   error
	)
	if p.containerURI != "" {
		creds, exp, err = p.fetchContainerCredentials(ctx)
	} else {
		creds, exp, err = p.fetchIMDSv2Credentials(ctx)
	}
	if err != nil {
		return Credentials{}, err
	}

	p.mu.Lock()
	p.cached = creds
	p.expiresAt = exp
	p.mu.Unlock()
	return creds, nil
}

type awsMetadataCredResponse struct {
	AccessKeyID     string `json:"AccessKeyId"`
	SecretAccessKey string `json:"SecretAccessKey"`
	Token           string `json:"Token"`
	Expiration      string `json:"Expiration"`
}

func (p *DefaultCredentialsProvider) fetchContainerCredentials(ctx context.Context) (Credentials, time.Time, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.containerURI, nil)
	if err != nil {
		return Credentials{}, time.Time{}, err
	}
	if p.containerAuthToken != "" {
		req.Header.Set("Authorization", p.containerAuthToken)
	}

	resp, err := p.httpClient.Do(req)
	if err != nil {
		return Credentials{}, time.Time{}, fmt.Errorf("fetching ECS/App Runner IAM credentials: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if err != nil {
		return Credentials{}, time.Time{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return Credentials{}, time.Time{}, fmt.Errorf("container credentials endpoint returned status %d", resp.StatusCode)
	}
	return parseMetadataCredentials(body)
}

func (p *DefaultCredentialsProvider) fetchIMDSv2Credentials(ctx context.Context) (Credentials, time.Time, error) {
	tokenReq, err := http.NewRequestWithContext(ctx, http.MethodPut, p.imdsBaseURL+"/latest/api/token", nil)
	if err != nil {
		return Credentials{}, time.Time{}, err
	}
	tokenReq.Header.Set("X-aws-ec2-metadata-token-ttl-seconds", "21600")

	tokenResp, err := p.httpClient.Do(tokenReq)
	if err != nil {
		return Credentials{}, time.Time{}, fmt.Errorf("requesting IMDSv2 token: %w", err)
	}
	defer tokenResp.Body.Close()
	if tokenResp.StatusCode != http.StatusOK {
		return Credentials{}, time.Time{}, fmt.Errorf("IMDSv2 token endpoint returned status %d", tokenResp.StatusCode)
	}
	imdsTokenBytes, err := io.ReadAll(io.LimitReader(tokenResp.Body, 4096))
	if err != nil {
		return Credentials{}, time.Time{}, err
	}
	imdsToken := strings.TrimSpace(string(imdsTokenBytes))

	roleReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.imdsBaseURL+"/latest/meta-data/iam/security-credentials/", nil)
	if err != nil {
		return Credentials{}, time.Time{}, err
	}
	roleReq.Header.Set("X-aws-ec2-metadata-token", imdsToken)
	roleResp, err := p.httpClient.Do(roleReq)
	if err != nil {
		return Credentials{}, time.Time{}, fmt.Errorf("fetching IMDSv2 role name: %w", err)
	}
	defer roleResp.Body.Close()
	if roleResp.StatusCode != http.StatusOK {
		return Credentials{}, time.Time{}, fmt.Errorf("IMDSv2 role lookup returned status %d", roleResp.StatusCode)
	}
	roleBytes, err := io.ReadAll(io.LimitReader(roleResp.Body, 4096))
	if err != nil {
		return Credentials{}, time.Time{}, err
	}
	roleName := strings.TrimSpace(strings.Split(string(roleBytes), "\n")[0])
	if roleName == "" {
		return Credentials{}, time.Time{}, errors.New("no IAM role attached to EC2 instance")
	}

	credReq, err := http.NewRequestWithContext(ctx, http.MethodGet, p.imdsBaseURL+"/latest/meta-data/iam/security-credentials/"+roleName, nil)
	if err != nil {
		return Credentials{}, time.Time{}, err
	}
	credReq.Header.Set("X-aws-ec2-metadata-token", imdsToken)
	credResp, err := p.httpClient.Do(credReq)
	if err != nil {
		return Credentials{}, time.Time{}, fmt.Errorf("fetching IMDSv2 role credentials: %w", err)
	}
	defer credResp.Body.Close()
	if credResp.StatusCode != http.StatusOK {
		return Credentials{}, time.Time{}, fmt.Errorf("IMDSv2 role credentials returned status %d", credResp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(credResp.Body, 64*1024))
	if err != nil {
		return Credentials{}, time.Time{}, err
	}
	return parseMetadataCredentials(body)
}

func parseMetadataCredentials(body []byte) (Credentials, time.Time, error) {
	var parsed awsMetadataCredResponse
	if err := json.Unmarshal(body, &parsed); err != nil {
		return Credentials{}, time.Time{}, fmt.Errorf("decoding IAM credentials JSON: %w", err)
	}
	creds := Credentials{
		AccessKeyID:     strings.TrimSpace(parsed.AccessKeyID),
		SecretAccessKey: strings.TrimSpace(parsed.SecretAccessKey),
		SessionToken:    strings.TrimSpace(parsed.Token),
	}
	if !creds.Valid() {
		return Credentials{}, time.Time{}, errors.New("IAM metadata response missing credentials")
	}
	var exp time.Time
	if parsed.Expiration != "" {
		if t, err := time.Parse(time.RFC3339, parsed.Expiration); err == nil {
			exp = t.UTC()
		}
	}
	return creds, exp, nil
}

func resolveContainerCredentialsURI() string {
	if rel := strings.TrimSpace(os.Getenv("AWS_CONTAINER_CREDENTIALS_RELATIVE_URI")); rel != "" {
		return "http://169.254.170.2" + rel
	}
	return strings.TrimSpace(os.Getenv("AWS_CONTAINER_CREDENTIALS_FULL_URI"))
}

func resolveContainerAuthToken() string {
	if tok := strings.TrimSpace(os.Getenv("AWS_CONTAINER_AUTHORIZATION_TOKEN")); tok != "" {
		return tok
	}
	if path := strings.TrimSpace(os.Getenv("AWS_CONTAINER_AUTHORIZATION_TOKEN_FILE")); path != "" {
		if data, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(string(data))
		}
	}
	return ""
}
