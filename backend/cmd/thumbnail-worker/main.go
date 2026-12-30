package main

import (
	"context"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"cloud-drive/backend/internal/awsclient"
	"cloud-drive/backend/internal/config"
	"cloud-drive/backend/internal/drive"
	"cloud-drive/backend/internal/thumbnail"
)

// Dedicated CloudDrive thumbnail worker binary.
//
// Execution modes:
//   - AWS Lambda (provided.al2023): automatically active when AWS_LAMBDA_RUNTIME_API is set;
//     processes SQS event batches with Partial Batch Response (ReportBatchItemFailures).
//   - Standalone SQS worker: when AWS_LAMBDA_RUNTIME_API is unset; long-polls
//     SQS_THUMBNAIL_QUEUE_URL in an isolated process/container outside the HTTP API.
func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: slog.LevelInfo,
	}))
	slog.SetDefault(logger)

	cfg := config.Load()

	httpClient := &http.Client{Timeout: 30 * time.Second}
	awsCredProvider := awsclient.NewDefaultCredentialsProvider(awsclient.Credentials{
		AccessKeyID:     cfg.AWSAccessKeyID,
		SecretAccessKey: cfg.AWSSecretAccessKey,
		SessionToken:    cfg.AWSSessionToken,
	}, nil)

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

	driveStore := drive.NewStore(dynamoClient)
	processor := thumbnail.NewProcessor(s3Client, driveStore, cfg.ThumbnailMaxSourceBytes, logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if runtimeAPI := strings.TrimSpace(os.Getenv("AWS_LAMBDA_RUNTIME_API")); runtimeAPI != "" {
		if err := thumbnail.RunLambdaRuntime(ctx, runtimeAPI, processor, logger); err != nil && ctx.Err() == nil {
			logger.Error("lambda thumbnail runtime exited with error", "error", err)
			os.Exit(1)
		}
		return
	}

	sqsClient := awsclient.NewSQSClient(awsclient.SQSConfig{
		Region:             cfg.AWSRegion,
		QueueURL:           cfg.SQSThumbnailQueueURL,
		CredentialProvider: awsCredProvider,
	}, httpClient)

	if !sqsClient.Enabled() {
		logger.Error("SQS_THUMBNAIL_QUEUE_URL is required in standalone worker mode")
		os.Exit(1)
	}

	worker := thumbnail.NewWorker(sqsClient, processor, logger)
	worker.Run(ctx)
}
