import { execFileSync } from "node:child_process";
import { loadRootEnv } from "./lib/env.mjs";

function checkAwsCli(env) {
  try {
    const out = execFileSync("aws", ["sts", "get-caller-identity", "--output", "json"], {
      env,
      encoding: "utf8",
      stdio: ["ignore", "pipe", "pipe"],
    });
    return { ok: true, identity: JSON.parse(out) };
  } catch (err) {
    return {
      ok: false,
      error: String(err?.stderr || err?.message || err).trim(),
    };
  }
}

function checkBootstrap(env, region) {
  try {
    execFileSync(
      "aws",
      ["cloudformation", "describe-stacks", "--stack-name", "CDKToolkit", "--region", region],
      {
        env,
        encoding: "utf8",
        stdio: ["ignore", "pipe", "pipe"],
      },
    );
    return true;
  } catch {
    return false;
  }
}

function main() {
  const env = loadRootEnv();
  const region = (env.AWS_REGION || "us-east-1").trim();
  const retainData = env.RETAIN_DATA === "true";
  const errors = [];
  const warnings = [];

  console.log("[cdk:preflight] Checking AWS production deployment readiness...\n");

  // 1. AWS CLI credentials
  const aws = checkAwsCli(env);
  if (!aws.ok) {
    errors.push(
      `AWS credentials are not configured. Run "aws configure" or "aws sso login" first.\n    Details: ${aws.error}`,
    );
  } else {
    console.log(
      `  ✓ AWS Account: ${aws.identity.Account} (${aws.identity.Arn}) in region ${region}`,
    );

    // 2. CDK bootstrap check
    if (checkBootstrap(env, region)) {
      console.log(`  ✓ CDKToolkit bootstrap stack found in ${region}`);
    } else {
      errors.push(
        `CDK is not bootstrapped in ${region}. Run: pnpm --filter ./aws/cloud-drive exec cdk bootstrap aws://${aws.identity.Account}/${region}`,
      );
    }
  }

  // 3. Cognito domain prefix
  const domainPrefix = (env.COGNITO_DOMAIN_PREFIX || "").trim();
  if (!domainPrefix || domainPrefix === "cloud-drive-auth") {
    warnings.push(
      'COGNITO_DOMAIN_PREFIX is empty or still set to "cloud-drive-auth". Cognito domain prefixes must be globally unique across all AWS accounts (e.g. "cloud-drive-prod-<yourname>").',
    );
  } else {
    console.log(`  ✓ COGNITO_DOMAIN_PREFIX: ${domainPrefix}`);
  }

  // 4. Google OAuth credentials (prefer AWS Secrets Manager)
  const googleId = (env.GOOGLE_CLIENT_ID || "").trim();
  const googleSecretName = (env.GOOGLE_CLIENT_SECRET_NAME || "").trim();
  const googleSecretPlain = (env.GOOGLE_CLIENT_SECRET || "").trim();
  if (!googleId || (!googleSecretName && !googleSecretPlain)) {
    warnings.push(
      "GOOGLE_CLIENT_ID / GOOGLE_CLIENT_SECRET_NAME are not set. Cognito will deploy with email/password only until Google OAuth credentials are configured.",
    );
  } else if (googleSecretName) {
    console.log(
      `  ✓ Google OAuth2 configured via AWS Secrets Manager (${googleSecretName})`,
    );
  } else if (retainData) {
    errors.push(
      "Plaintext GOOGLE_CLIENT_SECRET is not allowed when RETAIN_DATA=true. Store the secret in AWS Secrets Manager and set GOOGLE_CLIENT_SECRET_NAME.",
    );
  } else {
    warnings.push(
      "Using plaintext GOOGLE_CLIENT_SECRET. For production, store it in AWS Secrets Manager and set GOOGLE_CLIENT_SECRET_NAME instead.",
    );
  }

  // 5. Thumbnail worker Lambda isolation
  const deployThumbnailLambda = env.DEPLOY_THUMBNAIL_LAMBDA !== "false";
  if (deployThumbnailLambda) {
    console.log(
      "  ✓ Isolated ARM64 Go Thumbnail Lambda enabled ($0 idle cost; API container will disable embedded worker)",
    );
  } else {
    warnings.push(
      "DEPLOY_THUMBNAIL_LAMBDA=false — thumbnail processing will run inside the HTTP API container.",
    );
  }

  // 6. SNS alarm notification targets
  const alarmEmails = (env.ALARM_NOTIFICATION_EMAILS || "").trim();
  const alarmWebhook = (env.ALARM_WEBHOOK_URL || "").trim();
  if (!alarmEmails && !alarmWebhook) {
    warnings.push(
      "ALARM_NOTIFICATION_EMAILS and ALARM_WEBHOOK_URL are both empty. The SNS topic will be created, but no email or Slack/webhook will receive CloudWatch alerts until subscribed.",
    );
  } else {
    if (alarmEmails) {
      console.log(`  ✓ SNS Alarm Emails: ${alarmEmails}`);
    }
    if (alarmWebhook) {
      if (!alarmWebhook.startsWith("https://")) {
        errors.push("ALARM_WEBHOOK_URL must start with https://");
      } else {
        console.log("  ✓ SNS Alarm HTTPS Webhook configured");
      }
    }
  }

  // 7. Compute engine, cost profile, HTTPS & custom domain validation
  const deployBackend = env.DEPLOY_BACKEND === "true";
  const deployFrontend = env.DEPLOY_FRONTEND === "true";
  const backendCompute = (env.BACKEND_COMPUTE || "fargate").trim().toLowerCase();
  const deploymentProfile = (env.DEPLOYMENT_PROFILE || "budget").trim().toLowerCase();
  const certArn = (env.ACM_CERTIFICATE_ARN || "").trim();
  const apiDomain = (env.API_DOMAIN_NAME || "").trim();
  const frontendDomain = (env.FRONTEND_DOMAIN_NAME || "").trim();
  const zoneId = (env.HOSTED_ZONE_ID || "").trim();
  const zoneName = (env.HOSTED_ZONE_NAME || "").trim();

  if (backendCompute !== "fargate" && backendCompute !== "lambda") {
    errors.push(
      `Invalid BACKEND_COMPUTE="${backendCompute}". Expected "fargate" or "lambda".`,
    );
  }
  if (deploymentProfile !== "budget" && deploymentProfile !== "ha") {
    errors.push(
      `Invalid DEPLOYMENT_PROFILE="${deploymentProfile}". Expected "budget" or "ha".`,
    );
  }
  if (deployFrontend && !deployBackend) {
    errors.push("DEPLOY_FRONTEND=true requires DEPLOY_BACKEND=true.");
  }
  if (deployFrontend && backendCompute === "lambda") {
    errors.push(
      'DEPLOY_FRONTEND=true on ECS cannot be combined with BACKEND_COMPUTE="lambda". Deploy Next.js on Vercel/Cloudflare Pages or use BACKEND_COMPUTE="fargate".',
    );
  }

  if (deployBackend) {
    if (backendCompute === "lambda") {
      console.log(
        "  ✓ Backend compute: Serverless Go API Lambda (ARM64 provided.al2023) + HTTPS Function URL ($0/mo idle, no VPC/NAT/ALB)",
      );
    } else {
      console.log(
        `  ✓ Backend compute: ECS Fargate (${deploymentProfile} profile, frontend=${deployFrontend})`,
      );
      if (deploymentProfile === "budget") {
        console.log(
          "    → Budget profile: public subnets (0 NAT Gateways), 1 task/service, single shared ALB",
        );
      } else {
        console.log(
          "    → HA profile: private subnets (1 NAT Gateway), 2 tasks/service, dedicated ALBs",
        );
      }

      const hasManagedCert = Boolean(zoneId && zoneName && (apiDomain || frontendDomain));
      if (!certArn && !hasManagedCert) {
        warnings.push(
          "No ACM_CERTIFICATE_ARN and no Route53 Hosted Zone + domain configured. ALB will deploy over plain HTTP (COOKIE_SECURE=false). Set either ACM_CERTIFICATE_ARN or HOSTED_ZONE_ID + HOSTED_ZONE_NAME + API_DOMAIN_NAME/FRONTEND_DOMAIN_NAME for HTTPS.",
        );
      } else if (certArn) {
        console.log("  ✓ Using existing ACM_CERTIFICATE_ARN for HTTPS (COOKIE_SECURE=true)");
      } else {
        console.log(
          `  ✓ CDK will auto-provision a DNS-validated ACM certificate in Route53 zone ${zoneName}`,
        );
      }

      if ((zoneId && !zoneName) || (!zoneId && zoneName)) {
        errors.push("Both HOSTED_ZONE_ID and HOSTED_ZONE_NAME must be set together.");
      }
    }
  } else {
    warnings.push(
      "DEPLOY_BACKEND is not true — CDK will deploy the $0-idle serverless data/event layer only (Cognito, S3, DynamoDB, SQS, Lambdas, CloudWatch Alarms, and SNS).",
    );
  }

  if (!retainData) {
    warnings.push(
      "RETAIN_DATA is not true. Set RETAIN_DATA=true for production so S3, DynamoDB (+ PITR), and Cognito are retained if the stack is ever deleted.",
    );
  } else {
    console.log("  ✓ RETAIN_DATA=true (Retain policy + DynamoDB Point-in-Time Recovery enabled)");
  }

  if (warnings.length > 0) {
    console.log("\nWarnings:");
    for (const w of warnings) {
      console.log(`  ⚠ ${w}`);
    }
  }

  if (errors.length > 0) {
    console.error("\nBlocking issues before pnpm cdk:deploy:");
    for (const e of errors) {
      console.error(`  ✗ ${e}`);
    }
    process.exit(1);
  }

  console.log('\n[cdk:preflight] ✅ Ready! Run "pnpm cdk:diff" then "pnpm cdk:deploy".');
}

main();
