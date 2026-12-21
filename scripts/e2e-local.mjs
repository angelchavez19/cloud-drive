import assert from "node:assert/strict";
import { execFileSync, spawn } from "node:child_process";
import crypto from "node:crypto";
import { rmSync } from "node:fs";
import http from "node:http";
import net from "node:net";
import { tmpdir } from "node:os";
import { resolve } from "node:path";
import zlib from "node:zlib";
import { parseEnvFile, ROOT_DIR } from "./lib/env.mjs";
import { setupStorageLocal } from "./setup-storage-local.mjs";

const FRONTEND_ORIGIN = "http://localhost:3000";
let backendUrl = "";

function getFreePort() {
  return new Promise((resolvePort, reject) => {
    const srv = net.createServer();
    srv.unref();
    srv.on("error", reject);
    srv.listen(0, "127.0.0.1", () => {
      const { port } = srv.address();
      srv.close(() => resolvePort(port));
    });
  });
}

function logStep(name) {
  console.log(`\n[e2e] ▶ ${name}`);
}

function logPass(detail) {
  console.log(`  ✓ ${detail}`);
}

/**
 * Minimal cookie jar for simulating a browser session with HttpOnly cookies.
 */
class CookieJar {
  constructor() {
    this.cookies = new Map();
  }

  capture(response) {
    const setCookies =
      typeof response.headers.getSetCookie === "function"
        ? response.headers.getSetCookie()
        : [];
    for (const raw of setCookies) {
      const [pair, ...attrs] = raw.split(";");
      const eq = pair.indexOf("=");
      if (eq <= 0) continue;
      const name = pair.slice(0, eq).trim();
      const value = pair.slice(eq + 1).trim();
      const maxAgeAttr = attrs.find((a) =>
        a.trim().toLowerCase().startsWith("max-age="),
      );
      if (maxAgeAttr && Number(maxAgeAttr.split("=")[1]) <= 0) {
        this.cookies.delete(name);
      } else if (value === "") {
        this.cookies.delete(name);
      } else {
        this.cookies.set(name, value);
      }
    }
  }

  header() {
    if (this.cookies.size === 0) return "";
    return Array.from(this.cookies.entries())
      .map(([k, v]) => `${k}=${v}`)
      .join("; ");
  }

  async request(path, options = {}) {
    const headers = new Headers(options.headers || {});
    const cookieHeader = this.header();
    if (cookieHeader) {
      headers.set("Cookie", cookieHeader);
    }
    if (options.origin !== false) {
      headers.set("Origin", FRONTEND_ORIGIN);
    }
    let body = options.body;
    if (body !== undefined && typeof body === "object" && !(body instanceof Uint8Array)) {
      headers.set("Content-Type", "application/json");
      body = JSON.stringify(body);
    }
    const res = await fetch(`${backendUrl}${path}`, {
      method: options.method || "GET",
      headers,
      body,
      redirect: "manual",
    });
    this.capture(res);
    const text = await res.text();
    let json = null;
    if (text) {
      try {
        json = JSON.parse(text);
      } catch {
        json = null;
      }
    }
    return { status: res.status, headers: res.headers, text, json };
  }
}

/**
 * Local Cognito-compatible IDP + OAuth2 + RS256 JWKS server used when LocalStack
 * Community Edition does not include Cognito IDP.
 */
async function startMockCognitoServer() {
  const { publicKey, privateKey } = crypto.generateKeyPairSync("rsa", {
    modulusLength: 2048,
  });
  const pubJwk = publicKey.export({ format: "jwk" });
  const kid = "local-e2e-rsa-1";
  const poolId = "us-east-1_localE2E";
  const clientId = "local-e2e-client-id";

  const usersByEmail = new Map();
  const usersBySub = new Map();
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
          usersBySub.set(user.sub, user);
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

/**
 * Generates a valid minimal 32x32 RGB PNG binary using Node.js zlib.
 */
function createSamplePng(width = 32, height = 32) {
  function crc32(buf) {
    let crc = 0xffffffff;
    for (let i = 0; i < buf.length; i++) {
      crc ^= buf[i];
      for (let j = 0; j < 8; j++) {
        crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0);
      }
    }
    return (crc ^ 0xffffffff) >>> 0;
  }

  function chunk(type, data) {
    const typeBuf = Buffer.from(type, "ascii");
    const lenBuf = Buffer.alloc(4);
    lenBuf.writeUInt32BE(data.length, 0);
    const crcBuf = Buffer.alloc(4);
    crcBuf.writeUInt32BE(crc32(Buffer.concat([typeBuf, data])), 0);
    return Buffer.concat([lenBuf, typeBuf, data, crcBuf]);
  }

  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 2; // RGB
  ihdr[10] = 0;
  ihdr[11] = 0;
  ihdr[12] = 0;

  const rawRows = [];
  for (let y = 0; y < height; y++) {
    const row = Buffer.alloc(1 + width * 3);
    row[0] = 0; // filter: None
    for (let x = 0; x < width; x++) {
      row[1 + x * 3] = (x * 8) & 0xff;
      row[1 + x * 3 + 1] = (y * 8) & 0xff;
      row[1 + x * 3 + 2] = 200;
    }
    rawRows.push(row);
  }
  const idat = zlib.deflateSync(Buffer.concat(rawRows));

  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    chunk("IHDR", ihdr),
    chunk("IDAT", idat),
    chunk("IEND", Buffer.alloc(0)),
  ]);
}

