import { execFileSync } from 'node:child_process';
import * as path from 'node:path';
import * as cdk from 'aws-cdk-lib/core';
import * as acm from 'aws-cdk-lib/aws-certificatemanager';
import * as cloudwatch from 'aws-cdk-lib/aws-cloudwatch';
import * as cwActions from 'aws-cdk-lib/aws-cloudwatch-actions';
import * as cognito from 'aws-cdk-lib/aws-cognito';
import * as dynamodb from 'aws-cdk-lib/aws-dynamodb';
import * as ec2 from 'aws-cdk-lib/aws-ec2';
import * as ecs from 'aws-cdk-lib/aws-ecs';
import * as ecsPatterns from 'aws-cdk-lib/aws-ecs-patterns';
import * as elbv2 from 'aws-cdk-lib/aws-elasticloadbalancingv2';
import * as iam from 'aws-cdk-lib/aws-iam';
import * as lambda from 'aws-cdk-lib/aws-lambda';
import * as lambdaEventSources from 'aws-cdk-lib/aws-lambda-event-sources';
import * as route53 from 'aws-cdk-lib/aws-route53';
import * as route53Targets from 'aws-cdk-lib/aws-route53-targets';
import * as s3 from 'aws-cdk-lib/aws-s3';
import * as s3n from 'aws-cdk-lib/aws-s3-notifications';
import * as sns from 'aws-cdk-lib/aws-sns';
import * as snsSubscriptions from 'aws-cdk-lib/aws-sns-subscriptions';
import * as sqs from 'aws-cdk-lib/aws-sqs';
import { Construct } from 'constructs';

export type BackendComputeMode = 'fargate' | 'lambda';
export type DeploymentProfile = 'budget' | 'ha';

export interface CloudDriveStackProps extends cdk.StackProps {
  /**
   * Cognito User Pool domain prefix (must be globally unique in AWS;
   * in LocalStack it maps to http://<prefix>.auth.<region>.localhost.localstack.cloud:4566).
   */
  readonly cognitoDomainPrefix?: string;
  /**
   * Allowed OAuth2 callback URLs (where Cognito redirects with ?code=...).
   */
  readonly callbackUrls?: string[];
  /**
   * Allowed OAuth2 logout URLs.
   */
  readonly logoutUrls?: string[];
  /**
   * Google OAuth2 Client ID (from Google Cloud Console).
   * Pair with googleClientSecretName (recommended, Secrets Manager) to enable Google federation.
   */
  readonly googleClientId?: string;
  /**
   * AWS Secrets Manager secret name or ARN containing the Google OAuth2 client secret.
   * Resolved dynamically via CloudFormation (`SecretValue.secretsManager`) so secrets never
   * appear in synthesized templates or version control.
   */
  readonly googleClientSecretName?: string;
  /**
   * Optional JSON key inside the Secrets Manager secret (e.g. "client_secret").
   * Omit when the secret stores the raw client secret string directly.
   */
  readonly googleClientSecretJsonField?: string;
  /**
   * @deprecated Prefer `googleClientSecretName` (AWS Secrets Manager). Plaintext fallback is
   * only permitted for ephemeral/non-retained stacks (`retainData=false`).
   */
  readonly googleClientSecret?: string;
  /**
   * Allowed browser origins for direct S3 presigned URL uploads/downloads.
   */
  readonly frontendOrigins?: string[];
  /**
   * Optional explicit S3 bucket name for file storage.
   */
  readonly filesBucketName?: string;
  /**
   * Optional DynamoDB table name for file/folder metadata and user quotas.
   */
  readonly itemsTableName?: string;
  /**
   * Deploys the dedicated Go thumbnail worker as an ARM64 AWS Lambda (provided.al2023)
   * triggered by the thumbnail SQS queue with partial batch failure reporting.
   * Defaults to true ($0 idle cost; isolates image/document processing from the HTTP API).
   */
  readonly deployThumbnailLambda?: boolean;
  /**
   * Optional pre-built directory containing the Linux ARM64 `bootstrap` binary for the
   * thumbnail Lambda (skips Go/Docker bundling when set).
   */
  readonly thumbnailLambdaCodePath?: string;
  /**
   * When true, deploys the Go backend (via ECS Fargate or Serverless Lambda Function URL depending on `backendCompute`).
   */
  readonly deployBackend?: boolean;
  /**
   * Backend compute engine when `deployBackend=true`:
   * - `fargate` (default): ECS Fargate behind an ALB (supports both `budget` and `ha` profiles).
   * - `lambda`: Serverless Go API on AWS Lambda (ARM64 `provided.al2023`) + HTTPS Function URL
   *   ($0/mo idle, zero VPC/NAT/ALB; ideal when pairing with Next.js on Vercel or Cloudflare Pages).
   */
  readonly backendCompute?: BackendComputeMode;
  /**
   * Optional pre-built directory containing the Linux ARM64 `bootstrap` binary for the
   * backend Lambda (skips Go/Docker bundling when set; used when `backendCompute='lambda'`).
   */
  readonly backendLambdaCodePath?: string;
  /**
   * Cost vs high-availability profile for ECS Fargate deployments (`backendCompute='fargate'`):
   * - `budget` (default): Public subnets with 0 NAT Gateways, 1 task per service, and 1 shared ALB
   *   when `deployFrontend=true` (avoids ~$60–$70/mo of fixed NAT Gateway + second ALB + extra tasks).
   * - `ha`: Private subnets with 1 NAT Gateway, 2 tasks per service, and dedicated ALBs.
   */
  readonly deploymentProfile?: DeploymentProfile;
  /**
   * When true (requires deployBackend=true and backendCompute='fargate'), deploys the Next.js
   * frontend on ECS Fargate (sharing the single ALB in `budget` mode or its own ALB in `ha` mode).
   */
  readonly deployFrontend?: boolean;
  /**
   * Optional pre-built backend container image URI (defaults to building backend/Dockerfile).
   */
  readonly backendImageUri?: string;
  /**
   * Optional pre-built frontend container image URI (defaults to building frontend/web/Dockerfile).
   */
  readonly frontendImageUri?: string;
  /**
   * Optional ACM certificate ARN to enable HTTPS (with HTTP->HTTPS redirect and COOKIE_SECURE=true).
   */
  readonly certificateArn?: string;
  /**
   * Optional custom domain for the backend API (e.g. api.example.com).
   */
  readonly apiDomainName?: string;
  /**
   * Optional custom domain for the frontend web app (e.g. drive.example.com).
   */
  readonly frontendDomainName?: string;
  /**
   * Optional Route53 Hosted Zone ID & Name when wiring custom domains.
   * When set without certificateArn, a DNS-validated ACM certificate is automatically provisioned.
   */
  readonly hostedZoneId?: string;
  readonly hostedZoneName?: string;
  /**
   * Optional email addresses subscribed to the CloudWatch alarm SNS topic.
   */
  readonly alarmEmails?: string[];
  /**
   * Optional HTTPS webhook URL (e.g. Slack/PagerDuty/SNS HTTPS endpoint) subscribed to the alarm SNS topic.
   */
  readonly alarmWebhookUrl?: string;
  /**
   * Optional verified Amazon SES sender email for share invitation emails (SES_FROM_EMAIL).
   */
  readonly sesFromEmail?: string;
  /**
   * When true, retains Cognito UserPool, S3 bucket, and DynamoDB table on stack deletion,
   * enables DynamoDB Point-in-Time Recovery, and enforces Secrets Manager for Google OAuth secrets.
   */
  readonly retainData?: boolean;
}

