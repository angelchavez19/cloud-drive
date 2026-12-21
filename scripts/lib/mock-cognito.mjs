import crypto from "node:crypto";
import http from "node:http";

const BASE32_ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";

export function encodeBase32(buf) {
  let bits = 0;
  let value = 0;
  let out = "";
  for (const byte of buf) {
    value = (value << 8) | byte;
    bits += 8;
    while (bits >= 5) {
      out += BASE32_ALPHABET[(value >>> (bits - 5)) & 31];
      bits -= 5;
    }
  }
  if (bits > 0) {
    out += BASE32_ALPHABET[(value << (5 - bits)) & 31];
  }
  return out;
}

export function decodeBase32(str) {
  const clean = str.toUpperCase().replace(/[^A-Z2-7]/g, "");
  let bits = 0;
  let value = 0;
  const out = [];
  for (const ch of clean) {
    const idx = BASE32_ALPHABET.indexOf(ch);
    if (idx < 0) continue;
    value = (value << 5) | idx;
    bits += 5;
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 0xff);
      bits -= 8;
    }
  }
  return Buffer.from(out);
}

/**
 * Generates an RFC 6238 6-digit TOTP code (HMAC-SHA1, 30-second window)
 * compatible with Google Authenticator, Authy, and 1Password.
 */
export function generateTotpCode(base32Secret, timeMs = Date.now(), stepOffset = 0) {
  const key = decodeBase32(base32Secret);
  const counter = Math.floor(timeMs / 1000 / 30) + stepOffset;
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(counter), 0);
  const hmac = crypto.createHmac("sha1", key).update(msg).digest();
  const offset = hmac[hmac.length - 1] & 0x0f;
  const binary =
    ((hmac[offset] & 0x7f) << 24) |
    ((hmac[offset + 1] & 0xff) << 16) |
    ((hmac[offset + 2] & 0xff) << 8) |
    (hmac[offset + 3] & 0xff);
  return String(binary % 1_000_000).padStart(6, "0");
}

function verifyTotpCode(base32Secret, code) {
  if (!base32Secret || !/^\d{6}$/.test(code)) return false;
  const now = Date.now();
  for (const skew of [-1, 0, 1]) {
    if (generateTotpCode(base32Secret, now, skew) === code) {
      return true;
    }
  }
  return false;
}

/**
 * Local Cognito-compatible IDP + OAuth2 + RFC 6238 TOTP + RS256 JWKS server
 * used for live LocalStack E2E tests and local development when LocalStack
 * Community does not include cognito-idp.
 */