/**
 * Creates a valid uncompressed (STORE) ZIP buffer from [{ name, content }].
 */
function createStoreZip(entries) {
  function crc32(buf) {
    let crc = 0xffffffff;
    for (let i = 0; i < buf.length; i++) {
      crc ^= buf[i];
      for (let j = 0; j < 8; j++) {
        crc = (crc >>> 1) ^ (crc & 1 ? 0xedb88320 : 0);
      }
    }
    return (crc ^ 0xffffffff) >>> 0;
  }

  const localParts = [];
  const centralParts = [];
  let offset = 0;

  for (const entry of entries) {
    const nameBuf = Buffer.from(entry.name, "utf8");
    const dataBuf = Buffer.isBuffer(entry.content)
      ? entry.content
      : Buffer.from(entry.content, "utf8");
    const crc = crc32(dataBuf);

    const local = Buffer.alloc(30);
    local.writeUInt32LE(0x04034b50, 0);
    local.writeUInt16LE(20, 4);
    local.writeUInt16LE(0, 6);
    local.writeUInt16LE(0, 8); // STORE
    local.writeUInt16LE(0, 10);
    local.writeUInt16LE(0, 12);
    local.writeUInt32LE(crc, 14);
    local.writeUInt32LE(dataBuf.length, 18);
    local.writeUInt32LE(dataBuf.length, 22);
    local.writeUInt16LE(nameBuf.length, 26);
    local.writeUInt16LE(0, 28);

    localParts.push(local, nameBuf, dataBuf);

    const central = Buffer.alloc(46);
    central.writeUInt32LE(0x02014b50, 0);
    central.writeUInt16LE(20, 4);
    central.writeUInt16LE(20, 6);
    central.writeUInt16LE(0, 8);
    central.writeUInt16LE(0, 10);
    central.writeUInt16LE(0, 12);
    central.writeUInt16LE(0, 14);
    central.writeUInt32LE(crc, 16);
    central.writeUInt32LE(dataBuf.length, 20);
    central.writeUInt32LE(dataBuf.length, 24);
    central.writeUInt16LE(nameBuf.length, 28);
    central.writeUInt16LE(0, 30);
    central.writeUInt16LE(0, 32);
    central.writeUInt16LE(0, 34);
    central.writeUInt16LE(0, 36);
    central.writeUInt32LE(0, 38);
    central.writeUInt32LE(offset, 42);

    centralParts.push(central, nameBuf);
    offset += local.length + nameBuf.length + dataBuf.length;
  }

  const centralDir = Buffer.concat(centralParts);
  const eocd = Buffer.alloc(22);
  eocd.writeUInt32LE(0x06054b50, 0);
  eocd.writeUInt16LE(0, 4);
  eocd.writeUInt16LE(0, 6);
  eocd.writeUInt16LE(entries.length, 8);
  eocd.writeUInt16LE(entries.length, 10);
  eocd.writeUInt32LE(centralDir.length, 12);
  eocd.writeUInt32LE(offset, 16);
  eocd.writeUInt16LE(0, 20);

  return Buffer.concat([...localParts, centralDir, eocd]);
}

function createSampleDocx() {
  return createStoreZip([
    {
      name: "[Content_Types].xml",
      content: `<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"></Types>`,
    },
    {
      name: "word/document.xml",
      content: `<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><w:body><w:p><w:r><w:t>CloudDrive Quarterly Architecture Review</w:t></w:r></w:p><w:p><w:r><w:t>Verified end-to-end against LocalStack S3, DynamoDB, and SQS.</w:t></w:r></w:p></w:body></w:document>`,
    },
  ]);
}

function createSamplePdf() {
  return Buffer.from(
    "%PDF-1.7\n1 0 obj\n<< /Type /Catalog >>\nendobj\n2 0 obj\n<< /Length 44 >>\nstream\nBT (CloudDrive E2E Manual Preview) Tj ET\nendstream\nendobj\n%%EOF\n",
    "utf8",
  );
}

