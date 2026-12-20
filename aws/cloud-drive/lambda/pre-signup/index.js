'use strict';

let defaultDeps;

function getDefaultClient() {
  if (!defaultDeps) {
    // Available natively in the AWS Lambda Node.js 22.x runtime.
    const sdk = require('@aws-sdk/client-cognito-identity-provider');
    defaultDeps = {
      client: new sdk.CognitoIdentityProviderClient({}),
      ListUsersCommand: sdk.ListUsersCommand,
      AdminLinkProviderForUserCommand: sdk.AdminLinkProviderForUserCommand,
      AdminDeleteUserCommand: sdk.AdminDeleteUserCommand,
      AdminUpdateUserAttributesCommand: sdk.AdminUpdateUserAttributesCommand,
    };
  }
  return defaultDeps;
}

const KNOWN_PROVIDERS = {
  google: 'Google',
  facebook: 'Facebook',
  loginwithamazon: 'LoginWithAmazon',
  signinwithapple: 'SignInWithApple',
};

function parseExternalUsername(userName) {
  if (!userName || typeof userName !== 'string') {
    return null;
  }
  const sep = userName.indexOf('_');
  if (sep <= 0 || sep === userName.length - 1) {
    return null;
  }
  const rawProvider = userName.slice(0, sep);
  const providerUserId = userName.slice(sep + 1);
  const providerName =
    KNOWN_PROVIDERS[rawProvider.toLowerCase()] ?? rawProvider;
  return { providerName, providerUserId };
}

function escapeCognitoFilterValue(value) {
  return value.replace(/\\/g, '\\\\').replace(/"/g, '\\"');
}

function getAttr(user, name) {
  const attr = (user.Attributes || []).find((a) => a.Name === name);
  return attr?.Value ?? '';
}

function createPreSignUpHandler(depsProvider = getDefaultClient) {
  return async function handler(event) {
    if (event.triggerSource !== 'PreSignUp_ExternalProvider') {
      return event;
    }

    const attrs = event.request?.userAttributes ?? {};
    const email = String(attrs.email ?? '').trim().toLowerCase();
    const emailVerified =
      String(attrs.email_verified ?? '').toLowerCase() === 'true';

    if (!email) {
      throw new Error('External identity provider did not provide an email.');
    }

    // Security: never auto-link an unverified OAuth email to an existing account.
    if (!emailVerified) {
      throw new Error(
        'Email address must be verified by your identity provider before signing in.',
      );
    }

    const parsed = parseExternalUsername(event.userName);
    if (!parsed) {
      return event;
    }

    const {
      client,
      ListUsersCommand,
      AdminLinkProviderForUserCommand,
      AdminDeleteUserCommand,
      AdminUpdateUserAttributesCommand,
    } = await depsProvider();

    const listResp = await client.send(
      new ListUsersCommand({
        UserPoolId: event.userPoolId,
        Filter: `email = "${escapeCognitoFilterValue(email)}"`,
      }),
    );

    const matchingUsers = (listResp.Users || []).filter(
      (u) => getAttr(u, 'email').trim().toLowerCase() === email,
    );

    // Pre-hijacking defense: remove any unconfirmed native signup squatting on this verified email.
    const unconfirmedNatives = matchingUsers.filter(
      (u) => u.UserStatus === 'UNCONFIRMED',
    );
    for (const squatter of unconfirmedNatives) {
      if (squatter.Username) {
        await client.send(
          new AdminDeleteUserCommand({
            UserPoolId: event.userPoolId,
            Username: squatter.Username,
          }),
        );
      }
    }

    // Only auto-link to an existing CONFIRMED native user with verified email.
    const confirmedNative = matchingUsers.find(
      (u) =>
        u.UserStatus === 'CONFIRMED' &&
        getAttr(u, 'email_verified').toLowerCase() === 'true',
    );

    if (!confirmedNative?.Username) {
      return event;
    }

    await client.send(
      new AdminLinkProviderForUserCommand({
        UserPoolId: event.userPoolId,
        DestinationUser: {
          ProviderName: 'Cognito',
          ProviderAttributeValue: confirmedNative.Username,
        },
        SourceUser: {
          ProviderName: parsed.providerName,
          ProviderAttributeName: 'Cognito_Subject',
          ProviderAttributeValue: parsed.providerUserId,
        },
      }),
    );

    // Enrich native profile with missing name/picture from OAuth provider.
    const updates = [];
    if (!getAttr(confirmedNative, 'name') && attrs.name) {
      updates.push({ Name: 'name', Value: String(attrs.name) });
    }
    if (!getAttr(confirmedNative, 'picture') && attrs.picture) {
      updates.push({ Name: 'picture', Value: String(attrs.picture) });
    }
    if (updates.length > 0 && AdminUpdateUserAttributesCommand) {
      await client.send(
        new AdminUpdateUserAttributesCommand({
          UserPoolId: event.userPoolId,
          Username: confirmedNative.Username,
          UserAttributes: updates,
        }),
      );
    }

    return event;
  };
}

module.exports = {
  handler: createPreSignUpHandler(),
  createPreSignUpHandler,
  parseExternalUsername,
};
