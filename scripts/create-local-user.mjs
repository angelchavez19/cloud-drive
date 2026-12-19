import { execFileSync } from "node:child_process";
import { resolve } from "node:path";
import { parseEnvFile, ROOT_DIR } from "./lib/env.mjs";

const backendEnv = parseEnvFile(resolve(ROOT_DIR, "backend/.env"));
const endpoint = backendEnv.COGNITO_ENDPOINT || "http://localhost:4566";
const region = backendEnv.COGNITO_REGION || "us-east-1";
const userPoolId = backendEnv.COGNITO_USER_POOL_ID;

const [email = "dev@clouddrive.local", password = "DevPass123!"] =
  process.argv.slice(2).filter((arg) => arg !== "--");

if (!userPoolId) {
  console.error(
    '[cognito:user] Missing COGNITO_USER_POOL_ID in backend/.env. Run "pnpm setup" or "pnpm cognito:local" first.',
  );
  process.exit(1);
}

function awsCognito(args) {
  return execFileSync(
    "aws",
    ["--endpoint-url", endpoint, "--region", region, "cognito-idp", ...args],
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
}

try {
  awsCognito([
    "admin-create-user",
    "--user-pool-id",
    userPoolId,
    "--username",
    email,
    "--user-attributes",
    `Name=email,Value=${email}`,
    "Name=email_verified,Value=true",
    "Name=name,Value=CloudDrive Dev",
    "--message-action",
    "SUPPRESS",
  ]);
  console.log(`[cognito:user] Created user: ${email}`);
} catch (err) {
  const stderr = err.stderr?.toString() || "";
  if (stderr.includes("UsernameExistsException")) {
    console.log(`[cognito:user] User already exists: ${email}`);
  } else {
    console.error(`[cognito:user] Failed to create user: ${stderr || err.message}`);
    process.exit(1);
  }
}

awsCognito([
  "admin-set-user-password",
  "--user-pool-id",
  userPoolId,
  "--username",
  email,
  "--password",
  password,
  "--permanent",
]);

console.log(`[cognito:user] Ready! Login credentials:`);
console.log(`  Email:    ${email}`);
console.log(`  Password: ${password}`);