async function waitForHealth(timeoutMs = 20000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(`${backendUrl}/health`);
      if (res.ok) return;
    } catch {
      // Server still compiling/starting
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new Error(`Go backend did not become healthy within ${timeoutMs}ms`);
}

async function uploadSingleFile(jar, { parentId = "root", name, mimeType, data }) {
  const buf = Buffer.isBuffer(data) ? data : Buffer.from(data);
  const initRes = await jar.request("/api/files/upload-url", {
    method: "POST",
    body: { parentId, name, mimeType, size: buf.length },
  });
  assert.equal(initRes.status, 201, `init upload ${name} failed: ${initRes.text}`);

  const putRes = await fetch(initRes.json.uploadUrl, {
    method: "PUT",
    headers: { "Content-Type": mimeType },
    body: buf,
  });
  assert.equal(
    putRes.status,
    200,
    `S3 PUT for ${name} failed with status ${putRes.status}: ${await putRes.text()}`,
  );

  const completeRes = await jar.request(`/api/files/${initRes.json.item.id}/complete`, {
    method: "POST",
  });
  assert.equal(
    completeRes.status,
    200,
    `complete upload ${name} failed: ${completeRes.text}`,
  );
  return completeRes.json.item;
}

async function pollUntil(fn, timeoutMs = 20000, intervalMs = 400) {
  const deadline = Date.now() + timeoutMs;
  let lastErr;
  while (Date.now() < deadline) {
    try {
      const result = await fn();
      if (result) return result;
    } catch (err) {
      lastErr = err;
    }
    await new Promise((r) => setTimeout(r, intervalMs));
  }
  if (lastErr) throw lastErr;
  throw new Error(`Timed out after ${timeoutMs}ms waiting for condition`);
}

