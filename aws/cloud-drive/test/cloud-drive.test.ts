import * as cdk from 'aws-cdk-lib/core';
import { Match, Template } from 'aws-cdk-lib/assertions';
import { CloudDriveStack } from '../lib/cloud-drive-stack';

function createTestApp(): cdk.App {
  return new cdk.App({
    context: {
      'aws:cdk:bundling-stacks': [],
    },
  });
}

describe('CloudDriveStack Cognito Auth', () => {
  test('creates UserPool, Domain, and OAuth2 App Client without Google credentials', () => {
    const app = createTestApp();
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
    const app = createTestApp();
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

  test('resolves Google OAuth client secret from AWS Secrets Manager without plaintext leakage', () => {
    const app = createTestApp();
    const stack = new CloudDriveStack(app, 'TestGoogleSecretsManagerStack', {
      cognitoDomainPrefix: 'test-cloud-drive',
      googleClientId: 'google-client-id-123',
      googleClientSecretName: 'cloud-drive/google-oauth',
      googleClientSecretJsonField: 'client_secret',
      retainData: true,
    });

    const template = Template.fromStack(stack);

    template.hasResourceProperties('AWS::Cognito::UserPoolIdentityProvider', {
      ProviderName: 'Google',
      ProviderType: 'Google',
      ProviderDetails: Match.objectLike({
        client_id: 'google-client-id-123',
        client_secret:
          '{{resolve:secretsmanager:cloud-drive/google-oauth:SecretString:client_secret::}}',
        authorize_scopes: 'openid email profile',
      }),
    });

    template.hasResourceProperties('AWS::Cognito::UserPoolClient', {
      SupportedIdentityProviders: Match.arrayWith(['COGNITO', 'Google']),
    });
  });

  test('rejects plaintext Google OAuth secret when retainData is true', () => {
    const app = createTestApp();
    expect(
      () =>
        new CloudDriveStack(app, 'TestPlaintextProdGuardStack', {
          cognitoDomainPrefix: 'test-cloud-drive',
          googleClientId: 'google-client-id-123',
          googleClientSecret: 'unsafe-plaintext-secret',
          retainData: true,
        }),
    ).toThrow(/Secrets Manager/i);
  });

  test('allows deprecated plaintext Google secret fallback for ephemeral stacks', () => {
    const app = createTestApp();
    const stack = new CloudDriveStack(app, 'TestGooglePlaintextFallbackStack', {
      cognitoDomainPrefix: 'test-cloud-drive',
      googleClientId: 'google-client-id-123',
      googleClientSecret: 'ephemeral-dev-secret',
      retainData: false,
    });

    const template = Template.fromStack(stack);

    template.hasResourceProperties('AWS::Cognito::UserPoolIdentityProvider', {
      ProviderName: 'Google',
      ProviderDetails: Match.objectLike({
        client_id: 'google-client-id-123',
        client_secret: 'ephemeral-dev-secret',
      }),
    });
  });

  test('provisions private S3 bucket, DynamoDB table, SQS queues, and isolated ARM64 Thumbnail Lambda', () => {
    const app = createTestApp();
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

    template.hasResourceProperties('AWS::Lambda::Function', {
      Runtime: 'provided.al2023',
      Handler: 'bootstrap',
      Architectures: ['arm64'],
      MemorySize: 1024,
      Timeout: 60,
    });

    template.hasResourceProperties('AWS::Lambda::EventSourceMapping', {
      BatchSize: 5,
      MaximumBatchingWindowInSeconds: 5,
      FunctionResponseTypes: ['ReportBatchItemFailures'],
      ScalingConfig: {
        MaximumConcurrency: 5,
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

    // 4 core alarms + 1 isolated Thumbnail Lambda errors alarm
    template.resourceCountIs('AWS::CloudWatch::Alarm', 5);
  });

  test('budget ECS profile uses 0 NAT Gateways, 1 shared ALB, 1 task/service, and disables embedded thumbnail worker', () => {
    const app = createTestApp();
    const stack = new CloudDriveStack(app, 'TestBudgetDeployStack', {
      cognitoDomainPrefix: 'budget-cloud-drive',
      deployBackend: true,
      deployFrontend: true,
      deploymentProfile: 'budget',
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

    template.resourceCountIs('AWS::EC2::NatGateway', 0);
    template.resourceCountIs('AWS::ElasticLoadBalancingV2::LoadBalancer', 1);
    template.resourceCountIs('AWS::ECS::Service', 2);

    const services = template.findResources('AWS::ECS::Service');
    for (const svc of Object.values(services)) {
      const props = svc.Properties as {
        DesiredCount?: number;
        NetworkConfiguration?: {
          AwsvpcConfiguration?: { AssignPublicIp?: string };
        };
      };
      expect(props.DesiredCount).toBe(1);
      expect(props.NetworkConfiguration?.AwsvpcConfiguration?.AssignPublicIp).toBe(
        'ENABLED',
      );
    }

    template.hasResourceProperties('AWS::ElasticLoadBalancingV2::ListenerRule', {
      Conditions: Match.arrayWith([
        Match.objectLike({
          Field: 'host-header',
          HostHeaderConfig: {
            Values: ['drive.clouddrive.example.com'],
          },
        }),
      ]),
    });

    template.hasResourceProperties('AWS::ECS::TaskDefinition', {
      ContainerDefinitions: Match.arrayWith([
        Match.objectLike({
          Environment: Match.arrayWith([
            {
              Name: 'FRONTEND_URL',
              Value: 'https://drive.clouddrive.example.com',
            },
            { Name: 'COOKIE_SECURE', Value: 'true' },
            { Name: 'ENABLE_EMBEDDED_THUMBNAIL_WORKER', Value: 'false' },
            { Name: 'SES_FROM_EMAIL', Value: 'no-reply@clouddrive.example.com' },
          ]),
        }),
      ]),
    });

    // 5 core alarms + 1 ALB 5xx alarm
    template.resourceCountIs('AWS::CloudWatch::Alarm', 6);
  });

  test('ha ECS profile deploys NAT Gateway, dedicated ALBs, 2 tasks/service, and IAM grants', () => {
    const app = createTestApp();
    const stack = new CloudDriveStack(app, 'TestHaProdDeployStack', {
      cognitoDomainPrefix: 'prod-cloud-drive',
      deployBackend: true,
      deployFrontend: true,
      deploymentProfile: 'ha',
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

    template.resourceCountIs('AWS::EC2::NatGateway', 1);
    template.resourceCountIs('AWS::ElasticLoadBalancingV2::LoadBalancer', 2);
    template.resourceCountIs('AWS::ECS::Service', 2);

    const services = template.findResources('AWS::ECS::Service');
    for (const svc of Object.values(services)) {
      const props = svc.Properties as { DesiredCount?: number };
      expect(props.DesiredCount).toBe(2);
    }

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

    // 5 core alarms + 1 ALB 5xx alarm, all wired to SNS alerts topic
    template.resourceCountIs('AWS::CloudWatch::Alarm', 6);
    template.hasResourceProperties('AWS::SNS::Topic', {
      TopicName: 'cloud-drive-alerts',
    });
  });

  test('lambda backendCompute deploys $0-idle Go Lambda Function URL with zero VPC, NAT Gateway, or ALB', () => {
    const app = createTestApp();
    const stack = new CloudDriveStack(app, 'TestLambdaApiStack', {
      cognitoDomainPrefix: 'lambda-cloud-drive',
      deployBackend: true,
      backendCompute: 'lambda',
      frontendOrigins: ['https://drive.vercel.app'],
    });

    const template = Template.fromStack(stack);

    template.resourceCountIs('AWS::EC2::VPC', 0);
    template.resourceCountIs('AWS::EC2::NatGateway', 0);
    template.resourceCountIs('AWS::ElasticLoadBalancingV2::LoadBalancer', 0);
    template.resourceCountIs('AWS::ECS::Service', 0);
    template.resourceCountIs('AWS::Lambda::Url', 1);

    template.hasResourceProperties('AWS::Lambda::Url', {
      AuthType: 'NONE',
    });

    template.hasResourceProperties('AWS::Lambda::Function', {
      Runtime: 'provided.al2023',
      Handler: 'bootstrap',
      Architectures: ['arm64'],
      MemorySize: 512,
      Timeout: 30,
      Environment: {
        Variables: Match.objectLike({
          FRONTEND_URL: 'https://drive.vercel.app',
          COOKIE_SECURE: 'true',
          ENABLE_EMBEDDED_THUMBNAIL_WORKER: 'false',
        }),
      },
    });

    // 5 core alarms + 1 Backend Lambda errors alarm
    template.resourceCountIs('AWS::CloudWatch::Alarm', 6);
  });

  test('rejects deployFrontend=true combined with backendCompute="lambda"', () => {
    const app = createTestApp();
    expect(
      () =>
        new CloudDriveStack(app, 'TestInvalidLambdaFrontend', {
          cognitoDomainPrefix: 'invalid-lambda',
          deployBackend: true,
          deployFrontend: true,
          backendCompute: 'lambda',
        }),
    ).toThrow(/lambda/i);
  });

  test('wires all CloudWatch alarms to SNS topic with email and HTTPS webhook subscriptions', () => {
    const app = createTestApp();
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
    expect(Object.keys(alarms)).toHaveLength(6);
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
    const app = createTestApp();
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
    const app = createTestApp();
    expect(
      () =>
        new CloudDriveStack(app, 'TestInsecureWebhookStack', {
          cognitoDomainPrefix: 'insecure-webhook',
          alarmWebhookUrl: 'http://hooks.example.com/insecure',
        }),
    ).toThrow(/https:\/\//);
  });
});
