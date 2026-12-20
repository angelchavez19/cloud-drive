import { execFileSync } from "node:child_process";
import { existsSync } from "node:fs";
import { resolve } from "node:path";
import { initEnvFiles } from "./init-env.mjs";
import { loadRootEnv, ROOT_DIR, upsertEnvFile } from "./lib/env.mjs";

const LOCALSTACK_ENDPOINT =
  process.env.LOCALSTACK_ENDPOINT || "http://localhost:4566";
const USER_POOL_NAME = "cloud-drive-users";
const APP_CLIENT_NAME = "cloud-drive-web";

function awsCognito(args, region) {
  const output = execFileSync(
    "aws",
    [
      "--endpoint-url",
      LOCALSTACK_ENDPOINT,
      "--region",
      region,
      "cognito-idp",
      ...args,
    ],
    {
      env: {
        ...process.env,
        AWS_ACCESS_KEY_ID: process.env.AWS_ACCESS_KEY_ID || "test",
        AWS_SECRET_ACCESS_KEY: process.env.AWS_SECRET_ACCESS_KEY || "test",
        AWS_DEFAULT_REGION: region,
        AWS_PAGER: "",
      },
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    },
  );

  const trimmed = output.trim();
  return trimmed ? JSON.parse(trimmed) : {};
}

async function waitForLocalStack(timeoutMs = 60_000) {
  const healthUrl = `${LOCALSTACK_ENDPOINT}/_localstack/health`;
  const startedAt = Date.now();

  while (Date.now() - startedAt < timeoutMs) {
    try {
      const res = await fetch(healthUrl, { signal: AbortSignal.timeout(2000) });
      if (res.ok) {
        return;
      }
    } catch {
      // Wait for container to accept connections
    }
    await new Promise((r) => setTimeout(r, 1500));
  }

  throw new Error(
    `LocalStack is not reachable at ${LOCALSTACK_ENDPOINT}. Run "pnpm infra:up" first.`,
  );
}

function parseCsv(value, fallback) {
  if (!value) return fallback;
  const items = value
    .split(",")
    .map((s) => s.trim())
    .filter(Boolean);
  return items.length > 0 ? items : fallback;
}

