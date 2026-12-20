import * as path from 'node:path';

type MockCommand = { kind: string; input: Record<string, unknown> };

function makeCommandClass(kind: string) {
  return class {
    readonly kind = kind;
    readonly input: Record<string, unknown>;
    constructor(input: Record<string, unknown>) {
      this.input = input;
    }
  };
}

// eslint-disable-next-line @typescript-eslint/no-require-imports
const preSignUp = require(
  path.join(__dirname, '..', 'lambda', 'pre-signup', 'index.js'),
) as {
  createPreSignUpHandler: (
    depsProvider: () => Promise<Record<string, unknown>>,
  ) => (event: Record<string, unknown>) => Promise<Record<string, unknown>>;
  parseExternalUsername: (
    userName: string,
  ) => { providerName: string; providerUserId: string } | null;
};

describe('PreSignUp ExternalProvider Lambda', () => {
  test('links verified Google sign-in to existing confirmed native user', async () => {
    const calls: MockCommand[] = [];

    const handler = preSignUp.createPreSignUpHandler(async () => ({
      client: {
        send: async (cmd: MockCommand) => {
          calls.push(cmd);
          if (cmd.kind === 'ListUsers') {
            return {
              Users: [
                {
                  Username: 'alice-native-uuid',
                  UserStatus: 'CONFIRMED',
                  Attributes: [
                    { Name: 'email', Value: 'alice@example.com' },
                    { Name: 'email_verified', Value: 'true' },
                  ],
                },
              ],
            };
          }
          return {};
        },
      },
      ListUsersCommand: makeCommandClass('ListUsers'),
      AdminLinkProviderForUserCommand: makeCommandClass('AdminLinkProviderForUser'),
      AdminDeleteUserCommand: makeCommandClass('AdminDeleteUser'),
      AdminUpdateUserAttributesCommand: makeCommandClass('AdminUpdateUserAttributes'),
    }));

    const event = {
      triggerSource: 'PreSignUp_ExternalProvider',
      userPoolId: 'us-east-1_pool',
      userName: 'google_11223344',
      request: {
        userAttributes: {
          email: 'Alice@Example.com',
          email_verified: 'true',
          name: 'Alice',
        },
      },
    };

    const result = await handler(event);
    expect(result).toBe(event);

    const linkCall = calls.find((c) => c.kind === 'AdminLinkProviderForUser');
    expect(linkCall?.input).toEqual({
      UserPoolId: 'us-east-1_pool',
      DestinationUser: {
        ProviderName: 'Cognito',
        ProviderAttributeValue: 'alice-native-uuid',
      },
      SourceUser: {
        ProviderName: 'Google',
        ProviderAttributeName: 'Cognito_Subject',
        ProviderAttributeValue: '11223344',
      },
    });
  });

  test('deletes unconfirmed native squatter instead of linking to it', async () => {
    const calls: MockCommand[] = [];

    const handler = preSignUp.createPreSignUpHandler(async () => ({
      client: {
        send: async (cmd: MockCommand) => {
          calls.push(cmd);
          if (cmd.kind === 'ListUsers') {
            return {
              Users: [
                {
                  Username: 'squatter-uuid',
                  UserStatus: 'UNCONFIRMED',
                  Attributes: [
                    { Name: 'email', Value: 'victim@gmail.com' },
                    { Name: 'email_verified', Value: 'false' },
                  ],
                },
              ],
            };
          }
          return {};
        },
      },
      ListUsersCommand: makeCommandClass('ListUsers'),
      AdminLinkProviderForUserCommand: makeCommandClass('AdminLinkProviderForUser'),
      AdminDeleteUserCommand: makeCommandClass('AdminDeleteUser'),
      AdminUpdateUserAttributesCommand: makeCommandClass('AdminUpdateUserAttributes'),
    }));

    await handler({
      triggerSource: 'PreSignUp_ExternalProvider',
      userPoolId: 'us-east-1_pool',
      userName: 'Google_998877',
      request: {
        userAttributes: {
          email: 'victim@gmail.com',
          email_verified: 'true',
        },
      },
    });

    expect(calls.some((c) => c.kind === 'AdminDeleteUser')).toBe(true);
    expect(calls.some((c) => c.kind === 'AdminLinkProviderForUser')).toBe(false);
  });

  test('rejects unverified external OAuth email', async () => {
    const handler = preSignUp.createPreSignUpHandler(async () => ({
      client: { send: async () => ({}) },
      ListUsersCommand: makeCommandClass('ListUsers'),
      AdminLinkProviderForUserCommand: makeCommandClass('AdminLinkProviderForUser'),
      AdminDeleteUserCommand: makeCommandClass('AdminDeleteUser'),
      AdminUpdateUserAttributesCommand: makeCommandClass('AdminUpdateUserAttributes'),
    }));

    await expect(
      handler({
        triggerSource: 'PreSignUp_ExternalProvider',
        userPoolId: 'us-east-1_pool',
        userName: 'Google_1234',
        request: {
          userAttributes: {
            email: 'unverified@example.com',
            email_verified: 'false',
          },
        },
      }),
    ).rejects.toThrow(/verified/i);
  });
});
