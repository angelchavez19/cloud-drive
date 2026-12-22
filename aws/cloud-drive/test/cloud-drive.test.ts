import * as cdk from 'aws-cdk-lib/core';
import { Match, Template } from 'aws-cdk-lib/assertions';
import { CloudDriveStack } from '../lib/cloud-drive-stack';

describe('CloudDriveStack Cognito Auth', () => {
  test('creates UserPool, Domain, and OAuth2 App Client without Google credentials', () => {
    const app = new cdk.App();
    const stack = new CloudDriveStack(app, 'TestStack', {
      cognitoDomainPrefix: 'test-cloud-drive',
      callbackUrls: ['http://localhost:8080/auth/callback'],
      logoutUrls: ['http://localhost:3000'],
      googleClientId: '',
      googleClientSecret: '',
    });

    const template = Template.fromStack(stack);

    template.hasResourceProperties('AWS::Cognito::UserPool', {
      UserPoolName: 'cloud-drive-users',
      UsernameAttributes: ['email'],
      AutoVerifiedAttributes: ['email'],
      MfaConfiguration: 'OPTIONAL',
      EnabledMfas: ['SOFTWARE_TOKEN_MFA'],
    });

    template.hasResourceProperties('AWS::Cognito::UserPoolDomain', {
      Domain: 'test-cloud-drive',
    });

    template.hasResourceProperties('AWS::Cognito::UserPoolClient', {
      ClientName: 'cloud-drive-web',
      GenerateSecret: false,
      AllowedOAuthFlowsUserPoolClient: true,
      AllowedOAuthFlows: ['code'],
      AllowedOAuthScopes: Match.arrayWith(['openid', 'email', 'profile']),
      CallbackURLs: ['http://localhost:8080/auth/callback'],
      LogoutURLs: ['http://localhost:3000'],
      SupportedIdentityProviders: ['COGNITO'],
    });

    template.resourceCountIs('AWS::Cognito::UserPoolIdentityProvider', 0);

    template.hasResourceProperties('AWS::Lambda::Function', {
      Runtime: 'nodejs22.x',
      Handler: 'index.handler',
    });

    template.hasResourceProperties('AWS::Cognito::UserPool', {
      LambdaConfig: {
        PreSignUp: Match.anyValue(),
      },
    });
  });

  test('grants PreSignUp Lambda least-privilege Cognito linking permissions', () => {
    const app = new cdk.App();
    const stack = new CloudDriveStack(app, 'TestLambdaPermsStack', {
      cognitoDomainPrefix: 'test-cloud-drive',
    });

    const template = Template.fromStack(stack);

    template.hasResourceProperties('AWS::IAM::Policy', {
      PolicyDocument: {
        Statement: Match.arrayWith([
          Match.objectLike({
            Action: Match.arrayWith([
              'cognito-idp:ListUsers',
              'cognito-idp:AdminLinkProviderForUser',
              'cognito-idp:AdminDeleteUser',
              'cognito-idp:AdminUpdateUserAttributes',
            ]),
            Effect: 'Allow',
          }),
        ]),
      },
    });
  });

  test('registers Google Identity Provider when credentials are provided', () => {
    const app = new cdk.App();
    const stack = new CloudDriveStack(app, 'TestGoogleStack', {
      cognitoDomainPrefix: 'test-cloud-drive',
      googleClientId: 'google-client-id-123',
      googleClientSecret: 'google-client-secret-456',
    });

    const template = Template.fromStack(stack);

    template.hasResourceProperties('AWS::Cognito::UserPoolIdentityProvider', {
      ProviderName: 'Google',
      ProviderType: 'Google',
      ProviderDetails: Match.objectLike({
        client_id: 'google-client-id-123',
        client_secret: 'google-client-secret-456',
        authorize_scopes: 'openid email profile',
      }),
    });

    template.hasResourceProperties('AWS::Cognito::UserPoolClient', {
      SupportedIdentityProviders: Match.arrayWith(['COGNITO', 'Google']),
    });
  });

  test('provisions private S3 files bucket with CORS and DynamoDB single-table with GSIs', () => {
    const app = new cdk.App();
    const stack = new CloudDriveStack(app, 'TestStorageStack', {
      cognitoDomainPrefix: 'test-cloud-drive',
      frontendOrigins: ['http://localhost:3000'],
      itemsTableName: 'cloud-drive-items',
    });

    const template = Template.fromStack(stack);

    template.hasResourceProperties('AWS::S3::Bucket', {
      VersioningConfiguration: {
        Status: 'Enabled',
      },
      PublicAccessBlockConfiguration: {
        BlockPublicAcls: true,
        BlockPublicPolicy: true,
        IgnorePublicAcls: true,
        RestrictPublicBuckets: true,
      },
      BucketEncryption: {
        ServerSideEncryptionConfiguration: Match.arrayWith([
          Match.objectLike({
            ServerSideEncryptionByDefault: {
              SSEAlgorithm: 'AES256',
            },
          }),
        ]),
      },
      CorsConfiguration: {
        CorsRules: Match.arrayWith([
          Match.objectLike({
            AllowedOrigins: ['http://localhost:3000'],
            AllowedMethods: Match.arrayWith(['GET', 'PUT', 'HEAD']),
          }),
        ]),
      },
    });

    template.hasResourceProperties('AWS::DynamoDB::GlobalTable', {
      TableName: 'cloud-drive-items',
      TimeToLiveSpecification: {
        AttributeName: 'ttl',
        Enabled: true,
      },
      KeySchema: [
        { AttributeName: 'PK', KeyType: 'HASH' },
        { AttributeName: 'SK', KeyType: 'RANGE' },
      ],
      GlobalSecondaryIndexes: Match.arrayWith([
        Match.objectLike({
          IndexName: 'GSI1',
          KeySchema: [
            { AttributeName: 'GSI1PK', KeyType: 'HASH' },
            { AttributeName: 'GSI1SK', KeyType: 'RANGE' },
          ],
        }),
        Match.objectLike({
          IndexName: 'GSI2',
          KeySchema: [
            { AttributeName: 'GSI2PK', KeyType: 'HASH' },
            { AttributeName: 'GSI2SK', KeyType: 'RANGE' },
          ],
        }),
      ]),
    });

    template.hasResourceProperties('AWS::SQS::Queue', {
      QueueName: 'cloud-drive-thumbnails-dlq',
    });

    template.hasResourceProperties('AWS::SQS::Queue', {
      QueueName: 'cloud-drive-thumbnails',
      VisibilityTimeout: 90,
      RedrivePolicy: Match.objectLike({
        maxReceiveCount: 3,
      }),
    });

    template.hasResourceProperties('Custom::S3BucketNotifications', {
      NotificationConfiguration: {
        QueueConfigurations: Match.arrayWith([
          Match.objectLike({
            Events: ['s3:ObjectCreated:*'],
            Filter: {
              Key: {
                FilterRules: [{ Name: 'prefix', Value: 'users/' }],
              },
            },
          }),
        ]),
      },
    });

    template.hasResourceProperties('AWS::SQS::Queue', {
      QueueName: 'cloud-drive-emails-dlq',
    });

    template.hasResourceProperties('AWS::SQS::Queue', {
      QueueName: 'cloud-drive-emails',
      VisibilityTimeout: 60,
      RedrivePolicy: Match.objectLike({
        maxReceiveCount: 3,
      }),
    });

    template.resourceCountIs('AWS::CloudWatch::Alarm', 4);
  });

  test('deploys ECS Fargate backend and frontend with HTTPS, native IAM Task Role, and ALB alarm', () => {
    const app = new cdk.App();
    const stack = new CloudDriveStack(app, 'TestProdDeployStack', {
      cognitoDomainPrefix: 'prod-cloud-drive',
      deployBackend: true,
      deployFrontend: true,
      backendImageUri: 'public.ecr.aws/example/clouddrive-api:latest',
      frontendImageUri: 'public.ecr.aws/example/clouddrive-web:latest',
      certificateArn:
        'arn:aws:acm:us-east-1:123456789012:certificate/12345678-1234-1234-1234-123456789012',
      apiDomainName: 'api.clouddrive.example.com',
      frontendDomainName: 'drive.clouddrive.example.com',
      hostedZoneId: 'Z1234567890ABC',
      hostedZoneName: 'clouddrive.example.com',
      sesFromEmail: 'no-reply@clouddrive.example.com',
    });

    const template = Template.fromStack(stack);

    template.resourceCountIs('AWS::ECS::Service', 2);
    template.hasResourceProperties('AWS::ECS::TaskDefinition', {
      ContainerDefinitions: Match.arrayWith([
        Match.objectLike({
          Environment: Match.arrayWith([
            {
              Name: 'FRONTEND_URL',
              Value: 'https://drive.clouddrive.example.com',
            },
            { Name: 'COOKIE_SECURE', Value: 'true' },
            { Name: 'SES_FROM_EMAIL', Value: 'no-reply@clouddrive.example.com' },
          ]),
        }),
      ]),
    });

    // Verify native IAM Task Role receives Cognito, S3, DynamoDB, SQS, and scoped SES grants
    template.hasResourceProperties('AWS::IAM::Policy', {
      PolicyDocument: {
        Statement: Match.arrayWith([
          Match.objectLike({
            Action: Match.arrayWith([
              'cognito-idp:ListUsers',
              'cognito-idp:AdminLinkProviderForUser',
            ]),
            Effect: 'Allow',
          }),
          Match.objectLike({
            Action: 'ses:SendEmail',
            Effect: 'Allow',
            Condition: {
              StringEquals: {
                'ses:FromAddress': 'no-reply@clouddrive.example.com',
              },
            },
          }),
        ]),
      },
    });

    // 4 core alarms + 1 ALB 5xx alarm, all wired to SNS alerts topic
    template.resourceCountIs('AWS::CloudWatch::Alarm', 5);
    template.hasResourceProperties('AWS::SNS::Topic', {
      TopicName: 'cloud-drive-alerts',
    });
  });

  test('wires all CloudWatch alarms to SNS topic with email and HTTPS webhook subscriptions', () => {
    const app = new cdk.App();
    const stack = new CloudDriveStack(app, 'TestAlertsStack', {
      cognitoDomainPrefix: 'alerts-cloud-drive',
      deployBackend: true,
      backendImageUri: 'public.ecr.aws/example/clouddrive-api:latest',
      alarmEmails: ['ops@example.com', 'oncall@example.com'],
      alarmWebhookUrl: 'https://hooks.example.com/sns/clouddrive',
    });

    const template = Template.fromStack(stack);

    template.hasResourceProperties('AWS::SNS::Topic', {
      TopicName: 'cloud-drive-alerts',
      DisplayName: 'CloudDrive Operational Alerts',
    });

    // TLS-only SNS topic policy
    template.hasResourceProperties('AWS::SNS::TopicPolicy', {
      PolicyDocument: {
        Statement: Match.arrayWith([
          Match.objectLike({
            Effect: 'Deny',
            Condition: {
              Bool: { 'aws:SecureTransport': 'false' },
            },
          }),
        ]),
      },
    });

    template.hasResourceProperties('AWS::SNS::Subscription', {
      Protocol: 'email',
      Endpoint: 'ops@example.com',
    });
    template.hasResourceProperties('AWS::SNS::Subscription', {
      Protocol: 'email',
      Endpoint: 'oncall@example.com',
    });
    template.hasResourceProperties('AWS::SNS::Subscription', {
      Protocol: 'https',
      Endpoint: 'https://hooks.example.com/sns/clouddrive',
    });

    const alarms = template.findResources('AWS::CloudWatch::Alarm');
    expect(Object.keys(alarms)).toHaveLength(5);
    for (const alarmDef of Object.values(alarms)) {
      const props = alarmDef.Properties as {
        AlarmActions?: unknown[];
        OKActions?: unknown[];
      };
      expect(props.AlarmActions).toHaveLength(1);
      expect(props.OKActions).toHaveLength(1);
    }
  });

  test('auto-provisions DNS-validated ACM certificate, HTTPS URLs, and data retention when configured', () => {
    const app = new cdk.App();
    const stack = new CloudDriveStack(app, 'TestManagedHttpsStack', {
      cognitoDomainPrefix: 'managed-https-drive',
      deployBackend: true,
      deployFrontend: true,
      backendImageUri: 'public.ecr.aws/example/clouddrive-api:latest',
      frontendImageUri: 'public.ecr.aws/example/clouddrive-web:latest',
      apiDomainName: 'api.clouddrive.example.com',
      frontendDomainName: 'drive.clouddrive.example.com',
      hostedZoneId: 'Z1234567890ABC',
      hostedZoneName: 'clouddrive.example.com',
      retainData: true,
    });

    const template = Template.fromStack(stack);

    template.hasResourceProperties('AWS::CertificateManager::Certificate', {
      DomainName: 'drive.clouddrive.example.com',
      SubjectAlternativeNames: ['api.clouddrive.example.com'],
      ValidationMethod: 'DNS',
    });

    template.hasResourceProperties('AWS::Cognito::UserPoolClient', {
      CallbackURLs: Match.arrayWith([
        'https://api.clouddrive.example.com/auth/callback',
      ]),
      LogoutURLs: Match.arrayWith(['https://drive.clouddrive.example.com']),
    });

    template.hasResourceProperties('AWS::S3::Bucket', {
      CorsConfiguration: {
        CorsRules: Match.arrayWith([
          Match.objectLike({
            AllowedOrigins: Match.arrayWith([
              'https://drive.clouddrive.example.com',
            ]),
          }),
        ]),
      },
    });

    template.hasResource('AWS::S3::Bucket', {
      DeletionPolicy: 'Retain',
      UpdateReplacePolicy: 'Retain',
    });

    template.hasResource('AWS::DynamoDB::GlobalTable', {
      DeletionPolicy: 'Retain',
      UpdateReplacePolicy: 'Retain',
      Properties: Match.objectLike({
        Replicas: Match.arrayWith([
          Match.objectLike({
            PointInTimeRecoverySpecification: {
              PointInTimeRecoveryEnabled: true,
            },
          }),
        ]),
      }),
    });
  });

  test('rejects non-HTTPS alarmWebhookUrl during synthesis', () => {
    const app = new cdk.App();
    expect(
      () =>
        new CloudDriveStack(app, 'TestInsecureWebhookStack', {
          cognitoDomainPrefix: 'insecure-webhook',
          alarmWebhookUrl: 'http://hooks.example.com/insecure',
        }),
    ).toThrow(/https:\/\//);
  });
});