export class CloudDriveStack extends cdk.Stack {
  public readonly userPool: cognito.UserPool;
  public readonly userPoolDomain: cognito.UserPoolDomain;
  public readonly userPoolClient: cognito.UserPoolClient;
  public readonly preSignUpLambda: lambda.Function;
  public readonly thumbnailLambda?: lambda.Function;
  public readonly filesBucket: s3.Bucket;
  public readonly itemsTable: dynamodb.TableV2;
  public readonly thumbnailDeadLetterQueue: sqs.Queue;
  public readonly thumbnailQueue: sqs.Queue;
  public readonly emailDeadLetterQueue: sqs.Queue;
  public readonly emailQueue: sqs.Queue;
  public readonly alertsTopic: sns.Topic;
  public readonly backendService?: ecsPatterns.ApplicationLoadBalancedFargateService;
  public readonly backendLambda?: lambda.Function;
  public readonly backendFunctionUrl?: lambda.FunctionUrl;
  public readonly frontendService?: ecsPatterns.ApplicationLoadBalancedFargateService;
  public readonly sharedFrontendFargateService?: ecs.FargateService;

  constructor(scope: Construct, id: string, props: CloudDriveStackProps = {}) {
    super(scope, id, props);

    const retainData =
      props.retainData ?? process.env.RETAIN_DATA === 'true';
    const dataRemovalPolicy = retainData
      ? cdk.RemovalPolicy.RETAIN
      : cdk.RemovalPolicy.DESTROY;

    const deployThumbnailLambda =
      props.deployThumbnailLambda ??
      process.env.DEPLOY_THUMBNAIL_LAMBDA !== 'false';
    const deployBackend =
      props.deployBackend ?? process.env.DEPLOY_BACKEND === 'true';
    const deployFrontend =
      props.deployFrontend ?? process.env.DEPLOY_FRONTEND === 'true';
    const backendCompute = parseBackendCompute(
      props.backendCompute ?? process.env.BACKEND_COMPUTE,
    );
    const deploymentProfile = parseDeploymentProfile(
      props.deploymentProfile ?? process.env.DEPLOYMENT_PROFILE,
    );

    if (deployFrontend && !deployBackend) {
      throw new Error('deployFrontend=true requires deployBackend=true');
    }
    if (deployFrontend && backendCompute === 'lambda') {
      throw new Error(
        'deployFrontend=true on ECS cannot be combined with backendCompute="lambda". Deploy Next.js on Vercel/Cloudflare Pages or use backendCompute="fargate".',
      );
    }

    const certArn =
      (props.certificateArn ?? process.env.ACM_CERTIFICATE_ARN ?? '').trim() ||
      undefined;
    const sesFromEmail =
      (props.sesFromEmail ?? process.env.SES_FROM_EMAIL ?? '').trim() ||
      undefined;
    const zoneId =
      (props.hostedZoneId ?? process.env.HOSTED_ZONE_ID ?? '').trim() ||
      undefined;
    const zoneName =
      (props.hostedZoneName ?? process.env.HOSTED_ZONE_NAME ?? '').trim() ||
      undefined;
    const apiDomain =
      (props.apiDomainName ?? process.env.API_DOMAIN_NAME ?? '').trim() ||
      undefined;
    const frontendDomain =
      (props.frontendDomainName ?? process.env.FRONTEND_DOMAIN_NAME ?? '').trim() ||
      undefined;

    const willHaveHttps = Boolean(
      backendCompute === 'lambda' ||
        certArn ||
        (zoneId && zoneName && (apiDomain || frontendDomain)),
    );
    const publicScheme = willHaveHttps ? 'https' : 'http';

    const defaultCallbackUrls = apiDomain
      ? [`${publicScheme}://${apiDomain}/auth/callback`]
      : ['http://localhost:8080/auth/callback'];
    const defaultLogoutUrls = frontendDomain
      ? [`${publicScheme}://${frontendDomain}`]
      : ['http://localhost:3000'];

    const domainPrefix =
      props.cognitoDomainPrefix ??
      process.env.COGNITO_DOMAIN_PREFIX ??
      'cloud-drive-auth';

    const callbackUrls =
      props.callbackUrls ??
      mergeUnique(
        apiDomain ? [`${publicScheme}://${apiDomain}/auth/callback`] : [],
        parseCsvEnv(process.env.COGNITO_CALLBACK_URLS, defaultCallbackUrls),
      );

    const logoutUrls =
      props.logoutUrls ??
      mergeUnique(
        frontendDomain ? [`${publicScheme}://${frontendDomain}`] : [],
        parseCsvEnv(process.env.COGNITO_LOGOUT_URLS, defaultLogoutUrls),
      );

    const googleClientId = (
      props.googleClientId ??
      process.env.GOOGLE_CLIENT_ID ??
      ''
    ).trim();
    const googleClientSecretName = (
      props.googleClientSecretName ??
      process.env.GOOGLE_CLIENT_SECRET_NAME ??
      ''
    ).trim();
    const googleClientSecretJsonField = (
      props.googleClientSecretJsonField ??
      process.env.GOOGLE_CLIENT_SECRET_JSON_FIELD ??
      ''
    ).trim();
    const googleClientSecretPlaintext = (
      props.googleClientSecret ??
      process.env.GOOGLE_CLIENT_SECRET ??
      ''
    ).trim();

    if (
      retainData &&
      googleClientId &&
      !googleClientSecretName &&
      googleClientSecretPlaintext
    ) {
      throw new Error(
        'Plaintext GOOGLE_CLIENT_SECRET is not allowed when retainData=true. Store the Google OAuth secret in AWS Secrets Manager and set GOOGLE_CLIENT_SECRET_NAME.',
      );
    }

    this.preSignUpLambda = new lambda.Function(
      this,
      'CognitoPreSignUpLinker',
      {
        runtime: lambda.Runtime.NODEJS_22_X,
        handler: 'index.handler',
        code: lambda.Code.fromAsset(
          path.join(__dirname, '..', 'lambda', 'pre-signup'),
        ),
        timeout: cdk.Duration.seconds(10),
        description:
          'Links verified external OAuth sign-ins to existing confirmed native Cognito users and blocks unconfirmed pre-hijacking.',
      },
    );

    // Scoped to user pools in this account/region to avoid a circular dependency
    // between the UserPool trigger and the Lambda execution role policy.
    this.preSignUpLambda.addToRolePolicy(
      new iam.PolicyStatement({
        actions: [
          'cognito-idp:ListUsers',
          'cognito-idp:AdminLinkProviderForUser',
          'cognito-idp:AdminDeleteUser',
          'cognito-idp:AdminUpdateUserAttributes',
        ],
        resources: [
          cdk.Arn.format(
            {
              service: 'cognito-idp',
              resource: 'userpool',
              resourceName: '*',
            },
            this,
          ),
        ],
      }),
    );

    this.userPool = new cognito.UserPool(this, 'CloudDriveUserPool', {
      userPoolName: 'cloud-drive-users',
      selfSignUpEnabled: true,
      signInAliases: {
        email: true,
      },
      autoVerify: {
        email: true,
      },
      standardAttributes: {
        email: {
          required: true,
          mutable: true,
        },
        fullname: {
          required: false,
          mutable: true,
        },
        profilePicture: {
          required: false,
          mutable: true,
        },
      },
      passwordPolicy: {
        minLength: 8,
        requireLowercase: true,
        requireUppercase: true,
        requireDigits: true,
        requireSymbols: false,
      },
      accountRecovery: cognito.AccountRecovery.EMAIL_ONLY,
      mfa: cognito.Mfa.OPTIONAL,
      mfaSecondFactor: {
        sms: false,
        otp: true,
      },
      lambdaTriggers: {
        preSignUp: this.preSignUpLambda,
      },
      removalPolicy: dataRemovalPolicy,
    });

    this.userPoolDomain = this.userPool.addDomain('CloudDriveUserPoolDomain', {
      cognitoDomain: {
        domainPrefix,
      },
    });

    const supportedIdentityProviders: cognito.UserPoolClientIdentityProvider[] =
      [cognito.UserPoolClientIdentityProvider.COGNITO];

    let googleProvider: cognito.UserPoolIdentityProviderGoogle | undefined;

    if (
      googleClientId &&
      (googleClientSecretName || googleClientSecretPlaintext)
    ) {
      const clientSecretValue = googleClientSecretName
        ? cdk.SecretValue.secretsManager(
            googleClientSecretName,
            googleClientSecretJsonField
              ? { jsonField: googleClientSecretJsonField }
              : undefined,
          )
        : cdk.SecretValue.unsafePlainText(googleClientSecretPlaintext);

      googleProvider = new cognito.UserPoolIdentityProviderGoogle(
        this,
        'GoogleIdentityProvider',
        {
          userPool: this.userPool,
          clientId: googleClientId,
          clientSecretValue,
          scopes: ['openid', 'email', 'profile'],
          attributeMapping: {
            email: cognito.ProviderAttribute.GOOGLE_EMAIL,
            emailVerified: cognito.ProviderAttribute.GOOGLE_EMAIL_VERIFIED,
            fullname: cognito.ProviderAttribute.GOOGLE_NAME,
            profilePicture: cognito.ProviderAttribute.GOOGLE_PICTURE,
          },
        },
      );

      supportedIdentityProviders.push(
        cognito.UserPoolClientIdentityProvider.GOOGLE,
      );
    }

    this.userPoolClient = this.userPool.addClient('CloudDriveWebClient', {
      userPoolClientName: 'cloud-drive-web',
      generateSecret: false, // Public OAuth2 client using Authorization Code + PKCE (S256)
      preventUserExistenceErrors: true,
      authFlows: {
        userPassword: true,
        userSrp: true,
      },
      oAuth: {
        flows: {
          authorizationCodeGrant: true,
        },
        scopes: [
          cognito.OAuthScope.OPENID,
          cognito.OAuthScope.EMAIL,
          cognito.OAuthScope.PROFILE,
        ],
        callbackUrls,
        logoutUrls,
      },
      supportedIdentityProviders,
      accessTokenValidity: cdk.Duration.hours(1),
      idTokenValidity: cdk.Duration.hours(1),
      refreshTokenValidity: cdk.Duration.days(30),
    });

    if (googleProvider) {
      this.userPoolClient.node.addDependency(googleProvider);
    }

    new cdk.CfnOutput(this, 'UserPoolId', {
      value: this.userPool.userPoolId,
      description: 'Cognito User Pool ID (COGNITO_USER_POOL_ID)',
    });

    new cdk.CfnOutput(this, 'UserPoolClientId', {
      value: this.userPoolClient.userPoolClientId,
      description: 'Cognito App Client ID (COGNITO_CLIENT_ID)',
    });

    new cdk.CfnOutput(this, 'CognitoDomainPrefix', {
      value: domainPrefix,
      description: 'Cognito User Pool Domain prefix',
    });

    new cdk.CfnOutput(this, 'CognitoOAuthBaseUrl', {
      value: this.userPoolDomain.baseUrl(),
      description: 'AWS Cognito OAuth2 base URL (COGNITO_DOMAIN in AWS)',
    });

    new cdk.CfnOutput(this, 'GoogleIdpCallbackUrl', {
      value: `${this.userPoolDomain.baseUrl()}/oauth2/idpresponse`,
      description:
        'Authorized redirect URI to register in Google Cloud Console (AWS)',
    });

    const frontendOrigins =
      props.frontendOrigins ??
      mergeUnique(
        frontendDomain ? [`${publicScheme}://${frontendDomain}`] : [],
        parseCsvEnv(process.env.FRONTEND_URL, logoutUrls),
      );

    this.filesBucket = new s3.Bucket(this, 'CloudDriveFilesBucket', {
      bucketName:
        props.filesBucketName ?? (process.env.S3_BUCKET_NAME || undefined),
      versioned: true,
      encryption: s3.BucketEncryption.S3_MANAGED,
      blockPublicAccess: s3.BlockPublicAccess.BLOCK_ALL,
      enforceSSL: true,
      cors: [
        {
          allowedMethods: [
            s3.HttpMethods.GET,
            s3.HttpMethods.PUT,
            s3.HttpMethods.HEAD,
          ],
          allowedOrigins: frontendOrigins,
          allowedHeaders: ['*'],
          exposedHeaders: ['ETag'],
          maxAge: 3600,
        },
      ],
      lifecycleRules: [
        {
          id: 'AbortIncompleteMultipartUploads',
          abortIncompleteMultipartUploadAfter: cdk.Duration.days(1),
        },
        {
          id: 'ExpireOldFileVersions',
          noncurrentVersionsToRetain: 10,
          noncurrentVersionExpiration: cdk.Duration.days(90),
        },
      ],
      removalPolicy: dataRemovalPolicy,
      autoDeleteObjects: !retainData,
    });

    this.itemsTable = new dynamodb.TableV2(this, 'CloudDriveItemsTable', {
      tableName:
        props.itemsTableName ??
        process.env.DYNAMODB_TABLE_NAME ??
        'cloud-drive-items',
      partitionKey: {
        name: 'PK',
        type: dynamodb.AttributeType.STRING,
      },
      sortKey: {
        name: 'SK',
        type: dynamodb.AttributeType.STRING,
      },
      timeToLiveAttribute: 'ttl',
      pointInTimeRecoverySpecification: retainData
        ? { pointInTimeRecoveryEnabled: true }
        : undefined,
      globalSecondaryIndexes: [
        {
          indexName: 'GSI1',
          partitionKey: {
            name: 'GSI1PK',
            type: dynamodb.AttributeType.STRING,
          },
          sortKey: {
            name: 'GSI1SK',
            type: dynamodb.AttributeType.STRING,
          },
          projectionType: dynamodb.ProjectionType.ALL,
        },
        {
          indexName: 'GSI2',
          partitionKey: {
            name: 'GSI2PK',
            type: dynamodb.AttributeType.STRING,
          },
          sortKey: {
            name: 'GSI2SK',
            type: dynamodb.AttributeType.STRING,
          },
          projectionType: dynamodb.ProjectionType.ALL,
        },
      ],
      removalPolicy: dataRemovalPolicy,
    });

    new cdk.CfnOutput(this, 'FilesBucketName', {
      value: this.filesBucket.bucketName,
      description: 'Private S3 bucket for CloudDrive user files (S3_BUCKET_NAME)',
    });

    new cdk.CfnOutput(this, 'ItemsTableName', {
      value: this.itemsTable.tableName,
      description:
        'DynamoDB single-table for CloudDrive metadata and quotas (DYNAMODB_TABLE_NAME)',
    });

    this.thumbnailDeadLetterQueue = new sqs.Queue(
      this,
      'CloudDriveThumbnailDLQ',
      {
        queueName: 'cloud-drive-thumbnails-dlq',
        retentionPeriod: cdk.Duration.days(14),
        encryption: sqs.QueueEncryption.SQS_MANAGED,
        enforceSSL: true,
        removalPolicy: cdk.RemovalPolicy.DESTROY,
      },
    );

    this.thumbnailQueue = new sqs.Queue(this, 'CloudDriveThumbnailQueue', {
      queueName: 'cloud-drive-thumbnails',
      visibilityTimeout: cdk.Duration.seconds(90),
      retentionPeriod: cdk.Duration.days(4),
      encryption: sqs.QueueEncryption.SQS_MANAGED,
      enforceSSL: true,
      deadLetterQueue: {
        queue: this.thumbnailDeadLetterQueue,
        maxReceiveCount: 3,
      },
      removalPolicy: cdk.RemovalPolicy.DESTROY,
    });

    // Strict "users/" prefix filter guarantees generated thumbnails under "thumbnails/"
    // never trigger recursive S3 ObjectCreated notifications.
    this.filesBucket.addEventNotification(
      s3.EventType.OBJECT_CREATED,
      new s3n.SqsDestination(this.thumbnailQueue),
      { prefix: 'users/' },
    );

    new cdk.CfnOutput(this, 'ThumbnailQueueUrl', {
      value: this.thumbnailQueue.queueUrl,
      description:
        'SQS queue URL receiving S3 ObjectCreated events for thumbnails (SQS_THUMBNAIL_QUEUE_URL)',
    });

    new cdk.CfnOutput(this, 'ThumbnailQueueArn', {
      value: this.thumbnailQueue.queueArn,
      description: 'SQS queue ARN for asynchronous thumbnail generation',
    });

    this.emailDeadLetterQueue = new sqs.Queue(this, 'CloudDriveEmailDLQ', {
      queueName: 'cloud-drive-emails-dlq',
      retentionPeriod: cdk.Duration.days(14),
      encryption: sqs.QueueEncryption.SQS_MANAGED,
      enforceSSL: true,
      removalPolicy: cdk.RemovalPolicy.DESTROY,
    });

    this.emailQueue = new sqs.Queue(this, 'CloudDriveEmailQueue', {
      queueName: 'cloud-drive-emails',
      visibilityTimeout: cdk.Duration.seconds(60),
      retentionPeriod: cdk.Duration.days(4),
      encryption: sqs.QueueEncryption.SQS_MANAGED,
      enforceSSL: true,
      deadLetterQueue: {
        queue: this.emailDeadLetterQueue,
        maxReceiveCount: 3,
      },
      removalPolicy: cdk.RemovalPolicy.DESTROY,
    });

    new cdk.CfnOutput(this, 'EmailQueueUrl', {
      value: this.emailQueue.queueUrl,
      description:
        'SQS queue URL for asynchronous share notification emails (SQS_EMAIL_QUEUE_URL)',
    });

    new cdk.CfnOutput(this, 'EmailQueueArn', {
      value: this.emailQueue.queueArn,
      description: 'SQS queue ARN for asynchronous share notification emails',
    });

    // SNS topic for CloudWatch alarm notifications (email / HTTPS webhook / AWS Chatbot)
    this.alertsTopic = new sns.Topic(this, 'CloudDriveAlertsTopic', {
      topicName: 'cloud-drive-alerts',
      displayName: 'CloudDrive Operational Alerts',
      enforceSSL: true,
    });

    const alarmEmails =
      props.alarmEmails ?? parseCsvEnv(process.env.ALARM_NOTIFICATION_EMAILS, []);
    for (const email of alarmEmails) {
      this.alertsTopic.addSubscription(
        new snsSubscriptions.EmailSubscription(email),
      );
    }

    const alarmWebhookUrl = (
      props.alarmWebhookUrl ??
      process.env.ALARM_WEBHOOK_URL ??
      ''
    ).trim();
    if (alarmWebhookUrl) {
      if (!alarmWebhookUrl.startsWith('https://')) {
        throw new Error(
          'ALARM_WEBHOOK_URL (alarmWebhookUrl) must use https://',
        );
      }
      this.alertsTopic.addSubscription(
        new snsSubscriptions.UrlSubscription(alarmWebhookUrl, {
          protocol: sns.SubscriptionProtocol.HTTPS,
        }),
      );
    }

    const snsAlarmAction = new cwActions.SnsAction(this.alertsTopic);

    new cdk.CfnOutput(this, 'AlertsTopicArn', {
      value: this.alertsTopic.topicArn,
      description:
        'SNS Topic ARN receiving CloudWatch alarm notifications (subscribe email, Slack/AWS Chatbot, or PagerDuty)',
    });

    // Dedicated serverless Go thumbnail worker Lambda (provided.al2023 on ARM64).
    // Isolates CPU/memory-intensive image and document decoding from the HTTP API container
    // at $0 idle cost.
    if (deployThumbnailLambda) {
      const thumbnailLambdaCode = createGoLambdaCode(
        './cmd/thumbnail-worker',
        props.thumbnailLambdaCodePath,
      );

      this.thumbnailLambda = new lambda.Function(
        this,
        'CloudDriveThumbnailWorker',
        {
          runtime: lambda.Runtime.PROVIDED_AL2023,
          architecture: lambda.Architecture.ARM_64,
          handler: 'bootstrap',
          code: thumbnailLambdaCode,
          memorySize: 1024,
          timeout: cdk.Duration.seconds(60),
          description:
            'Isolated Go thumbnail worker triggered by SQS S3 ObjectCreated events with partial batch failure reporting.',
          environment: {
            S3_BUCKET_NAME: this.filesBucket.bucketName,
            DYNAMODB_TABLE_NAME: this.itemsTable.tableName,
            DRIVE_THUMBNAIL_MAX_SOURCE_BYTES: String(25 * 1024 * 1024),
          },
        },
      );

      this.filesBucket.grantReadWrite(this.thumbnailLambda);
      this.itemsTable.grantReadWriteData(this.thumbnailLambda);
      this.thumbnailLambda.addEventSource(
        new lambdaEventSources.SqsEventSource(this.thumbnailQueue, {
          batchSize: 5,
          maxBatchingWindow: cdk.Duration.seconds(5),
          maxConcurrency: 5,
          reportBatchItemFailures: true,
        }),
      );

      const thumbnailLambdaAlarm = new cloudwatch.Alarm(
        this,
        'ThumbnailLambdaErrorsAlarm',
        {
          alarmDescription:
            'Triggers when the isolated Go thumbnail worker Lambda encounters execution errors.',
          metric: this.thumbnailLambda.metricErrors({
            period: cdk.Duration.minutes(5),
            statistic: 'Sum',
          }),
          threshold: 1,
          evaluationPeriods: 1,
          treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
        },
      );
      thumbnailLambdaAlarm.addAlarmAction(snsAlarmAction);
      thumbnailLambdaAlarm.addOkAction(snsAlarmAction);

      new cdk.CfnOutput(this, 'ThumbnailLambdaName', {
        value: this.thumbnailLambda.functionName,
        description: 'Dedicated Go thumbnail worker Lambda function name',
      });
    }

    // Core CloudWatch observability alarms
    const dlqAlarm = new cloudwatch.Alarm(this, 'ThumbnailDLQDepthAlarm', {
      alarmDescription:
        'Triggers when one or more failed thumbnail jobs land in the SQS Dead-Letter Queue.',
      metric:
        this.thumbnailDeadLetterQueue.metricApproximateNumberOfMessagesVisible({
          period: cdk.Duration.minutes(5),
          statistic: 'Maximum',
        }),
      threshold: 1,
      evaluationPeriods: 1,
      treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
    });
    dlqAlarm.addAlarmAction(snsAlarmAction);
    dlqAlarm.addOkAction(snsAlarmAction);

    const emailDlqAlarm = new cloudwatch.Alarm(this, 'EmailDLQDepthAlarm', {
      alarmDescription:
        'Triggers when one or more failed share email jobs land in the SQS Email Dead-Letter Queue.',
      metric:
        this.emailDeadLetterQueue.metricApproximateNumberOfMessagesVisible({
          period: cdk.Duration.minutes(5),
          statistic: 'Maximum',
        }),
      threshold: 1,
      evaluationPeriods: 1,
      treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
    });
    emailDlqAlarm.addAlarmAction(snsAlarmAction);
    emailDlqAlarm.addOkAction(snsAlarmAction);

    const preSignUpAlarm = new cloudwatch.Alarm(this, 'PreSignUpLambdaErrorsAlarm', {
      alarmDescription:
        'Triggers when the Cognito PreSignUp account-linking Lambda encounters execution errors.',
      metric: this.preSignUpLambda.metricErrors({
        period: cdk.Duration.minutes(5),
        statistic: 'Sum',
      }),
      threshold: 1,
      evaluationPeriods: 1,
      treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
    });
    preSignUpAlarm.addAlarmAction(snsAlarmAction);
    preSignUpAlarm.addOkAction(snsAlarmAction);

    const dynamoThrottleAlarm = new cloudwatch.Alarm(this, 'DynamoDBThrottleAlarm', {
      alarmDescription:
        'Triggers when DynamoDB throttles read or write requests on cloud-drive-items.',
      metric: new cloudwatch.Metric({
        namespace: 'AWS/DynamoDB',
        metricName: 'ThrottledRequests',
        dimensionsMap: { TableName: this.itemsTable.tableName },
        period: cdk.Duration.minutes(5),
        statistic: 'Sum',
      }),
      threshold: 5,
      evaluationPeriods: 1,
      treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
    });
    dynamoThrottleAlarm.addAlarmAction(snsAlarmAction);
    dynamoThrottleAlarm.addOkAction(snsAlarmAction);

    if (deployBackend) {
      const grantBackendPermissions = (grantee: iam.IGrantable) => {
        this.filesBucket.grantReadWrite(grantee);
        this.itemsTable.grantReadWriteData(grantee);
        if (!deployThumbnailLambda) {
          this.thumbnailQueue.grantConsumeMessages(grantee);
        }
        this.emailQueue.grantSendMessages(grantee);
        this.emailQueue.grantConsumeMessages(grantee);
        grantee.grantPrincipal.addToPrincipalPolicy(
          new iam.PolicyStatement({
            actions: [
              'cognito-idp:ListUsers',
              'cognito-idp:AdminCreateUser',
              'cognito-idp:AdminSetUserPassword',
              'cognito-idp:AdminDeleteUser',
              'cognito-idp:AdminDisableProviderForUser',
              'cognito-idp:AdminLinkProviderForUser',
              'cognito-idp:AdminUpdateUserAttributes',
            ],
            resources: [this.userPool.userPoolArn],
          }),
        );
        if (sesFromEmail) {
          grantee.grantPrincipal.addToPrincipalPolicy(
            new iam.PolicyStatement({
              actions: ['ses:SendEmail'],
              resources: ['*'],
              conditions: {
                StringEquals: {
                  'ses:FromAddress': sesFromEmail,
                },
              },
            }),
          );
        }
      };

      const buildBackendEnv = (
        frontendPublicUrl: string,
        backendPublicUrl: string | undefined,
        cookieSecure: boolean,
      ): Record<string, string> => ({
        PORT: '8080',
        AWS_REGION: this.region,
        COGNITO_REGION: this.region,
        COGNITO_USER_POOL_ID: this.userPool.userPoolId,
        COGNITO_CLIENT_ID: this.userPoolClient.userPoolClientId,
        COGNITO_DOMAIN: this.userPoolDomain.baseUrl(),
        COGNITO_IDENTITY_PROVIDER: googleProvider ? 'Google' : '',
        FRONTEND_URL: frontendPublicUrl,
        ...(backendPublicUrl ? { BACKEND_URL: backendPublicUrl } : {}),
        COOKIE_SECURE: cookieSecure ? 'true' : 'false',
        S3_BUCKET_NAME: this.filesBucket.bucketName,
        DYNAMODB_TABLE_NAME: this.itemsTable.tableName,
        ENABLE_EMBEDDED_THUMBNAIL_WORKER: deployThumbnailLambda
          ? 'false'
          : 'true',
        ...(!deployThumbnailLambda
          ? { SQS_THUMBNAIL_QUEUE_URL: this.thumbnailQueue.queueUrl }
          : {}),
        SQS_EMAIL_QUEUE_URL: this.emailQueue.queueUrl,
        ...(sesFromEmail ? { SES_FROM_EMAIL: sesFromEmail } : {}),
      });

      if (backendCompute === 'lambda') {
        // $0/mo idle serverless Go API on Lambda (ARM64 provided.al2023) + HTTPS Function URL.
        // Zero VPC, zero NAT Gateway, zero ALB — ideal with Next.js on Vercel or Cloudflare Pages.
        const frontendPublicUrl = frontendDomain
          ? `https://${frontendDomain}`
          : frontendOrigins[0];
        const backendPublicUrl = apiDomain ? `https://${apiDomain}` : undefined;
        const envVars = buildBackendEnv(frontendPublicUrl, backendPublicUrl, true);
        // AWS Lambda automatically provides AWS_REGION (setting it manually is forbidden).
        delete envVars.AWS_REGION;
        // Inside Lambda, deliver share emails synchronously via SES when configured instead
        // of polling an SQS queue in a frozen execution environment.
        delete envVars.SQS_EMAIL_QUEUE_URL;

        this.backendLambda = new lambda.Function(
          this,
          'CloudDriveBackendLambda',
          {
            runtime: lambda.Runtime.PROVIDED_AL2023,
            architecture: lambda.Architecture.ARM_64,
            handler: 'bootstrap',
            code: createGoLambdaCode('./cmd/server', props.backendLambdaCodePath),
            memorySize: 512,
            timeout: cdk.Duration.seconds(30),
            description:
              'Serverless CloudDrive Go HTTP API served via AWS Lambda Function URL ($0 idle cost).',
            environment: envVars,
          },
        );

        grantBackendPermissions(this.backendLambda);

        this.backendFunctionUrl = this.backendLambda.addFunctionUrl({
          authType: lambda.FunctionUrlAuthType.NONE,
        });

        const backendLambdaAlarm = new cloudwatch.Alarm(
          this,
          'BackendLambdaErrorsAlarm',
          {
            alarmDescription:
              'Triggers when the serverless CloudDrive Go API Lambda encounters execution errors.',
            metric: this.backendLambda.metricErrors({
              period: cdk.Duration.minutes(5),
              statistic: 'Sum',
            }),
            threshold: 5,
            evaluationPeriods: 1,
            treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
          },
        );
        backendLambdaAlarm.addAlarmAction(snsAlarmAction);
        backendLambdaAlarm.addOkAction(snsAlarmAction);

        new cdk.CfnOutput(this, 'BackendServiceUrl', {
          value: backendPublicUrl ?? this.backendFunctionUrl.url,
          description: 'CloudDrive Go backend AWS Lambda Function URL (HTTPS)',
        });
      } else {
        const isHa = deploymentProfile === 'ha';

        const vpc = isHa
          ? new ec2.Vpc(this, 'CloudDriveVpc', {
              maxAzs: 2,
              natGateways: 1,
            })
          : new ec2.Vpc(this, 'CloudDriveVpc', {
              maxAzs: 2,
              natGateways: 0,
              subnetConfiguration: [
                {
                  name: 'Public',
                  subnetType: ec2.SubnetType.PUBLIC,
                },
              ],
            });

        const cluster = new ecs.Cluster(this, 'CloudDriveCluster', {
          vpc,
          containerInsightsV2: isHa
            ? ecs.ContainerInsights.ENABLED
            : ecs.ContainerInsights.DISABLED,
        });

        const domainZone =
          zoneId && zoneName
            ? route53.HostedZone.fromHostedZoneAttributes(
                this,
                'CloudDriveHostedZone',
                { hostedZoneId: zoneId, zoneName },
              )
            : undefined;

        let certificate: acm.ICertificate | undefined;
        if (certArn) {
          certificate = acm.Certificate.fromCertificateArn(
            this,
            'CloudDriveCertificate',
            certArn,
          );
        } else if (domainZone && (apiDomain || frontendDomain)) {
          const primaryDomain = frontendDomain ?? apiDomain!;
          const altNames =
            frontendDomain && apiDomain && apiDomain !== frontendDomain
              ? [apiDomain]
              : undefined;
          certificate = new acm.Certificate(this, 'CloudDriveManagedCertificate', {
            domainName: primaryDomain,
            subjectAlternativeNames: altNames,
            validation: acm.CertificateValidation.fromDns(domainZone),
          });
        }

        const isHttps = Boolean(certificate);
        const frontendPublicUrl = frontendDomain
          ? `${isHttps ? 'https' : 'http'}://${frontendDomain}`
          : frontendOrigins[0];
        const backendPublicUrl = apiDomain
          ? `${isHttps ? 'https' : 'http'}://${apiDomain}`
          : undefined;

        const backendImage = props.backendImageUri
          ? ecs.ContainerImage.fromRegistry(props.backendImageUri)
          : ecs.ContainerImage.fromAsset(
              path.join(__dirname, '..', '..', '..', 'backend'),
            );

        this.backendService =
          new ecsPatterns.ApplicationLoadBalancedFargateService(
            this,
            'CloudDriveBackendService',
            {
              cluster,
              cpu: 256,
              memoryLimitMiB: 512,
              desiredCount: isHa ? 2 : 1,
              publicLoadBalancer: true,
              assignPublicIp: !isHa,
              taskSubnets: isHa
                ? { subnetType: ec2.SubnetType.PRIVATE_WITH_EGRESS }
                : { subnetType: ec2.SubnetType.PUBLIC },
              protocol: certificate
                ? elbv2.ApplicationProtocol.HTTPS
                : elbv2.ApplicationProtocol.HTTP,
              certificate,
              sslPolicy: certificate ? elbv2.SslPolicy.RECOMMENDED : undefined,
              redirectHTTP: Boolean(certificate),
              domainName: domainZone && apiDomain ? apiDomain : undefined,
              domainZone: domainZone && apiDomain ? domainZone : undefined,
              circuitBreaker: { rollback: true },
              taskImageOptions: {
                image: backendImage,
                containerPort: 8080,
                environment: buildBackendEnv(
                  frontendPublicUrl,
                  backendPublicUrl,
                  isHttps,
                ),
              },
            },
          );

        this.backendService.targetGroup.configureHealthCheck({
          path: '/health',
          interval: cdk.Duration.seconds(30),
          healthyHttpCodes: '200',
        });

        // Native IAM Task Role grants — zero static AWS credentials required in production.
        grantBackendPermissions(this.backendService.taskDefinition.taskRole);

        const alb5xxAlarm = new cloudwatch.Alarm(this, 'BackendAlb5xxAlarm', {
          alarmDescription:
            'Triggers when the CloudDrive Go backend returns 5+ HTTP 5xx responses within 5 minutes.',
          metric: this.backendService.loadBalancer.metrics.httpCodeTarget(
            elbv2.HttpCodeTarget.TARGET_5XX_COUNT,
            { period: cdk.Duration.minutes(5), statistic: 'Sum' },
          ),
          threshold: 5,
          evaluationPeriods: 1,
          treatMissingData: cloudwatch.TreatMissingData.NOT_BREACHING,
        });
        alb5xxAlarm.addAlarmAction(snsAlarmAction);
        alb5xxAlarm.addOkAction(snsAlarmAction);

        const resolvedBackendUrl =
          backendPublicUrl ??
          `${isHttps ? 'https' : 'http'}://${this.backendService.loadBalancer.loadBalancerDnsName}`;

        new cdk.CfnOutput(this, 'BackendServiceUrl', {
          value: resolvedBackendUrl,
          description: 'CloudDrive Go backend ALB / custom domain URL',
        });

        if (deployFrontend) {
          const frontendImage = props.frontendImageUri
            ? ecs.ContainerImage.fromRegistry(props.frontendImageUri)
            : ecs.ContainerImage.fromAsset(
                path.join(__dirname, '..', '..', '..', 'frontend', 'web'),
              );

          if (isHa) {
            this.frontendService =
              new ecsPatterns.ApplicationLoadBalancedFargateService(
                this,
                'CloudDriveFrontendService',
                {
                  cluster,
                  cpu: 256,
                  memoryLimitMiB: 512,
                  desiredCount: 2,
                  publicLoadBalancer: true,
                  protocol: certificate
                    ? elbv2.ApplicationProtocol.HTTPS
                    : elbv2.ApplicationProtocol.HTTP,
                  certificate,
                  sslPolicy: certificate ? elbv2.SslPolicy.RECOMMENDED : undefined,
                  redirectHTTP: Boolean(certificate),
                  domainName:
                    domainZone && frontendDomain ? frontendDomain : undefined,
                  domainZone:
                    domainZone && frontendDomain ? domainZone : undefined,
                  circuitBreaker: { rollback: true },
                  taskImageOptions: {
                    image: frontendImage,
                    containerPort: 3000,
                    environment: {
                      NODE_ENV: 'production',
                      NEXT_PUBLIC_API_URL: resolvedBackendUrl,
                      API_INTERNAL_URL: resolvedBackendUrl,
                    },
                  },
                },
              );

            this.frontendService.targetGroup.configureHealthCheck({
              path: '/',
              interval: cdk.Duration.seconds(30),
              healthyHttpCodes: '200-399',
            });

            new cdk.CfnOutput(this, 'FrontendServiceUrl', {
              value: frontendDomain
                ? `${isHttps ? 'https' : 'http'}://${frontendDomain}`
                : `${isHttps ? 'https' : 'http'}://${this.frontendService.loadBalancer.loadBalancerDnsName}`,
              description: 'CloudDrive Next.js frontend ALB / custom domain URL',
            });
          } else {
            // Budget profile: share the single ALB with the backend to eliminate ~$18/mo second ALB cost.
            const frontendTaskDef = new ecs.FargateTaskDefinition(
              this,
              'CloudDriveFrontendTaskDef',
              {
                cpu: 256,
                memoryLimitMiB: 512,
              },
            );
            frontendTaskDef.addContainer('web', {
              image: frontendImage,
              logging: ecs.LogDrivers.awsLogs({
                streamPrefix: 'CloudDriveFrontend',
              }),
              portMappings: [{ containerPort: 3000 }],
              environment: {
                NODE_ENV: 'production',
                NEXT_PUBLIC_API_URL: resolvedBackendUrl,
                API_INTERNAL_URL: resolvedBackendUrl,
              },
            });

            this.sharedFrontendFargateService = new ecs.FargateService(
              this,
              'CloudDriveFrontendService',
              {
                cluster,
                taskDefinition: frontendTaskDef,
                desiredCount: 1,
                assignPublicIp: true,
                vpcSubnets: { subnetType: ec2.SubnetType.PUBLIC },
                circuitBreaker: { rollback: true },
              },
            );

            const hasDistinctFrontendHost = Boolean(
              frontendDomain && frontendDomain !== apiDomain,
            );

            if (hasDistinctFrontendHost) {
              this.backendService.listener.addTargets(
                'CloudDriveFrontendTarget',
                {
                  port: 3000,
                  protocol: elbv2.ApplicationProtocol.HTTP,
                  targets: [this.sharedFrontendFargateService],
                  priority: 10,
                  conditions: [
                    elbv2.ListenerCondition.hostHeaders([frontendDomain!]),
                  ],
                  healthCheck: {
                    path: '/',
                    interval: cdk.Duration.seconds(30),
                    healthyHttpCodes: '200-399',
                  },
                },
              );

              if (domainZone) {
                new route53.ARecord(this, 'CloudDriveFrontendAliasRecord', {
                  zone: domainZone,
                  recordName: frontendDomain,
                  target: route53.RecordTarget.fromAlias(
                    new route53Targets.LoadBalancerTarget(
                      this.backendService.loadBalancer,
                    ),
                  ),
                });
              }
            } else {
              // Single host / raw ALB DNS: route API & auth paths to backend, everything else to Next.js.
              this.backendService.listener.addTargetGroups(
                'CloudDriveBackendApiPaths',
                {
                  priority: 10,
                  conditions: [
                    elbv2.ListenerCondition.pathPatterns([
                      '/api/*',
                      '/auth/*',
                      '/health',
                    ]),
                  ],
                  targetGroups: [this.backendService.targetGroup],
                },
              );

              this.backendService.listener.addTargets(
                'CloudDriveFrontendTarget',
                {
                  port: 3000,
                  protocol: elbv2.ApplicationProtocol.HTTP,
                  targets: [this.sharedFrontendFargateService],
                  priority: 20,
                  conditions: [elbv2.ListenerCondition.pathPatterns(['/*'])],
                  healthCheck: {
                    path: '/',
                    interval: cdk.Duration.seconds(30),
                    healthyHttpCodes: '200-399',
                  },
                },
              );
            }

            new cdk.CfnOutput(this, 'FrontendServiceUrl', {
              value: frontendDomain
                ? `${isHttps ? 'https' : 'http'}://${frontendDomain}`
                : `${isHttps ? 'https' : 'http'}://${this.backendService.loadBalancer.loadBalancerDnsName}`,
              description:
                'CloudDrive Next.js frontend URL (shared ALB in budget profile)',
            });
          }
        }
      }
    }
  }
}

