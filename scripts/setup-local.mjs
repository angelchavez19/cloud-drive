import { execFileSync } from "node:child_process";
import { initEnvFiles } from "./init-env.mjs";
import { ROOT_DIR } from "./lib/env.mjs";
import { setupCognitoLocal } from "./setup-cognito-local.mjs";
import { setupStorageLocal } from "./setup-storage-local.mjs";

async function main() {
  initEnvFiles();

  console.log("[setup] Starting LocalStack...");
  execFileSync("docker", ["compose", "up", "--wait", "-d"], {
    cwd: ROOT_DIR,
    stdio: "inherit",
  });

  try {
    await setupCognitoLocal();
  } catch (err) {
    const msg = String(err?.stderr || err?.message || err);
    if (msg.includes("not included within your LocalStack license")) {
      console.warn(
        "[setup] Skipping LocalStack Cognito provisioning (cognito-idp requires LocalStack Pro). Continuing with S3, DynamoDB, and SQS...",
      );
    } else {
      throw err;
    }
  }
  await setupStorageLocal();

  console.log('[setup] All set! Run "pnpm dev" to start the Go backend and Next.js frontend.');
}

main().catch((err) => {
  console.error(`[setup] Error: ${err.message}`);
  process.exit(1);
});
