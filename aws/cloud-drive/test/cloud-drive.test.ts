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
});
