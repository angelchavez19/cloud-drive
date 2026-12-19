import { execFileSync } from "node:child_process";
import { resolve } from "node:path";
import { loadRootEnv, ROOT_DIR } from "./lib/env.mjs";

const cdkArgs = process.argv.slice(2);
if (cdkArgs.length === 0) {
  console.error("Usage: node scripts/cdk.mjs <synth|diff|deploy|destroy> [args...]");
  process.exit(1);
}

const env = loadRootEnv();

execFileSync("pnpm", ["exec", "cdk", ...cdkArgs], {
  cwd: resolve(ROOT_DIR, "aws/cloud-drive"),
  env,
  stdio: "inherit",
});