export async function startMockCognitoServer() {
  const { publicKey, privateKey } = crypto.generateKeyPairSync("rsa", {
    modulusLength: 2048,
  });
  const pubJwk = publicKey.export({ format: "jwk" });
  const kid = "local-e2e-rsa-1";
  const poolId = "us-east-1_localE2E";
  const clientId = "local-e2e-client-id";

  const usersByEmail = new Map();
  const refreshTokens = new Map();
  const accessTokens = new Map();
  const mfaSessions = new Map();

  let baseUrl = "";

  function signJwt(payload) {
    const header = { alg: "RS256", kid, typ: "JWT" };
    const enc = (obj) =>
      Buffer.from(JSON.stringify(obj)).toString("base64url");
    const signingInput = `${enc(header)}.${enc(payload)}`;
    const sig = crypto
      .sign("RSA-SHA256", Buffer.from(signingInput), privateKey)
      .toString("base64url");
    return `${signingInput}.${sig}`;
  }

  function issueTokens(user) {
    const now = Math.floor(Date.now() / 1000);
    const idToken = signJwt({
      sub: user.sub,
      email: user.email,
      email_verified: user.emailVerified,
      name: user.name,
      "cognito:username": user.username,
      aud: clientId,
      iss: `${baseUrl}/${poolId}`,
      token_use: "id",
      auth_time: now,
      iat: now,
      exp: now + 3600,
    });
    const accessToken = `access_${crypto.randomBytes(16).toString("hex")}`;
    const refreshToken = `refresh_${crypto.randomBytes(16).toString("hex")}`;
    accessTokens.set(accessToken, user.email);
    refreshTokens.set(refreshToken, user.email);
    return {
      IdToken: idToken,
      AccessToken: accessToken,
      RefreshToken: refreshToken,
      ExpiresIn: 3600,
      TokenType: "Bearer",
    };
  }

  function cognitoErr(res, status, type, message) {
    res.writeHead(status, {
      "Content-Type": "application/x-amz-json-1.1",
      "X-Amzn-Errortype": type,
    });
    res.end(JSON.stringify({ __type: type, message }));
  }

  const server = http.createServer((req, res) => {
    const chunks = [];
    req.on("data", (c) => chunks.push(c));
    req.on("end", () => {
      const rawBody = Buffer.concat(chunks).toString("utf8");
      const url = new URL(req.url || "/", baseUrl || "http://127.0.0.1");

      if (req.method === "GET" && url.pathname === `/${poolId}/.well-known/jwks.json`) {
        res.writeHead(200, { "Content-Type": "application/json" });
        res.end(
          JSON.stringify({
            keys: [
              {
                kty: "RSA",
                kid,
                use: "sig",
                alg: "RS256",
                n: pubJwk.n,
                e: pubJwk.e,
              },
            ],
          }),
        );
        return;
      }

      if (req.method === "GET" && url.pathname === "/logout") {
        const logoutUri = url.searchParams.get("logout_uri") || "http://localhost:3000";
        res.writeHead(302, { Location: logoutUri });
        res.end();
        return;
      }

      if (req.method === "POST" && url.pathname === "/oauth2/token") {
        const params = new URLSearchParams(rawBody);
        const grantType = params.get("grant_type");
        if (grantType === "refresh_token") {
          const rt = params.get("refresh_token") || "";
          const email = refreshTokens.get(rt);
          const user = email ? usersByEmail.get(email) : null;
          if (!user) {
            res.writeHead(400, { "Content-Type": "application/json" });
            res.end(JSON.stringify({ error: "invalid_grant" }));
            return;
          }
          const tokens = issueTokens(user);
          res.writeHead(200, { "Content-Type": "application/json" });
          res.end(
            JSON.stringify({
              id_token: tokens.IdToken,
              access_token: tokens.AccessToken,
              refresh_token: tokens.RefreshToken,
              expires_in: tokens.ExpiresIn,
              token_type: tokens.TokenType,
            }),
          );
          return;
        }
        res.writeHead(400, { "Content-Type": "application/json" });
        res.end(JSON.stringify({ error: "unsupported_grant_type" }));
        return;
      }

      const target = String(req.headers["x-amz-target"] || "");
      const action = target.replace("AWSCognitoIdentityProviderService.", "");
      const body = rawBody ? JSON.parse(rawBody) : {};

      switch (action) {
        case "SignUp": {
          const email = String(body.Username || "").toLowerCase().trim();
          if (usersByEmail.has(email)) {
            return cognitoErr(res, 400, "UsernameExistsException", "User already exists");
          }
          const attrs = body.UserAttributes || [];
          const nameAttr = attrs.find((a) => a.Name === "name")?.Value || "";
          const user = {
            sub: crypto.randomUUID(),
            username: email,
            email,
            name: nameAttr,
            password: String(body.Password || ""),
            confirmed: false,
            emailVerified: false,
            pendingTotpSecret: "",
            totpSecret: "",
            mfaEnabled: false,
          };
          usersByEmail.set(email, user);
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end(JSON.stringify({ UserConfirmed: false, UserSub: user.sub }));
          return;
        }

        case "AdminConfirmSignUp": {
          const email = String(body.Username || "").toLowerCase().trim();
          const user = usersByEmail.get(email);
          if (!user) {
            return cognitoErr(res, 400, "UserNotFoundException", "User not found");
          }
          user.confirmed = true;
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end("{}");
          return;
        }

        case "AdminUpdateUserAttributes": {
          const email = String(body.Username || "").toLowerCase().trim();
          const user = usersByEmail.get(email);
          if (!user) {
            return cognitoErr(res, 400, "UserNotFoundException", "User not found");
          }
          for (const attr of body.UserAttributes || []) {
            if (attr.Name === "email_verified") {
              user.emailVerified = String(attr.Value).toLowerCase() === "true";
            } else if (attr.Name === "name") {
              user.name = String(attr.Value);
            }
          }
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end("{}");
          return;
        }

        case "ListUsers": {
          const filter = String(body.Filter || "");
          const match = filter.match(/email\s*=\s*"([^"]+)"/i);
          const email = match ? match[1].toLowerCase() : "";
          const user = email ? usersByEmail.get(email) : null;
          const users = user
            ? [
                {
                  Username: user.username,
                  UserStatus: user.confirmed ? "CONFIRMED" : "UNCONFIRMED",
                  Enabled: true,
                  Attributes: [
                    { Name: "sub", Value: user.sub },
                    { Name: "email", Value: user.email },
                    { Name: "email_verified", Value: user.emailVerified ? "true" : "false" },
                    ...(user.name ? [{ Name: "name", Value: user.name }] : []),
                  ],
                },
              ]
            : [];
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end(JSON.stringify({ Users: users }));
          return;
        }

        case "InitiateAuth": {
          const email = String(body.AuthParameters?.USERNAME || "").toLowerCase().trim();
          const password = String(body.AuthParameters?.PASSWORD || "");
          const user = usersByEmail.get(email);
          if (!user || user.password !== password) {
            return cognitoErr(res, 400, "NotAuthorizedException", "Incorrect username or password.");
          }
          if (!user.confirmed) {
            return cognitoErr(res, 400, "UserNotConfirmedException", "User is not confirmed.");
          }
          if (user.mfaEnabled && user.totpSecret) {
            const session = `mfa_${crypto.randomBytes(16).toString("hex")}`;
            mfaSessions.set(session, user.email);
            res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
            res.end(
              JSON.stringify({
                ChallengeName: "SOFTWARE_TOKEN_MFA",
                Session: session,
              }),
            );
            return;
          }
          const tokens = issueTokens(user);
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end(JSON.stringify({ AuthenticationResult: tokens }));
          return;
        }

        case "RespondToAuthChallenge": {
          const session = String(body.Session || "");
          const email = mfaSessions.get(session);
          const user = email ? usersByEmail.get(email) : null;
          if (!user) {
            return cognitoErr(res, 400, "NotAuthorizedException", "Invalid MFA session");
          }
          const code = String(body.ChallengeResponses?.SOFTWARE_TOKEN_MFA_CODE || "").trim();
          if (!verifyTotpCode(user.totpSecret, code)) {
            return cognitoErr(res, 400, "CodeMismatchException", "Invalid authenticator code");
          }
          mfaSessions.delete(session);
          const tokens = issueTokens(user);
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end(JSON.stringify({ AuthenticationResult: tokens }));
          return;
        }

        case "AssociateSoftwareToken": {
          const email = accessTokens.get(String(body.AccessToken || ""));
          const user = email ? usersByEmail.get(email) : null;
          if (!user) {
            return cognitoErr(res, 400, "NotAuthorizedException", "Invalid access token");
          }
          user.pendingTotpSecret = encodeBase32(crypto.randomBytes(20));
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end(JSON.stringify({ SecretCode: user.pendingTotpSecret }));
          return;
        }

        case "VerifySoftwareToken": {
          const email = accessTokens.get(String(body.AccessToken || ""));
          const user = email ? usersByEmail.get(email) : null;
          if (!user || !user.pendingTotpSecret) {
            return cognitoErr(res, 400, "NotAuthorizedException", "No pending TOTP enrollment");
          }
          const code = String(body.UserCode || "").trim();
          if (!verifyTotpCode(user.pendingTotpSecret, code)) {
            return cognitoErr(
              res,
              400,
              "EnableSoftwareTokenMFAException",
              "Invalid authenticator code",
            );
          }
          user.totpSecret = user.pendingTotpSecret;
          user.pendingTotpSecret = "";
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end(JSON.stringify({ Status: "SUCCESS" }));
          return;
        }

        case "SetUserMFAPreference": {
          const email = accessTokens.get(String(body.AccessToken || ""));
          const user = email ? usersByEmail.get(email) : null;
          if (!user) {
            return cognitoErr(res, 400, "NotAuthorizedException", "Invalid access token");
          }
          const wantEnabled = Boolean(body.SoftwareTokenMfaSettings?.Enabled);
          if (wantEnabled && !user.totpSecret) {
            return cognitoErr(res, 400, "InvalidParameterException", "Software token not verified");
          }
          user.mfaEnabled = wantEnabled;
          if (!wantEnabled) {
            user.totpSecret = "";
            user.pendingTotpSecret = "";
          }
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end("{}");
          return;
        }

        case "GetUser": {
          const email = accessTokens.get(String(body.AccessToken || ""));
          const user = email ? usersByEmail.get(email) : null;
          if (!user) {
            return cognitoErr(res, 400, "NotAuthorizedException", "Invalid access token");
          }
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end(
            JSON.stringify({
              Username: user.username,
              PreferredMfaSetting: user.mfaEnabled ? "SOFTWARE_TOKEN_MFA" : "",
              UserMFASettingList: user.mfaEnabled ? ["SOFTWARE_TOKEN_MFA"] : [],
            }),
          );
          return;
        }

        case "ChangePassword": {
          const email = accessTokens.get(String(body.AccessToken || ""));
          const user = email ? usersByEmail.get(email) : null;
          if (!user) {
            return cognitoErr(res, 400, "NotAuthorizedException", "Invalid access token");
          }
          if (user.password !== String(body.PreviousPassword || "")) {
            return cognitoErr(res, 400, "NotAuthorizedException", "Incorrect current password");
          }
          user.password = String(body.ProposedPassword || "");
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end("{}");
          return;
        }

        case "GlobalSignOut": {
          const token = String(body.AccessToken || "");
          const email = accessTokens.get(token);
          if (email) {
            accessTokens.delete(token);
            for (const [rt, rtEmail] of refreshTokens.entries()) {
              if (rtEmail === email) refreshTokens.delete(rt);
            }
          }
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end("{}");
          return;
        }

        default:
          return cognitoErr(res, 400, "InvalidParameterException", `Unsupported action: ${action}`);
      }
    });
  });

  await new Promise((resolveListen) => server.listen(0, "127.0.0.1", resolveListen));
  const addr = server.address();
  baseUrl = `http://127.0.0.1:${addr.port}`;

  return {
    endpoint: baseUrl,
    domain: baseUrl,
    poolId,
    clientId,
    close: () =>
      new Promise((resolveClose) => {
        if (typeof server.closeAllConnections === "function") {
          server.closeAllConnections();
        }
        server.close(() => resolveClose());
      }),
  };
}
