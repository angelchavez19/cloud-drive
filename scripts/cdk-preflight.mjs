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

  // 4. Google OAuth credentials
  const googleId = (env.GOOGLE_CLIENT_ID || "").trim();
  const googleSecret = (env.GOOGLE_CLIENT_SECRET || "").trim();
  if (!googleId || !googleSecret) {
    warnings.push(
      "GOOGLE_CLIENT_ID / GOOGLE_CLIENT_SECRET are not set. Cognito will deploy with email/password only until Google OAuth credentials are configured.",
    );
  } else {
    console.log("  ✓ Google OAuth2 credentials configured");
  }

  // 5. SNS alarm notification targets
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

  // 6. ECS Fargate + HTTPS + Custom domain validation
  const deployBackend = env.DEPLOY_BACKEND === "true";
  const deployFrontend = env.DEPLOY_FRONTEND === "true";
  const certArn = (env.ACM_CERTIFICATE_ARN || "").trim();
  const apiDomain = (env.API_DOMAIN_NAME || "").trim();
  const frontendDomain = (env.FRONTEND_DOMAIN_NAME || "").trim();
  const zoneId = (env.HOSTED_ZONE_ID || "").trim();
  const zoneName = (env.HOSTED_ZONE_NAME || "").trim();

  if (deployFrontend && !deployBackend) {
    errors.push("DEPLOY_FRONTEND=true requires DEPLOY_BACKEND=true.");
  }

  if (deployBackend) {
    console.log(
      `  ✓ ECS Fargate deployment enabled (backend=true, frontend=${deployFrontend})`,
    );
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
  } else {
    warnings.push(
      "DEPLOY_BACKEND is not true — CDK will deploy Cognito, S3, DynamoDB, SQS, CloudWatch Alarms, and SNS only (no ECS Fargate services).",
    );
  }

  if (env.RETAIN_DATA !== "true") {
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
