package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"cloud-drive/backend/internal/auth"
	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/config"
	"cloud-drive/backend/internal/drive"
	"cloud-drive/backend/internal/lambdahttp"
	"cloud-drive/backend/internal/notify"
	"cloud-drive/backend/internal/thumbnail"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	cfg := config.Load()

	httpClient := &http.Client{Timeout: 15 * time.Second}
	awsCredProvider := awsclient.NewDefaultCredentialsProvider(awsclient.Credentials{
		AccessKeyID:     cfg.AWSAccessKeyID,
		SecretAccessKey: cfg.AWSSecretAccessKey,
		SessionToken:    cfg.AWSSessionToken,
	}, nil)

	cognitoClient := auth.NewCognitoClient(cfg, httpClient)
	cognitoClient.SetCredentialProvider(awsCredProvider)
	jwksVerifier := auth.NewJWKSVerifier(cfg, httpClient)
	authHandler := auth.NewHandler(cfg, cognitoClient, jwksVerifier)

	s3Client := awsclient.NewS3Client(awsclient.S3Config{
		Region:             cfg.AWSRegion,
		Bucket:             cfg.S3BucketName,
		Endpoint:           cfg.S3Endpoint,
		PublicEndpoint:     cfg.S3PublicEndpoint,
		ForcePathStyle:     cfg.S3ForcePathStyle,
		CredentialProvider: awsCredProvider,
	}, httpClient)
	dynamoClient := awsclient.NewDynamoDBClient(awsclient.DynamoConfig{
		Region:             cfg.AWSRegion,
		TableName:          cfg.DynamoDBTableName,
		Endpoint:           cfg.DynamoDBEndpoint,
		CredentialProvider: awsCredProvider,
	}, httpClient)
	if cfg.DynamoDBTableName != "" && awsCredProvider.Available() {
		authHandler.SetPasswordSetupStore(auth.NewDynamoPasswordSetupStore(dynamoClient, logger))
		authHandler.SetRateLimiter(auth.NewDynamoRateLimiter(dynamoClient, 20, time.Minute, logger))
		logger.Info("enabled DynamoDB multi-instance auth stores", "table", cfg.DynamoDBTableName)
	}
	driveStore := drive.NewStore(dynamoClient)
	driveService := drive.NewService(cfg, driveStore, s3Client)
	driveService.SetThumbnailEligibility(func(mimeType, fileName string) bool {
		return thumbnail.IsEligibleHint(mimeType, fileName) != thumbnail.KindNone
	})
	lambdaRuntimeAPI := strings.TrimSpace(os.Getenv("AWS_LAMBDA_RUNTIME_API"))
	isLambda := lambdaRuntimeAPI != ""

	shareMailer := notify.NewMailer(cfg, awsCredProvider, httpClient, logger)
	emailSQSClient := awsclient.NewSQSClient(awsclient.SQSConfig{
		Region:             cfg.AWSRegion,
		QueueURL:           cfg.SQSEmailQueueURL,
		CredentialProvider: awsCredProvider,
	}, &http.Client{Timeout: 30 * time.Second})
	emailDispatcher := notify.NewAsyncDispatcher(shareMailer, shareMailer.ProviderName(), emailSQSClient, logger)
	if isLambda && !emailSQSClient.Enabled() {
		// Inside Lambda without an SQS email queue, deliver synchronously before the
		// execution environment freezes at the end of the invocation.
		driveService.SetShareMailer(shareMailer)
	} else {
		driveService.SetShareMailer(emailDispatcher)
	}
	driveHandler := drive.NewHandler(cfg, driveService)

	sqsClient := awsclient.NewSQSClient(awsclient.SQSConfig{
		Region:             cfg.AWSRegion,
		QueueURL:           cfg.SQSThumbnailQueueURL,
		CredentialProvider: awsCredProvider,
	}, &http.Client{Timeout: 30 * time.Second})
	thumbProcessor := thumbnail.NewProcessor(s3Client, driveStore, cfg.ThumbnailMaxSourceBytes, logger)
	thumbWorker := thumbnail.NewWorker(sqsClient, thumbProcessor, logger)
	workerCtx, stopWorker := context.WithCancel(context.Background())
	defer stopWorker()
	if !isLambda {
		emailDispatcher.Start(workerCtx)
		if cfg.EnableEmbeddedThumbnailWorker && sqsClient.Enabled() {
			go thumbWorker.Run(workerCtx)
		} else if sqsClient.Enabled() {
			logger.Info("embedded thumbnail worker disabled; delegating thumbnail processing to dedicated worker/Lambda")
		}
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
	})
	authHandler.RegisterRoutes(mux)
	driveHandler.RegisterRoutes(mux, authHandler.RequireAuth)

	handler := withRequestLogging(logger,
		withSecurityHeaders(cfg.CookieSecure,
			withCORS(cfg.FrontendURL, mux),
		),
	)

	if isLambda {
		ctx, stopSig := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stopSig()
		if err := lambdahttp.Run(ctx, lambdaRuntimeAPI, handler, logger); err != nil && !errors.Is(err, context.Canceled) {
			logger.Error("lambda HTTP runtime failed", "error", err)
			os.Exit(1)
		}
		return
	}

	server := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
	}

	if missing := cfg.MissingCognitoVars(); len(missing) > 0 {
		logger.Warn("Cognito env vars not set yet", "missing", missing)
	}
	if missing := cfg.MissingStorageVars(); len(missing) > 0 {
		logger.Warn("Drive storage env vars not set yet", "missing", missing)
	}

	go func() {
		logger.Info("CloudDrive Go backend listening", "addr", "http://localhost:"+cfg.Port, "frontend", cfg.FrontendURL)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Error("server failed", "error", err)
			os.Exit(1)
		}
	}()

	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	<-stop

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		logger.Error("graceful shutdown failed", "error", err)
	}
	stopWorker()
	drainCtx, drainCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer drainCancel()
	emailDispatcher.Shutdown(drainCtx)
}

func withCORS(allowedOrigin string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin != "" && origin == allowedOrigin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		}

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		next.ServeHTTP(w, r)
	})
}

func withSecurityHeaders(hsts bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if hsts {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		next.ServeHTTP(w, r)
	})
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (sr *statusRecorder) WriteHeader(code int) {
	sr.status = code
	sr.ResponseWriter.WriteHeader(code)
}

func withRequestLogging(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		logger.Info("http_request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", rec.status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}
