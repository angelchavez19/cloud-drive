import { execFileSync, spawn } from "node:child_process";
import { cpSync, existsSync, readdirSync, rmSync } from "node:fs";
import { homedir, tmpdir } from "node:os";
import { resolve } from "node:path";
import { parseEnvFile, ROOT_DIR } from "./lib/env.mjs";
import { startMockCognitoServer } from "./lib/mock-cognito.mjs";
import { setupStorageLocal } from "./setup-storage-local.mjs";

const BACKEND_PORT = Number(process.env.E2E_BROWSER_API_PORT || 8080);
const WEB_PORT = Number(process.env.E2E_BROWSER_WEB_PORT || 3000);
const BACKEND_URL = `http://localhost:${BACKEND_PORT}`;
const WEB_URL = `http://localhost:${WEB_PORT}`;

async function waitForUrl(url, timeoutMs = 30000) {
  const deadline = Date.now() + timeoutMs;
  while (Date.now() < deadline) {
    try {
      const res = await fetch(url);
      if (res.status < 500) return;
    } catch {
      // Server still starting
    }
    await new Promise((r) => setTimeout(r, 250));
  }
  throw new Error(`Timed out waiting for ${url} after ${timeoutMs}ms`);
}

async function stopChild(proc) {
  if (!proc || proc.exitCode !== null || proc.killed) return;
  proc.kill("SIGTERM");
  await Promise.race([
    new Promise((r) => proc.once("exit", r)),
    new Promise((r) => setTimeout(r, 3000)),
  ]);
  if (proc.exitCode === null) proc.kill("SIGKILL");
}

function findCachedChromium() {
  if (process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH) {
    return process.env.PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH;
  }
  const cacheDir = resolve(homedir(), ".cache", "ms-playwright");
  if (!existsSync(cacheDir)) return undefined;
  const dirs = readdirSync(cacheDir)
    .filter((d) => d.startsWith("chromium-"))
    .sort()
    .reverse();
  for (const dir of dirs) {
    for (const rel of ["chrome-linux64/chrome", "chrome-linux/chrome"]) {
      const candidate = resolve(cacheDir, dir, rel);
      if (existsSync(candidate)) return candidate;
    }
  }
  return undefined;
}

async function main() {
  // 1. Provision S3 (versioned + CORS + SQS event), DynamoDB, and SQS on LocalStack
  await setupStorageLocal();

  // 2. Ensure Next.js standalone production build exists with static/public assets
  const webDir = resolve(ROOT_DIR, "frontend/web");
  const nextBuildDir = resolve(webDir, ".next");
  const standaloneDir = resolve(nextBuildDir, "standalone/frontend/web");
  const standaloneServer = resolve(standaloneDir, "server.js");
  if (!existsSync(standaloneServer)) {
    console.log("[e2e:browser] Building Next.js production app...");
    execFileSync("pnpm", ["--filter", "web", "build"], {
      cwd: ROOT_DIR,
      env: { ...process.env, NEXT_PUBLIC_API_URL: BACKEND_URL },
      stdio: "inherit",
    });
  }
  cpSync(resolve(nextBuildDir, "static"), resolve(standaloneDir, ".next/static"), {
    recursive: true,
    force: true,
  });
  if (existsSync(resolve(webDir, "public"))) {
    cpSync(resolve(webDir, "public"), resolve(standaloneDir, "public"), {
      recursive: true,
      force: true,
    });
  }

  // 3. Start local Cognito IDP/JWKS emulator
  const mockCognito = await startMockCognitoServer();
  console.log(`[e2e:browser] Cognito emulator ready at ${mockCognito.endpoint}`);

  // 4. Build and start Go backend connected to live LocalStack
  const backendEnv = parseEnvFile(resolve(ROOT_DIR, "backend/.env"));
  const serverBin = resolve(tmpdir(), `cloud-drive-pw-api-${process.pid}`);
  execFileSync("go", ["-C", "backend", "build", "-o", serverBin, "./cmd/server"], {
    cwd: ROOT_DIR,
    stdio: "inherit",
  });

  const apiLogs = [];
  const webLogs = [];

  const apiProc = spawn(serverBin, [], {
    cwd: ROOT_DIR,
    env: {
      ...process.env,
      ...backendEnv,
      PORT: String(BACKEND_PORT),
      FRONTEND_URL: WEB_URL,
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
    stdio: ["ignore", "pipe", "pipe"],
  });
  apiProc.stdout.on("data", (d) => apiLogs.push(d.toString("utf8")));
  apiProc.stderr.on("data", (d) => apiLogs.push(d.toString("utf8")));

  let webProc = null;

  try {
    await waitForUrl(`${BACKEND_URL}/health`, 15000);
    console.log(`[e2e:browser] Go backend healthy at ${BACKEND_URL}`);

    // 5. Start Next.js standalone production server directly
    webProc = spawn(process.execPath, [standaloneServer], {
      cwd: standaloneDir,
      env: {
        ...process.env,
        HOSTNAME: "127.0.0.1",
        PORT: String(WEB_PORT),
        NEXT_PUBLIC_API_URL: BACKEND_URL,
        API_INTERNAL_URL: BACKEND_URL,
      },
      stdio: ["ignore", "pipe", "pipe"],
    });
    webProc.stdout.on("data", (d) => webLogs.push(d.toString("utf8")));
    webProc.stderr.on("data", (d) => webLogs.push(d.toString("utf8")));

    await waitForUrl(WEB_URL, 20000);
    console.log(`[e2e:browser] Next.js web server ready at ${WEB_URL}`);

    // 6. Execute Playwright browser tests asynchronously so mockCognito's HTTP server keeps serving!
    const cachedChromium = process.env.CI ? undefined : findCachedChromium();
    const exitCode = await new Promise((resolveExit, rejectExit) => {
      const pwProc = spawn(
        "pnpm",
        ["--filter", "web", "exec", "playwright", "test"],
        {
          cwd: ROOT_DIR,
          env: {
            ...process.env,
            E2E_WEB_URL: WEB_URL,
            ...(cachedChromium
              ? { PLAYWRIGHT_CHROMIUM_EXECUTABLE_PATH: cachedChromium }
              : {}),
          },
          stdio: "inherit",
        },
      );
      pwProc.on("error", rejectExit);
      pwProc.on("exit", (code) => resolveExit(code ?? 1));
    });

    if (exitCode !== 0) {
      throw new Error(`Playwright exited with code ${exitCode}`);
    }

    console.log("\n[e2e:browser] ✅ PLAYWRIGHT BROWSER E2E PASSED!");
  } catch (err) {
    console.error("\n[e2e:browser] ❌ PLAYWRIGHT E2E FAILED:", err?.message || err);
    if (apiLogs.length > 0) {
      console.error("\n--- Go Backend Logs ---\n" + apiLogs.join(""));
    }
    if (webLogs.length > 0) {
      console.error("\n--- Next.js Web Logs ---\n" + webLogs.join(""));
    }
    process.exitCode = 1;
  } finally {
    await stopChild(webProc);
    await stopChild(apiProc);
    await mockCognito.close();
    rmSync(serverBin, { force: true });
  }
}

main();