function createGoLambdaCode(
  cmdPackage: string,
  prebuiltPath?: string,
): lambda.Code {
  if (prebuiltPath) {
    return lambda.Code.fromAsset(prebuiltPath);
  }

  const backendDir = path.join(__dirname, '..', '..', '..', 'backend');
  return lambda.Code.fromAsset(backendDir, {
    assetHashType: cdk.AssetHashType.SOURCE,
    bundling: {
      image: cdk.DockerImage.fromRegistry('golang:1.26-alpine'),
      command: [
        'sh',
        '-c',
        `CGO_ENABLED=0 GOOS=linux GOARCH=arm64 go build -trimpath -ldflags="-s -w" -o /asset-output/bootstrap ${cmdPackage}`,
      ],
      local: {
        tryBundle(outputDir: string): boolean {
          try {
            execFileSync(
              'go',
              [
                'build',
                '-trimpath',
                '-ldflags=-s -w',
                '-o',
                path.join(outputDir, 'bootstrap'),
                cmdPackage,
              ],
              {
                cwd: backendDir,
                env: {
                  ...process.env,
                  CGO_ENABLED: '0',
                  GOOS: 'linux',
                  GOARCH: 'arm64',
                },
                stdio: 'pipe',
              },
            );
            return true;
          } catch {
            return false;
          }
        },
      },
    },
  });
}

