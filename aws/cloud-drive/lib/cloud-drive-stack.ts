import * as path from 'node:path';
import * as cdk from 'aws-cdk-lib/core';
import * as cognito from 'aws-cdk-lib/aws-cognito';
import * as iam from 'aws-cdk-lib/aws-iam';
import * as lambda from 'aws-cdk-lib/aws-lambda';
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
}

export class CloudDriveStack extends cdk.Stack {
  public readonly userPool: cognito.UserPool;
  public readonly userPoolDomain: cognito.UserPoolDomain;
  public readonly userPoolClient: cognito.UserPoolClient;
  public readonly preSignUpLambda: lambda.Function;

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