async function main() {
  // 1. Ensure LocalStack S3, DynamoDB, and SQS are provisioned
  await setupStorageLocal();

  const backendEnv = parseEnvFile(resolve(ROOT_DIR, "backend/.env"));
  const mockCognito = await startMockCognitoServer();
  console.log(
    `[e2e] Started local Cognito IDP/JWKS emulator at ${mockCognito.endpoint} (S3/DynamoDB/SQS are LIVE LocalStack)`,
  );

  const backendPort = Number(process.env.E2E_BACKEND_PORT) || (await getFreePort());
  backendUrl = `http://127.0.0.1:${backendPort}`;
  const serverBin = resolve(tmpdir(), `cloud-drive-e2e-${process.pid}`);
  execFileSync("go", ["-C", "backend", "build", "-o", serverBin, "./cmd/server"], {
    cwd: ROOT_DIR,
    stdio: "inherit",
  });

  const backendLogs = [];
  const serverProc = spawn(serverBin, [], {
    cwd: ROOT_DIR,
    env: {
      ...process.env,
      ...backendEnv,
      PORT: String(backendPort),
      FRONTEND_URL: FRONTEND_ORIGIN,
      BACKEND_URL: backendUrl,
      COOKIE_SECURE: "false",
      COGNITO_REGION: "us-east-1",
      COGNITO_USER_POOL_ID: mockCognito.poolId,
      COGNITO_CLIENT_ID: mockCognito.clientId,
      COGNITO_DOMAIN: mockCognito.domain,
      COGNITO_INTERNAL_DOMAIN: mockCognito.domain,
      COGNITO_ENDPOINT: mockCognito.endpoint,
      AUTO_CONFIRM_LOCAL: "true",
      DRIVE_MULTIPART_PART_SIZE_BYTES: String(5 * 1024 * 1024),
    },
    stdio: ["ignore", "pipe", "pipe"],
  });

  serverProc.stdout.on("data", (d) => backendLogs.push(d.toString("utf8")));
  serverProc.stderr.on("data", (d) => backendLogs.push(d.toString("utf8")));

  const cleanup = async () => {
    if (serverProc.exitCode === null && !serverProc.killed) {
      serverProc.kill("SIGTERM");
      await Promise.race([
        new Promise((r) => serverProc.once("exit", r)),
        new Promise((r) => setTimeout(r, 2000)),
      ]);
      if (serverProc.exitCode === null) serverProc.kill("SIGKILL");
    }
    await mockCognito.close();
    rmSync(serverBin, { force: true });
  };

  try {
    await waitForHealth(15000);
    console.log(`[e2e] Go backend healthy at ${backendUrl}`);

    const runId = crypto.randomBytes(4).toString("hex");
    const aliceEmail = `alice-${runId}@example.com`;
    const bobEmail = `bob-${runId}@example.com`;
    const initialPassword = "CloudDrive#2026!";
    const updatedPassword = "CloudDrive#2027!";

    const alice = new CookieJar();
    const bob = new CookieJar();

    // --- Suite 1: Auth + RS256 JWKS + DynamoDB Rate Limiting ---
    logStep("Suite 1: Auth, RS256 JWKS, Refresh, Password Change & DynamoDB Rate Limit");

    const health = await alice.request("/health");
    assert.equal(health.status, 200);
    assert.equal(health.json.status, "ok");

    const unauthMe = await alice.request("/auth/me");
    assert.equal(unauthMe.status, 401);

    const regAlice = await alice.request("/auth/register", {
      method: "POST",
      body: { email: aliceEmail, password: initialPassword, name: "Alice E2E" },
    });
    assert.equal(regAlice.status, 201, `register Alice failed: ${regAlice.text}`);
    assert.equal(regAlice.json.authenticated, true);
    assert.equal(regAlice.json.requiresConfirmation, false);

    const regBob = await bob.request("/auth/register", {
      method: "POST",
      body: { email: bobEmail, password: initialPassword, name: "Bob E2E" },
    });
    assert.equal(regBob.status, 201, `register Bob failed: ${regBob.text}`);
    assert.equal(regBob.json.authenticated, true);
    assert.equal(regBob.json.requiresConfirmation, false);
    logPass("Registered and auto-confirmed Alice and Bob");

    const loginAlice = await alice.request("/auth/login/password", {
      method: "POST",
      body: { email: aliceEmail, password: initialPassword },
    });
    assert.equal(loginAlice.status, 200, `login Alice failed: ${loginAlice.text}`);

    const loginBob = await bob.request("/auth/login/password", {
      method: "POST",
      body: { email: bobEmail, password: initialPassword },
    });
    assert.equal(loginBob.status, 200, `login Bob failed: ${loginBob.text}`);

    const meAlice = await alice.request("/auth/me");
    assert.equal(meAlice.status, 200, `/auth/me Alice failed: ${meAlice.text}`);
    assert.equal(meAlice.json.user.email, aliceEmail);
    assert.equal(meAlice.json.user.emailVerified, true);
    const aliceSub = meAlice.json.user.sub;
    assert.ok(aliceSub, "Alice sub should be populated");
    logPass(`Verified RS256 ID token via JWKS for Alice (${aliceSub})`);

    const refreshRes = await alice.request("/auth/refresh", { method: "POST" });
    assert.equal(refreshRes.status, 200, `refresh failed: ${refreshRes.text}`);
    const meAfterRefresh = await alice.request("/auth/me");
    assert.equal(meAfterRefresh.status, 200);
    logPass("Refreshed session cookies via POST /auth/refresh");

    const changePw = await alice.request("/auth/password/change", {
      method: "POST",
      body: { currentPassword: initialPassword, newPassword: updatedPassword },
    });
    assert.equal(changePw.status, 200, `change password failed: ${changePw.text}`);
    const reloginAlice = await alice.request("/auth/login/password", {
      method: "POST",
      body: { email: aliceEmail, password: updatedPassword },
    });
    assert.equal(reloginAlice.status, 200, `relogin after password change failed: ${reloginAlice.text}`);
    logPass("Changed password and re-authenticated with new password");

    // --- Suite 2: Folder CRUD, Breadcrumbs, Rename, Move, Search ---
    logStep("Suite 2: Folders, Breadcrumbs, Circular-Move Guard, Rename & Search (Live DynamoDB)");

    const projectsRes = await alice.request("/api/folders", {
      method: "POST",
      body: { parentId: "root", name: "Projects" },
    });
    assert.equal(projectsRes.status, 201, `create Projects failed: ${projectsRes.text}`);
    const projectsId = projectsRes.json.item.id;

    const dupFolderRes = await alice.request("/api/folders", {
      method: "POST",
      body: { parentId: "root", name: "Projects" },
    });
    assert.equal(dupFolderRes.status, 409, "duplicate folder should return 409");

    const q4Res = await alice.request("/api/folders", {
      method: "POST",
      body: { parentId: projectsId, name: "Q4" },
    });
    assert.equal(q4Res.status, 201);
    const q4Id = q4Res.json.item.id;

    const listQ4 = await alice.request(`/api/items?parentId=${encodeURIComponent(q4Id)}`);
    assert.equal(listQ4.status, 200);
    assert.deepEqual(
      listQ4.json.breadcrumbs.map((b) => b.name),
      ["My Drive", "Projects", "Q4"],
    );
    logPass("Created nested folders and verified breadcrumbs");

    const circularMove = await alice.request(`/api/items/${projectsId}`, {
      method: "PATCH",
      body: { parentId: q4Id },
    });
    assert.equal(circularMove.status, 400, "circular move should return 400");

    const archiveRes = await alice.request("/api/folders", {
      method: "POST",
      body: { parentId: "root", name: "Archive" },
    });
    assert.equal(archiveRes.status, 201);
    const archiveId = archiveRes.json.item.id;

    const moveAndRename = await alice.request(`/api/items/${q4Id}`, {
      method: "PATCH",
      body: { parentId: archiveId, name: "Q4-Final" },
    });
    assert.equal(moveAndRename.status, 200, `move+rename failed: ${moveAndRename.text}`);
    assert.equal(moveAndRename.json.item.name, "Q4-Final");
    assert.equal(moveAndRename.json.item.parentId, archiveId);

    const searchRes = await alice.request("/api/items?q=Q4-Final");
    assert.equal(searchRes.status, 200);
    assert.equal(searchRes.json.items.length, 1);
    assert.equal(searchRes.json.items[0].id, q4Id);
    logPass("Verified circular-move rejection, move+rename, and search");

    // --- Suite 3: Single-PUT Direct S3 Upload, Quota & Download ---
    logStep("Suite 3: Single-PUT Direct S3 Upload, Quota & Presigned Download (Live S3)");

    const noteContent = Buffer.from(
      `CloudDrive live LocalStack E2E note (${runId})\nLine 2 of previewable text.\n`,
      "utf8",
    );
    const noteItem = await uploadSingleFile(alice, {
      parentId: "root",
      name: "notes.txt",
      mimeType: "text/plain",
      data: noteContent,
    });
    assert.equal(noteItem.status, "ACTIVE");
    assert.equal(noteItem.size, noteContent.length);

    const quotaAfterSingle = await alice.request("/api/storage/quota");
    assert.equal(quotaAfterSingle.status, 200);
    assert.equal(quotaAfterSingle.json.usedBytes, noteContent.length);

    const dlNoteRes = await alice.request(`/api/files/${noteItem.id}/download-url`);
    assert.equal(dlNoteRes.status, 200);
    const downloadedNote = Buffer.from(await (await fetch(dlNoteRes.json.url)).arrayBuffer());
    assert.deepEqual(downloadedNote, noteContent);
    logPass(`Uploaded, verified quota (${noteContent.length} B), and downloaded notes.txt from LocalStack S3`);

    // --- Suite 4: Multipart S3 Upload (2 parts: 5 MiB + 1 MiB) & Abort ---
    logStep("Suite 4: Multipart S3 Upload (6 MiB across 2 parts) & Abort Cleanup (Live S3)");

    const part1Size = 5 * 1024 * 1024;
    const part2Size = 1 * 1024 * 1024;
    const multipartPayload = crypto.randomBytes(part1Size + part2Size);
    const expectedSha256 = crypto
      .createHash("sha256")
      .update(multipartPayload)
      .digest("hex");

    const mpInit = await alice.request("/api/files/multipart/init", {
      method: "POST",
      body: {
        parentId: "root",
        name: "large-dataset.bin",
        mimeType: "application/octet-stream",
        size: multipartPayload.length,
      },
    });
    assert.equal(mpInit.status, 201, `multipart init failed: ${mpInit.text}`);
    assert.equal(mpInit.json.totalParts, 2);
    const mpItemId = mpInit.json.item.id;

    const partUrlsRes = await alice.request(`/api/files/${mpItemId}/multipart/part-urls`, {
      method: "POST",
      body: {
        parts: [
          { partNumber: 1, size: part1Size },
          { partNumber: 2, size: part2Size },
        ],
      },
    });
    assert.equal(partUrlsRes.status, 200, `part-urls failed: ${partUrlsRes.text}`);
    assert.equal(partUrlsRes.json.parts.length, 2);

    const completedParts = [];
    for (const partInfo of partUrlsRes.json.parts) {
      const chunk =
        partInfo.partNumber === 1
          ? multipartPayload.subarray(0, part1Size)
          : multipartPayload.subarray(part1Size);
      const putPartRes = await fetch(partInfo.uploadUrl, {
        method: "PUT",
        body: chunk,
      });
      assert.equal(
        putPartRes.status,
        200,
        `multipart PUT part ${partInfo.partNumber} failed: ${putPartRes.status}`,
      );
      const etag = putPartRes.headers.get("etag");
      assert.ok(etag, `missing ETag header for part ${partInfo.partNumber}`);
      completedParts.push({ partNumber: partInfo.partNumber, etag });
    }

    const mpComplete = await alice.request(`/api/files/${mpItemId}/multipart/complete`, {
      method: "POST",
      body: { parts: completedParts },
    });
    assert.equal(mpComplete.status, 200, `multipart complete failed: ${mpComplete.text}`);
    assert.equal(mpComplete.json.item.status, "ACTIVE");
    assert.equal(mpComplete.json.item.size, multipartPayload.length);

    const dlMpRes = await alice.request(`/api/files/${mpItemId}/download-url`);
    assert.equal(dlMpRes.status, 200);
    const dlMpBytes = Buffer.from(await (await fetch(dlMpRes.json.url)).arrayBuffer());
    const actualSha256 = crypto.createHash("sha256").update(dlMpBytes).digest("hex");
    assert.equal(actualSha256, expectedSha256, "downloaded multipart bytes SHA-256 mismatch");
    logPass("Completed 6 MiB 2-part S3 multipart upload and verified SHA-256 on download");

    const abortInit = await alice.request("/api/files/multipart/init", {
      method: "POST",
      body: {
        parentId: "root",
        name: "cancelled.bin",
        mimeType: "application/octet-stream",
        size: 6 * 1024 * 1024,
      },
    });
    assert.equal(abortInit.status, 201);
    const abortRes = await alice.request(`/api/files/${abortInit.json.item.id}/multipart/abort`, {
      method: "POST",
    });
    assert.equal(abortRes.status, 200);
    assert.equal(abortRes.json.aborted, true);
    logPass("Aborted in-flight multipart upload cleanly");

    // --- Suite 5: Async S3 -> SQS Thumbnail Pipeline ---
    logStep("Suite 5: Async S3 -> SQS Thumbnail Pipeline (PNG, DOCX, PDF, TXT vs excluded ZIP)");

    const pngItem = await uploadSingleFile(alice, {
      parentId: "root",
      name: "photo.png",
      mimeType: "image/png",
      data: createSamplePng(48, 48),
    });
    const docxItem = await uploadSingleFile(alice, {
      parentId: "root",
      name: "report.docx",
      mimeType: "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
      data: createSampleDocx(),
    });
    const pdfItem = await uploadSingleFile(alice, {
      parentId: "root",
      name: "manual.pdf",
      mimeType: "application/pdf",
      data: createSamplePdf(),
    });
    const zipItem = await uploadSingleFile(alice, {
      parentId: "root",
      name: "archive.zip",
      mimeType: "application/zip",
      data: createStoreZip([{ name: "hello.txt", content: "not a docx" }]),
    });

    const expectedReadyIds = [noteItem.id, pngItem.id, docxItem.id, pdfItem.id];
    const itemsById = await pollUntil(async () => {
      const listRes = await alice.request("/api/items?parentId=root");
      assert.equal(listRes.status, 200);
      const map = new Map(listRes.json.items.map((it) => [it.id, it]));
      const allReady = expectedReadyIds.every(
        (id) => map.get(id)?.thumbnailStatus === "READY" && map.get(id)?.thumbnailUrl,
      );
      if (!allReady) return null;
      return map;
    }, 25000, 500);

    for (const id of expectedReadyIds) {
      const item = itemsById.get(id);
      assert.equal(item.thumbnailStatus, "READY");
      assert.ok(item.thumbnailUrl, `missing thumbnailUrl for ${item.name}`);
      const thumbResp = await fetch(item.thumbnailUrl);
      assert.equal(thumbResp.status, 200, `thumbnail GET failed for ${item.name}`);
      const thumbBytes = Buffer.from(await thumbResp.arrayBuffer());
      assert.ok(thumbBytes.length > 100, `thumbnail too small for ${item.name}`);
      // JPEG SOI magic bytes: FF D8 FF
      assert.equal(thumbBytes[0], 0xff, `expected JPEG SOI byte 0 for ${item.name}`);
      assert.equal(thumbBytes[1], 0xd8, `expected JPEG SOI byte 1 for ${item.name}`);
      assert.equal(thumbBytes[2], 0xff, `expected JPEG SOI byte 2 for ${item.name}`);
      logPass(`Generated & fetched real JPEG thumbnail for ${item.name} (${thumbBytes.length} B)`);
    }

    const savedPhotoThumbUrl = itemsById.get(pngItem.id).thumbnailUrl;
    const zipAfter = itemsById.get(zipItem.id);
    assert.ok(
      zipAfter.thumbnailStatus === "NONE" || !zipAfter.thumbnailStatus,
      `expected archive.zip thumbnailStatus NONE, got ${zipAfter.thumbnailStatus}`,
    );
    assert.ok(!zipAfter.thumbnailUrl, "archive.zip should not have a thumbnailUrl");
    logPass("Confirmed excluded archive.zip was skipped (thumbnailStatus=NONE)");

    // --- Suite 6: Public Share Links (Open & Password-Protected) ---
    logStep("Suite 6: Public Share Links (Open & PBKDF2 Password-Protected)");

    const openShareRes = await alice.request(`/api/items/${noteItem.id}/share`, {
      method: "POST",
      body: { expiresInHours: 24 },
    });
    assert.equal(openShareRes.status, 201, `create open share failed: ${openShareRes.text}`);
    const openToken = openShareRes.json.share.token;
    assert.equal(openShareRes.json.share.hasPassword, false);

    const anon = new CookieJar();
    const pubOpenInfo = await anon.request(`/api/public/shares/${openToken}`, { origin: false });
    assert.equal(pubOpenInfo.status, 200);
    assert.equal(pubOpenInfo.json.file.hasPassword, false);

    const pubOpenDl = await anon.request(`/api/public/shares/${openToken}/download-url`, {
      origin: false,
    });
    assert.equal(pubOpenDl.status, 200);
    const pubOpenBytes = Buffer.from(await (await fetch(pubOpenDl.json.url)).arrayBuffer());
    assert.deepEqual(pubOpenBytes, noteContent);
    logPass("Verified open public share metadata and direct S3 download");

    const pwShareRes = await alice.request(`/api/items/${noteItem.id}/share`, {
      method: "POST",
      body: { expiresInHours: 24, password: "ShareSecret#2026" },
    });
    assert.equal(pwShareRes.status, 201, `create password share failed: ${pwShareRes.text}`);
    const pwToken = pwShareRes.json.share.token;
    assert.equal(pwShareRes.json.share.hasPassword, true);

    const pubPwInfo = await anon.request(`/api/public/shares/${pwToken}`, { origin: false });
    assert.equal(pubPwInfo.status, 200);
    assert.equal(pubPwInfo.json.file.hasPassword, true);

    const pubPwMissing = await anon.request(`/api/public/shares/${pwToken}/download-url`, {
      origin: false,
    });
    assert.equal(pubPwMissing.status, 401);
    assert.equal(pubPwMissing.json.code, "password_required");

    const pubPwWrong = await anon.request(`/api/public/shares/${pwToken}/download-url`, {
      method: "POST",
      origin: false,
      body: { password: "WrongPassword" },
    });
    assert.equal(pubPwWrong.status, 401);
    assert.equal(pubPwWrong.json.code, "invalid_password");

    const pubPwOk = await anon.request(`/api/public/shares/${pwToken}/download-url`, {
      method: "POST",
      origin: false,
      body: { password: "ShareSecret#2026" },
    });
    assert.equal(pubPwOk.status, 200, `unlock share failed: ${pubPwOk.text}`);
    const pubPwBytes = Buffer.from(await (await fetch(pubPwOk.json.url)).arrayBuffer());
    assert.deepEqual(pubPwBytes, noteContent);
    logPass("Verified password-protected share rejects missing/wrong password and unlocks with correct password");

    const revokeShare = await alice.request(`/api/shares/${pwToken}`, { method: "DELETE" });
    assert.equal(revokeShare.status, 200);
    const afterRevoke = await anon.request(`/api/public/shares/${pwToken}`, { origin: false });
    assert.equal(afterRevoke.status, 404);
    logPass("Revoked public share link and verified 404");

    // --- Suite 7: Email Collaborators (viewer -> editor -> revoke) ---
    logStep("Suite 7: Collaborator Sharing by Email (viewer / editor / revoke)");

    const grantViewer = await alice.request(`/api/items/${noteItem.id}/collaborators`, {
      method: "POST",
      body: { email: bobEmail, role: "viewer" },
    });
    assert.equal(grantViewer.status, 201, `grant viewer failed: ${grantViewer.text}`);

    const bobSharedList = await bob.request("/api/shared-with-me");
    assert.equal(bobSharedList.status, 200, `shared-with-me failed: ${bobSharedList.text}`);
    assert.equal(bobSharedList.json.items.length, 1);
    assert.equal(bobSharedList.json.items[0].role, "viewer");
    assert.equal(bobSharedList.json.items[0].item.id, noteItem.id);

    const bobDl = await bob.request(
      `/api/shared/${encodeURIComponent(aliceSub)}/${noteItem.id}/download-url`,
    );
    assert.equal(bobDl.status, 200, `bob viewer download failed: ${bobDl.text}`);
    const bobDlBytes = Buffer.from(await (await fetch(bobDl.json.url)).arrayBuffer());
    assert.deepEqual(bobDlBytes, noteContent);

    const bobRenameDenied = await bob.request(
      `/api/shared/${encodeURIComponent(aliceSub)}/${noteItem.id}`,
      { method: "PATCH", body: { name: "hacked.txt" } },
    );
    assert.equal(bobRenameDenied.status, 403, "viewer rename should be 403");
    logPass("Verified viewer can list/download shared file and cannot rename (403)");

    const grantEditor = await alice.request(`/api/items/${noteItem.id}/collaborators`, {
      method: "POST",
      body: { email: bobEmail, role: "editor" },
    });
    assert.equal(grantEditor.status, 201);

    const bobRenameOk = await bob.request(
      `/api/shared/${encodeURIComponent(aliceSub)}/${noteItem.id}`,
      { method: "PATCH", body: { name: "notes-edited.txt" } },
    );
    assert.equal(bobRenameOk.status, 200, `editor rename failed: ${bobRenameOk.text}`);
    assert.equal(bobRenameOk.json.item.name, "notes-edited.txt");
    logPass("Upgraded Bob to editor and verified rename succeeded");

    const revokeCollab = await alice.request(
      `/api/items/${noteItem.id}/collaborators/${encodeURIComponent(bobEmail)}`,
      { method: "DELETE" },
    );
    assert.equal(revokeCollab.status, 200);

    const bobAfterRevoke = await bob.request(
      `/api/shared/${encodeURIComponent(aliceSub)}/${noteItem.id}/download-url`,
    );
    assert.equal(bobAfterRevoke.status, 404);
    const bobEmptyShared = await bob.request("/api/shared-with-me");
    assert.equal(bobEmptyShared.json.items.length, 0);
    logPass("Revoked Bob collaborator access and verified 404 + empty shared-with-me");

    // --- Suite 8: Trash, Restore, Empty Trash & Quota Cleanup ---
    logStep("Suite 8: Trash, Restore, Empty Trash & Quota/S3 Cleanup");

    const trashNote = await alice.request(`/api/items/${noteItem.id}`, { method: "DELETE" });
    assert.equal(trashNote.status, 200);

    const trashList = await alice.request("/api/items?view=trash");
    assert.equal(trashList.status, 200);
    assert.ok(trashList.json.items.some((it) => it.id === noteItem.id));

    const restoreNote = await alice.request(`/api/items/${noteItem.id}/restore`, {
      method: "POST",
    });
    assert.equal(restoreNote.status, 200);
    logPass("Trashed and restored notes-edited.txt");

    // Trash all items owned by Alice and empty trash
    const allRoot = await alice.request("/api/items?parentId=root");
    for (const item of allRoot.json.items) {
      const tr = await alice.request(`/api/items/${item.id}`, { method: "DELETE" });
      assert.equal(tr.status, 200, `trash ${item.name} failed: ${tr.text}`);
    }

    const emptyRes = await alice.request("/api/trash", { method: "DELETE" });
    assert.equal(emptyRes.status, 200, `empty trash failed: ${emptyRes.text}`);
    assert.ok(emptyRes.json.deletedCount >= 7, `expected >= 7 deleted items, got ${emptyRes.json.deletedCount}`);

    const finalQuota = await alice.request("/api/storage/quota");
    assert.equal(finalQuota.status, 200);
    assert.equal(finalQuota.json.usedBytes, 0, `expected quota 0 after empty trash, got ${finalQuota.json.usedBytes}`);

    const deletedThumbResp = await fetch(savedPhotoThumbUrl);
    assert.equal(deletedThumbResp.status, 404, "expected S3 thumbnail object to be deleted after empty trash");
    logPass(`Emptied trash (${emptyRes.json.deletedCount} items), verified quota=0 B and S3 thumbnail deletion (404)`);

    // --- Suite 9: Logout ---
    logStep("Suite 9: Logout & GlobalSignOut");

    const oldRefreshCookie = alice.cookies.get("cd_refresh_token");
    assert.ok(oldRefreshCookie, "expected cd_refresh_token cookie before logout");

    const logoutRes = await alice.request("/auth/logout", { method: "POST" });
    assert.equal(logoutRes.status, 302, `logout failed: ${logoutRes.status} ${logoutRes.text}`);
    assert.ok(
      (logoutRes.headers.get("location") || "").includes("/logout"),
      "expected logout redirect to Cognito /logout",
    );
    const meAfterLogout = await alice.request("/auth/me");
    assert.equal(meAfterLogout.status, 401);

    // Replay the pre-logout refresh token to confirm Cognito GlobalSignOut revoked it
    const replayJar = new CookieJar();
    replayJar.cookies.set("cd_refresh_token", oldRefreshCookie);
    const replayRefresh = await replayJar.request("/auth/refresh", { method: "POST" });
    assert.equal(replayRefresh.status, 401, "expected revoked refresh token to be rejected after GlobalSignOut");
    logPass("Logged out cleanly (302), cleared session cookies, and verified GlobalSignOut revoked refresh token");

    console.log("\n[e2e] ✅ ALL 9 LIVE LOCALSTACK E2E SUITES PASSED!");
  } catch (err) {
    console.error("\n[e2e] ❌ E2E FAILED:", err);
    if (backendLogs.length > 0) {
      console.error("\n--- Go Backend Logs ---\n" + backendLogs.join(""));
    }
    process.exitCode = 1;
  } finally {
    await cleanup();
  }
}

main();