function parseBackendCompute(raw: string | undefined): BackendComputeMode {
  const normalized = (raw ?? 'fargate').trim().toLowerCase();
  if (normalized === '' || normalized === 'fargate') {
    return 'fargate';
  }
  if (normalized === 'lambda') {
    return 'lambda';
  }
  throw new Error(
    `Invalid backendCompute "${raw}". Expected "fargate" or "lambda".`,
  );
}

function parseDeploymentProfile(raw: string | undefined): DeploymentProfile {
  const normalized = (raw ?? 'budget').trim().toLowerCase();
  if (normalized === '' || normalized === 'budget') {
    return 'budget';
  }
  if (normalized === 'ha') {
    return 'ha';
  }
  throw new Error(
    `Invalid deploymentProfile "${raw}". Expected "budget" or "ha".`,
  );
}

function parseCsvEnv(value: string | undefined, fallback: string[]): string[] {
  if (!value) {
    return fallback;
  }

  const parsed = value
    .split(',')
    .map((item) => item.trim())
    .filter(Boolean);

  return parsed.length > 0 ? parsed : fallback;
}

function mergeUnique(...lists: string[][]): string[] {
  const seen = new Set<string>();
  const result: string[] = [];
  for (const list of lists) {
    for (const item of list) {
      if (!seen.has(item)) {
        seen.add(item);
        result.push(item);
      }
    }
  }
  return result;
}
