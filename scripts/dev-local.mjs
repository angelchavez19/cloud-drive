import { execFileSync, spawn } from "node:child_process";
import { resolve } from "node:path";
import { parseEnvFile, ROOT_DIR } from "./lib/env.mjs";
import { startMockCognitoServer } from "./lib/mock-cognito.mjs";
import { setupStorageLocal } from "./setup-storage-local.mjs";

const BACKEND_PORT = Number(process.env.PORT || 8080);
const FRONTEND_URL = process.env.FRONTEND_URL || "http://localhost:3000";
const BACKEND_URL = `http://localhost:${BACKEND_PORT}`;

async function main() {
  console.log("[dev:local] Ensuring LocalStack is running...");
  execFileSync("docker", ["compose", "up", "--wait", "-d"], {
    cwd: ROOT_DIR,
    stdio: "inherit",
  });

  await setupStorageLocal();

  const mockCognito = await startMockCognitoServer();
  console.log(`[dev:local] Local Cognito IDP + TOTP MFA + JWKS ready at ${mockCognito.endpoint}`);
  console.log(`[dev:local] Live LocalStack S3 / DynamoDB / SQS at http://localhost:4566`);
  console.log(`[dev:local] Starting Go API (${BACKEND_URL}) and Next.js Web (${FRONTEND_URL})...\n`);

  const backendEnv = parseEnvFile(resolve(ROOT_DIR, "backend/.env"));

  const apiProc = spawn("go", ["-C", "backend", "run", "./cmd/server"], {
    cwd: ROOT_DIR,
    env: {
      ...process.env,
      ...backendEnv,
      PORT: String(BACKEND_PORT),
      FRONTEND_URL,
      BACKEND_URL,
      COOKIE_SECURE: "false",
      COGNITO_REGION: "us-east-1",
      COGNITO_USER_POOL_ID: mockCognito.poolId,
      COGNITO_CLIENT_ID: mockCognito.clientId,
      COGNITO_DOMAIN: mockCognito.domain,
      COGNITO_INTERNAL_DOMAIN: mockCognito.domain,
      COGNITO_ENDPOINT: mockCognito.endpoint,
      AUTO_CONFIRM_LOCAL: "true",
    },
    stdio: "inherit",
  });

  const webProc = spawn("pnpm", ["--filter", "web", "dev"], {
    cwd: ROOT_DIR,
    env: {
      ...process.env,
      NEXT_PUBLIC_API_URL: BACKEND_URL,
      API_INTERNAL_URL: BACKEND_URL,
    },
    stdio: "inherit",
  });

  const shutdown = async () => {
    apiProc.kill("SIGTERM");
    webProc.kill("SIGTERM");
    await mockCognito.close();
    process.exit(0);
  };

  process.on("SIGINT", () => void shutdown());
  process.on("SIGTERM", () => void shutdown());
}

main().catch((err) => {
  console.error("[dev:local] Error:", err);
  process.exit(1);
});
