import crypto from "node:crypto";
import http from "node:http";

/**
 * Local Cognito-compatible IDP + OAuth2 + RS256 JWKS server used for live
 * LocalStack E2E tests when LocalStack Community does not include cognito-idp.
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
          const tokens = issueTokens(user);
          res.writeHead(200, { "Content-Type": "application/x-amz-json-1.1" });
          res.end(JSON.stringify({ AuthenticationResult: tokens }));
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
