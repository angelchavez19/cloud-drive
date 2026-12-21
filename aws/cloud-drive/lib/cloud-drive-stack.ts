import * as path from 'node:path';
import * as cdk from 'aws-cdk-lib/core';
import * as cognito from 'aws-cdk-lib/aws-cognito';
import * as dynamodb from 'aws-cdk-lib/aws-dynamodb';
import * as iam from 'aws-cdk-lib/aws-iam';
import * as lambda from 'aws-cdk-lib/aws-lambda';
import * as s3 from 'aws-cdk-lib/aws-s3';
import * as s3n from 'aws-cdk-lib/aws-s3-notifications';
import * as sqs from 'aws-cdk-lib/aws-sqs';
import { Construct } from 'constructs';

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
   * When both googleClientId and googleClientSecret are set, Google federation is enabled.
   */
  readonly googleClientId?: string;
  /**
   * Google OAuth2 Client Secret (from Google Cloud Console).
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
}

export class CloudDriveStack extends cdk.Stack {
  public readonly userPool: cognito.UserPool;
  public readonly userPoolDomain: cognito.UserPoolDomain;
  public readonly userPoolClient: cognito.UserPoolClient;
  public readonly preSignUpLambda: lambda.Function;
  public readonly filesBucket: s3.Bucket;
  public readonly itemsTable: dynamodb.TableV2;
  public readonly thumbnailDeadLetterQueue: sqs.Queue;
  public readonly thumbnailQueue: sqs.Queue;

  constructor(scope: Construct, id: string, props: CloudDriveStackProps = {}) {
    super(scope, id, props);

    const domainPrefix =
      props.cognitoDomainPrefix ??
      process.env.COGNITO_DOMAIN_PREFIX ??
      'cloud-drive-auth';

    const callbackUrls =
      props.callbackUrls ??
      parseCsvEnv(process.env.COGNITO_CALLBACK_URLS, [
        'http://localhost:8080/auth/callback',
      ]);

    const logoutUrls =
      props.logoutUrls ??
      parseCsvEnv(process.env.COGNITO_LOGOUT_URLS, ['http://localhost:3000']);

    const googleClientId = props.googleClientId ?? process.env.GOOGLE_CLIENT_ID;
    const googleClientSecret =
      props.googleClientSecret ?? process.env.GOOGLE_CLIENT_SECRET;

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
      lambdaTriggers: {
        preSignUp: this.preSignUpLambda,
      },
      removalPolicy: cdk.RemovalPolicy.DESTROY,
    });

    this.userPoolDomain = this.userPool.addDomain('CloudDriveUserPoolDomain', {
      cognitoDomain: {
        domainPrefix,
      },
    });

    const supportedIdentityProviders: cognito.UserPoolClientIdentityProvider[] =
      [cognito.UserPoolClientIdentityProvider.COGNITO];

    let googleProvider: cognito.UserPoolIdentityProviderGoogle | undefined;

    if (googleClientId && googleClientSecret) {
      googleProvider = new cognito.UserPoolIdentityProviderGoogle(
        this,
        'GoogleIdentityProvider',
        {
          userPool: this.userPool,
          clientId: googleClientId,
          clientSecretValue: cdk.SecretValue.unsafePlainText(googleClientSecret),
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
      parseCsvEnv(process.env.FRONTEND_URL, logoutUrls);

    this.filesBucket = new s3.Bucket(this, 'CloudDriveFilesBucket', {
      bucketName: props.filesBucketName ?? (process.env.S3_BUCKET_NAME || undefined),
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
      ],
      removalPolicy: cdk.RemovalPolicy.DESTROY,
      autoDeleteObjects: true,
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
      removalPolicy: cdk.RemovalPolicy.DESTROY,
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
  }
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