export async function setupCognitoLocal() {
  initEnvFiles();

  const env = loadRootEnv();
  const region = env.AWS_REGION || "us-east-1";
  const domainPrefix = env.COGNITO_DOMAIN_PREFIX || "cloud-drive-auth";
  const callbackUrls = parseCsv(env.COGNITO_CALLBACK_URLS, [
    "http://localhost:8080/auth/callback",
  ]);
  const logoutUrls = parseCsv(env.COGNITO_LOGOUT_URLS, [
    "http://localhost:3000",
  ]);
  const googleClientId = (env.GOOGLE_CLIENT_ID || "").trim();
  const googleClientSecret = (env.GOOGLE_CLIENT_SECRET || "").trim();
  const hasGoogle = Boolean(googleClientId && googleClientSecret);

  console.log(`[cognito:local] Checking LocalStack at ${LOCALSTACK_ENDPOINT}...`);
  await waitForLocalStack();

  // 1. Find or create User Pool
  const pools = awsCognito(["list-user-pools", "--max-results", "60"], region);
  let poolId = pools.UserPools?.find((p) => p.Name === USER_POOL_NAME)?.Id;

  if (poolId) {
    console.log(`[cognito:local] Reusing User Pool: ${poolId}`);
  } else {
    const created = awsCognito(
      [
        "create-user-pool",
        "--pool-name",
        USER_POOL_NAME,
        "--username-attributes",
        "email",
        "--auto-verified-attributes",
        "email",
      ],
      region,
    );
    poolId = created.UserPool.Id;
    console.log(`[cognito:local] Created User Pool: ${poolId}`);
  }

  // 2. Ensure User Pool Domain exists
  const domainInfo = awsCognito(
    ["describe-user-pool-domain", "--domain", domainPrefix],
    region,
  );
  if (!domainInfo.DomainDescription?.UserPoolId) {
    awsCognito(
      [
        "create-user-pool-domain",
        "--user-pool-id",
        poolId,
        "--domain",
        domainPrefix,
      ],
      region,
    );
    console.log(`[cognito:local] Created domain prefix: ${domainPrefix}`);
  } else {
    console.log(`[cognito:local] Reusing domain prefix: ${domainPrefix}`);
  }

  // 3. Configure Google Identity Provider if credentials are set in root .env
  const supportedProviders = ["COGNITO"];
  if (hasGoogle) {
    const providerDetails = JSON.stringify({
      client_id: googleClientId,
      client_secret: googleClientSecret,
      authorize_scopes: "openid email profile",
    });
    const attributeMapping = JSON.stringify({
      email: "email",
      email_verified: "email_verified",
      name: "name",
      picture: "picture",
    });

    const existingIdps = awsCognito(
      ["list-identity-providers", "--user-pool-id", poolId],
      region,
    );
    const hasExistingGoogle = existingIdps.Providers?.some(
      (p) => p.ProviderName === "Google",
    );

    if (hasExistingGoogle) {
      awsCognito(
        [
          "update-identity-provider",
          "--user-pool-id",
          poolId,
          "--provider-name",
          "Google",
          "--provider-details",
          providerDetails,
          "--attribute-mapping",
          attributeMapping,
        ],
        region,
      );
      console.log("[cognito:local] Updated Google Identity Provider");
    } else {
      awsCognito(
        [
          "create-identity-provider",
          "--user-pool-id",
          poolId,
          "--provider-name",
          "Google",
          "--provider-type",
          "Google",
          "--provider-details",
          providerDetails,
          "--attribute-mapping",
          attributeMapping,
        ],
        region,
      );
      console.log("[cognito:local] Created Google Identity Provider");
    }

    supportedProviders.push("Google");
  } else {
    console.log(
      "[cognito:local] GOOGLE_CLIENT_ID / GOOGLE_CLIENT_SECRET not set in .env -> configuring local Cognito OAuth2 without Google IdP for now.",
    );
  }

  // 4. Find or create App Client
  const clients = awsCognito(
    ["list-user-pool-clients", "--user-pool-id", poolId, "--max-results", "60"],
    region,
  );
  let clientId = clients.UserPoolClients?.find(
    (c) => c.ClientName === APP_CLIENT_NAME,
  )?.ClientId;

  const clientArgs = [
    "--user-pool-id",
    poolId,
    "--client-name",
    APP_CLIENT_NAME,
    "--allowed-o-auth-flows-user-pool-client",
    "--allowed-o-auth-flows",
    "code",
    "--allowed-o-auth-scopes",
    "openid",
    "email",
    "profile",
    "--callback-urls",
    ...callbackUrls,
    "--logout-urls",
    ...logoutUrls,
    "--supported-identity-providers",
    ...supportedProviders,
    "--explicit-auth-flows",
    "ALLOW_USER_PASSWORD_AUTH",
    "ALLOW_USER_SRP_AUTH",
    "ALLOW_REFRESH_TOKEN_AUTH",
  ];

  if (clientId) {
    awsCognito(
      ["update-user-pool-client", "--client-id", clientId, ...clientArgs],
      region,
    );
    console.log(`[cognito:local] Updated App Client: ${clientId}`);
  } else {
    const createdClient = awsCognito(
      ["create-user-pool-client", "--no-generate-secret", ...clientArgs],
      region,
    );
    clientId = createdClient.UserPoolClient.ClientId;
    console.log(`[cognito:local] Created App Client: ${clientId}`);
  }

  // 5. Sync backend/.env and frontend/web/.env.local
  const cognitoDomain = `http://${domainPrefix}.auth.${region}.localhost.localstack.cloud:4566`;
  const backendEnvPath = resolve(ROOT_DIR, "backend/.env");
  const frontendEnvPath = resolve(ROOT_DIR, "frontend/web/.env.local");

  upsertEnvFile(backendEnvPath, {
    COGNITO_REGION: region,
    COGNITO_USER_POOL_ID: poolId,
    COGNITO_CLIENT_ID: clientId,
    COGNITO_DOMAIN: cognitoDomain,
    COGNITO_ENDPOINT: LOCALSTACK_ENDPOINT,
    COGNITO_IDENTITY_PROVIDER: hasGoogle ? "Google" : "",
    COGNITO_REDIRECT_URI: callbackUrls[0],
    COGNITO_LOGOUT_URI: logoutUrls[0],
    AUTO_CONFIRM_LOCAL: "true",
  });

  if (!existsSync(frontendEnvPath)) {
    upsertEnvFile(frontendEnvPath, {
      NEXT_PUBLIC_API_URL: "http://localhost:8080",
      API_INTERNAL_URL: "http://localhost:8080",
    });
  }

  console.log("\n[cognito:local] Done! Updated backend/.env:");
  console.log(`  COGNITO_USER_POOL_ID=${poolId}`);
  console.log(`  COGNITO_CLIENT_ID=${clientId}`);
  console.log(`  COGNITO_DOMAIN=${cognitoDomain}`);
  console.log(`  COGNITO_IDENTITY_PROVIDER=${hasGoogle ? "Google" : "(empty - local Cognito)"}`);

  if (hasGoogle) {
    console.log(
      `\n  Google Cloud Console Authorized Redirect URI:\n  ${cognitoDomain}/oauth2/idpresponse\n`,
    );
  } else {
    console.log(
      '\n  Tip: Run "pnpm cognito:user" to create a local test user, or add GOOGLE_CLIENT_ID & GOOGLE_CLIENT_SECRET to .env and re-run "pnpm cognito:local".\n',
    );
  }
}

if (import.meta.main) {
  setupCognitoLocal().catch((err) => {
    console.error(`[cognito:local] Error: ${err.message}`);
    process.exit(1);
  });
}
