# CloudDrive

A minimalist, production-grade cloud storage platform (Google Drive clone) built with **Go**, **Next.js**, and **AWS CDK**. Designed around direct-to-S3 uploads, single-table DynamoDB modeling, event-driven serverless thumbnail generation, hybrid Cognito authentication (Google OAuth2 + email/password + TOTP MFA), and `$0/month` idle serverless deployment options.

> **Architecture Case Study (Blog):** [Read in English](https://caminoasenior.angelchavez.dev/articles/case-studies/cloud-drive-architecture) · [Leer en Español](https://caminoasenior.angelchavez.dev/es/articles/case-studies/cloud-drive-architecture)

---

## Architecture

```mermaid
flowchart LR
  Browser["Browser (Next.js 16 + React 19)"] -->|"HTTPS (HttpOnly Cookies)"| Web["Web Frontend<br/>Vercel / Cloudflare / ECS"]
  Browser -->|"REST API + Auth"| API["Go HTTP API<br/>Lambda Function URL / ECS Fargate"]
  Browser -->|"Direct Presigned PUT /<br/>8 MB Multipart Upload"| S3["Amazon S3 (Private, Versioned)<br/>users/&lt;sub&gt;/&lt;id&gt;/&lt;file&gt;"]

  API -->|"PKCE OAuth2 + TOTP MFA + JWKS"| Cognito["Amazon Cognito<br/>+ PreSignUp Linker Lambda<br/>+ Google OAuth (Secrets Manager)"]
  API -->|"Metadata, Quotas, Shares,<br/>Rate Limits & Step-Up TTL"| DDB["Amazon DynamoDB<br/>Single-Table (PK/SK + GSI1/GSI2)"]
  API -->|"Presign & HeadObject"| S3
  API -->|"Async Share Invites"| EmailQ["SQS Email Queue (+ DLQ)"] -->|"SES v2 / SMTP"| Mail["Amazon SES / SMTP"]

  S3 -->|"ObjectCreated (prefix: users/)"| ThumbQ["SQS Thumbnail Queue (+ DLQ)"]
  ThumbQ -->|"Partial Batch Response"| ThumbLambda["Isolated Go Thumbnail Lambda<br/>(ARM64 provided.al2023)"]
  ThumbLambda -->|"GET original + PUT thumbnails/..."| S3
  ThumbLambda -->|"Update thumbnailStatus=READY"| DDB

  ThumbQ -.->|"CloudWatch Alarms"| SNS["SNS Alerts Topic (TLS)<br/>Email / Slack / PagerDuty"]
  EmailQ -.->|"CloudWatch Alarms"| SNS
```

> Deep-dive architectural trade-offs and design records live in [DECISIONS.md](./DECISIONS.md) (ADR-001 through ADR-010).

---

## Key Features

- **Hybrid Authentication & Account Security**: Amazon Cognito with Google OAuth2 (`Authorization Code + PKCE S256`), email/password sign-in, TOTP MFA enrollment/challenge, `PreSignUp` Lambda account linking (blocks unconfirmed pre-hijacking), SSR cookie auto-refresh (`frontend/web/proxy.ts`), and DynamoDB-backed distributed rate limiting & single-use step-up tokens.
- **Direct-to-S3 Uploads & Native File Versioning**: Single presigned `PUT` (`< 20 MB`) and parallel S3 Multipart Upload (`8 MB` chunks, up to `2 GB`, abort cleanup), authoritative `HeadObject` size/quota verification, and S3 object versioning with non-destructive restore.
- **Isolated Serverless Thumbnail Pipeline**: `S3 (users/) -> SQS (+ DLQ) -> ARM64 Go Lambda (provided.al2023)` with 3-layer magic-byte/container validation, decompression-bomb limits, and JPEG thumbnail generation for images (JPEG/PNG/GIF), Office documents (`.docx`, `.xlsx`, `.pptx`), PDFs, and text/code files — completely isolated from HTTP API latency.
- **Sharing & Permissions**: Public share links with optional PBKDF2-HMAC-SHA256 password protection and expiration; email collaborator sharing (`viewer` / `editor`) with recursive folder inheritance, scoped breadcrumbs, and async email invitations (Amazon SES v2 or SMTP via `wneessen/go-mail`).
- **Lightweight Go Backend**: Custom pure-Go AWS SigV4 clients (`S3`, `DynamoDB`, `SQS`, `Cognito IDP`, `SES v2`) + native AWS Lambda custom runtime adapters (`provided.al2023`), keeping binaries small and builds fast.
- **Full LocalStack Parity & CI E2E**: Local development and GitHub Actions run against real LocalStack S3, DynamoDB, and SQS containers plus a Chromium Playwright browser suite.

---

## Tech Stack

| Layer | Technology |
| --- | --- |
| **Frontend** | Next.js 16 (App Router, `standalone`), React 19, Tailwind CSS v4, Radix UI / shadcn, Biome, Playwright |
| **Backend** | Go 1.26 (`net/http`), pure-Go AWS SigV4 clients, pure-Go Lambda runtimes (`provided.al2023`), `wneessen/go-mail` |
| **Infrastructure (IaC)** | AWS CDK v2 (TypeScript), Jest assertions, CloudWatch Alarms -> TLS SNS |
| **AWS Services** | Cognito, S3, DynamoDB, SQS (+ DLQs), Lambda (ARM64), Secrets Manager, ECS Fargate / ALB, SES, ACM, Route53 |

---

## Quickstart (Local Development)

### Prerequisites

- **Node.js 22+** & **pnpm 12** (`corepack enable`)
- **Go 1.26+**
- **Docker** (for LocalStack S3, DynamoDB, and SQS)

### Run Locally in 3 Commands

```bash
# 1. Install workspace dependencies
pnpm install

# 2. Initialize local .env files
pnpm env:init

# 3. Boot LocalStack (S3/DynamoDB/SQS), local Cognito/TOTP emulator, Go API (:8080), and Next.js (:3000)
pnpm dev:local
```

Open **[http://localhost:3000](http://localhost:3000)** and create an account (auto-confirmed locally).

### Useful Development & Verification Commands

```bash
pnpm test              # Unit tests across AWS CDK (Jest) and Go backend
pnpm check             # Biome lint/format check + go vet
pnpm build             # Next.js production build + CDK tsc + Go binaries
pnpm test:e2e:local    # 11-suite live LocalStack API/S3/DynamoDB/SQS E2E tests
pnpm test:e2e:browser  # Full Chromium Playwright browser E2E suite against LocalStack
```

To run the isolated thumbnail worker locally as a standalone process instead of embedded inside `cmd/server`:

```bash
ENABLE_EMBEDDED_THUMBNAIL_WORKER=false pnpm dev:api
go -C backend run ./cmd/thumbnail-worker
```

---

## AWS Deployment & Cost Profiles

All AWS infrastructure lives in [`aws/cloud-drive`](./aws/cloud-drive/lib/cloud-drive-stack.ts). Run `pnpm cdk:preflight` before deploying to verify AWS credentials, CDK bootstrap, Secrets Manager config, HTTPS domains, and alarm targets.

| Profile | Environment Flags | AWS Compute Topology | Est. Idle Cost | Best For |
| --- | --- | --- | --- | --- |
| **Data & Events Only** *(default)* | `DEPLOY_BACKEND=false` | Cognito, S3, DynamoDB, SQS (+ DLQs), PreSignUp & Thumbnail Lambdas, CloudWatch/SNS | **$0 / mo** | Backend hosted elsewhere or staging data layer |
| **Serverless Demo** *(recommended for portfolios)* | `DEPLOY_BACKEND=true`<br/>`BACKEND_COMPUTE=lambda` | ARM64 Go API Lambda + HTTPS Function URL + Thumbnail Lambda (pair Next.js with Vercel / Cloudflare Pages) | **$0 / mo** | Public portfolio demos & low-traffic production |
| **Budget ECS** | `DEPLOY_BACKEND=true`<br/>`BACKEND_COMPUTE=fargate`<br/>`DEPLOYMENT_PROFILE=budget` | Public subnets (`0` NAT Gateways), `1` task/service, **single shared ALB** (host or path routing if `DEPLOY_FRONTEND=true`) | **~$25–$35 / mo** | Always-warm containers without NAT/2nd-ALB overhead |
| **Production HA ECS** | `DEPLOY_BACKEND=true`<br/>`BACKEND_COMPUTE=fargate`<br/>`DEPLOYMENT_PROFILE=ha`<br/>`RETAIN_DATA=true` | Private subnets (`1` NAT Gateway), `2` tasks/service, dedicated ALBs, ACM HTTPS, DynamoDB PITR, Retain policies | **~$90–$100 / mo** | Multi-AZ production workloads |

### Deploying to AWS

```bash
# 1. Store Google OAuth2 client secret in AWS Secrets Manager (never plaintext in production)
aws secretsmanager create-secret \
  --name cloud-drive/google-oauth \
  --secret-string '{"client_secret":"<YOUR_GOOGLE_CLIENT_SECRET>"}'

# 2. Configure .env (see .env.example for all options)
#    GOOGLE_CLIENT_ID=...
#    GOOGLE_CLIENT_SECRET_NAME=cloud-drive/google-oauth
#    GOOGLE_CLIENT_SECRET_JSON_FIELD=client_secret
#    DEPLOY_BACKEND=true
#    BACKEND_COMPUTE=lambda

# 3. Validate readiness, inspect diff, and deploy
pnpm cdk:preflight
pnpm cdk:diff
pnpm cdk:deploy
```

---

## Repository Structure

```text
.
├── aws/cloud-drive/          # AWS CDK v2 stack, PreSignUp Lambda, and Jest template tests
├── backend/
│   ├── cmd/server/           # Go HTTP API (supports both HTTP server and Lambda Function URL)
│   ├── cmd/thumbnail-worker/ # Isolated Go thumbnail worker (AWS Lambda ARM64 + standalone SQS worker)
│   └── internal/             # auth, awsclient (SigV4), config, drive, lambdahttp, notify, thumbnail
├── frontend/web/             # Next.js 16 web app, SSR proxy refresh, and Playwright E2E tests
├── scripts/                  # LocalStack bootstrap, mock Cognito/TOTP server, E2E runners, CDK preflight
├── DECISIONS.md              # Architecture Decision Records (ADR-001 – ADR-010)
└── docker-compose.yml        # LocalStack container setup
```
