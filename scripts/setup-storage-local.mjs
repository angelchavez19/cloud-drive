import { execFileSync } from "node:child_process";
import { resolve } from "node:path";
import { initEnvFiles } from "./init-env.mjs";
import { loadRootEnv, ROOT_DIR, upsertEnvFile } from "./lib/env.mjs";

const LOCALSTACK_ENDPOINT =
  process.env.LOCALSTACK_ENDPOINT || "http://localhost:4566";
const DEFAULT_BUCKET = "cloud-drive-files-local";
const DEFAULT_TABLE = "cloud-drive-items";

function awsCli(service, args, region) {
  const output = execFileSync(
    "aws",
    [
      "--endpoint-url",
      LOCALSTACK_ENDPOINT,
      "--region",
      region,
      service,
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

export async function setupStorageLocal() {
  initEnvFiles();

  const env = loadRootEnv();
  const region = env.AWS_REGION || "us-east-1";
  const bucketName = (env.S3_BUCKET_NAME || "").trim() || DEFAULT_BUCKET;
  const tableName = (env.DYNAMODB_TABLE_NAME || "").trim() || DEFAULT_TABLE;
  const frontendUrl = (env.FRONTEND_URL || "http://localhost:3000")
    .trim()
    .replace(/\/+$/, "");

  console.log(
    `[storage:local] Provisioning S3 (${bucketName}) and DynamoDB (${tableName}) on ${LOCALSTACK_ENDPOINT}...`,
  );

  // 1. Ensure S3 bucket exists
  try {
    awsCli("s3api", ["head-bucket", "--bucket", bucketName], region);
    console.log(`[storage:local] Reusing S3 bucket: ${bucketName}`);
  } catch {
    const createArgs = ["create-bucket", "--bucket", bucketName];
    if (region !== "us-east-1") {
      createArgs.push(
        "--create-bucket-configuration",
        `LocationConstraint=${region}`,
      );
    }
    awsCli("s3api", createArgs, region);
    console.log(`[storage:local] Created S3 bucket: ${bucketName}`);
  }

  // 2. Configure CORS so the browser can upload/download directly with presigned URLs
  const corsConfig = JSON.stringify({
    CORSRules: [
      {
        AllowedOrigins: [frontendUrl],
        AllowedMethods: ["GET", "PUT", "HEAD"],
        AllowedHeaders: ["*"],
        ExposeHeaders: ["ETag"],
        MaxAgeSeconds: 3600,
      },
    ],
  });
  awsCli(
    "s3api",
    ["put-bucket-cors", "--bucket", bucketName, "--cors-configuration", corsConfig],
    region,
  );

  // 3. Ensure DynamoDB single-table exists with GSI1 and GSI2
  let tableExists = false;
  try {
    awsCli("dynamodb", ["describe-table", "--table-name", tableName], region);
    tableExists = true;
    console.log(`[storage:local] Reusing DynamoDB table: ${tableName}`);
  } catch {
    tableExists = false;
  }

  if (!tableExists) {
    awsCli(
      "dynamodb",
      [
        "create-table",
        "--table-name",
        tableName,
        "--billing-mode",
        "PAY_PER_REQUEST",
        "--attribute-definitions",
        JSON.stringify([
          { AttributeName: "PK", AttributeType: "S" },
          { AttributeName: "SK", AttributeType: "S" },
          { AttributeName: "GSI1PK", AttributeType: "S" },
          { AttributeName: "GSI1SK", AttributeType: "S" },
          { AttributeName: "GSI2PK", AttributeType: "S" },
          { AttributeName: "GSI2SK", AttributeType: "S" },
        ]),
        "--key-schema",
        JSON.stringify([
          { AttributeName: "PK", KeyType: "HASH" },
          { AttributeName: "SK", KeyType: "RANGE" },
        ]),
        "--global-secondary-indexes",
        JSON.stringify([
          {
            IndexName: "GSI1",
            KeySchema: [
              { AttributeName: "GSI1PK", KeyType: "HASH" },
              { AttributeName: "GSI1SK", KeyType: "RANGE" },
            ],
            Projection: { ProjectionType: "ALL" },
          },
          {
            IndexName: "GSI2",
            KeySchema: [
              { AttributeName: "GSI2PK", KeyType: "HASH" },
              { AttributeName: "GSI2SK", KeyType: "RANGE" },
            ],
            Projection: { ProjectionType: "ALL" },
          },
        ]),
      ],
      region,
    );
    console.log(`[storage:local] Created DynamoDB table: ${tableName}`);
  }

  const backendEnvPath = resolve(ROOT_DIR, "backend/.env");
  upsertEnvFile(backendEnvPath, {
    S3_BUCKET_NAME: bucketName,
    S3_ENDPOINT: LOCALSTACK_ENDPOINT,
    S3_PUBLIC_ENDPOINT: LOCALSTACK_ENDPOINT,
    S3_FORCE_PATH_STYLE: "true",
    DYNAMODB_TABLE_NAME: tableName,
    DYNAMODB_ENDPOINT: LOCALSTACK_ENDPOINT,
  });

  console.log("[storage:local] Done! Updated backend/.env with S3 and DynamoDB settings.");
}

if (import.meta.main) {
  setupStorageLocal().catch((err) => {
    console.error(`[storage:local] Error: ${err.message}`);
    process.exit(1);
  });
}
