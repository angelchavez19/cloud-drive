# Architecture Decision Records (DECISIONS)

Technical and architectural decisions for **CloudDrive**.

---

## ADR-001: Hybrid Amazon Cognito Authentication (OAuth2 + Email/Password + OAuth-First Linking)

- **Status**: Accepted and Implemented
- **Context**: CloudDrive needs both Google OAuth2 and email/password authentication without creating duplicate accounts or opening account pre-hijacking vectors.
- **Decision**:
  - Use an Amazon Cognito User Pool with `Authorization Code + PKCE (S256)` for OAuth2 and `USER_PASSWORD_AUTH` for email/password sign-in, backed by `HttpOnly` cookies verified against JWKS.
  - When an existing confirmed email/password user signs in via Google (with `email_verified=true`), a `PreSignUp` Lambda trigger (plus callback reconciliation in Go for LocalStack) links the Google identity via `AdminLinkProviderForUser` and deletes any `UNCONFIRMED` native squatter account.
  - When an email already exists via OAuth and someone tries to register a password, the submitted password is discarded immediately and fresh OAuth authentication is required first to mint a single-use, 5-minute server-side step-up token bound to `(sub, email)` before `POST /auth/password/setup` is allowed.
- **Consequences**: Unified user identity (`sub`) across sign-in methods and strong defense against pre-hijacking and CSRF; requires IAM permissions for Cognito admin calls on the backend.

---

## ADR-002: S3 + DynamoDB Single-Table with Direct Client Uploads (Presigned & Multipart)

- **Status**: Accepted and Implemented
- **Context**: Proxying large file uploads through the Go API server wastes memory and bandwidth and limits horizontal scalability.
- **Decision**:
  - Store user objects in a private **Amazon S3** bucket (`BLOCK_ALL`, `S3_MANAGED` encryption, `enforceSSL`) isolated under `users/<userSub>/<itemId>/<sanitizedFilename>`.
  - Store file/folder metadata, user quotas, and public share links in a single **Amazon DynamoDB** table (`cloud-drive-items`) using `PK`/`SK`, `GSI1` (folder listing and per-file shares), and `GSI2` (recent files and trash).
  - Upload directly from the browser using a single presigned `PUT` for files `< 20 MB` and **S3 Multipart Upload** (`8 MB` parts, up to 3 concurrent parts, retries, and `AbortMultipartUpload` cancellation) for larger files up to `2 GB`. Always confirm authoritative file size via S3 `HeadObject` before activating an item or updating storage quota.
  - Prevent quota TOCTOU races and duplicate-completion double-billing inside the same DynamoDB table: `ActivatePendingUpload` atomically transitions `PENDING -> ACTIVE` with `ConditionExpression: "attribute_exists(PK) AND #status = :pending"`, and `ConsumeQuota` atomically updates `USER#<sub>|QUOTA` via `UpdateItem` (`ADD usedBytes :deltaBytes, fileCount :deltaFiles` conditioned on `attribute_not_exists(usedBytes) OR usedBytes <= :maxAllowed`), deleting the S3 object and item on `ConditionalCheckFailedException`. Permanent deletes and smaller version updates release quota via atomic `ADD` decrements (with conditional zero-clamping fallback) so they never clobber concurrent uploads.
- **Consequences**: Fast, low-memory Go backend that only handles metadata and SigV4 signing.

---

## ADR-003: Pure-Go Stdlib AWS Clients with SigV4 Signing

- **Status**: Accepted and Implemented
- **Context**: Keep the Go backend lightweight with zero external dependencies, fast offline compilation, and deterministic HTTP-level unit tests.
- **Decision**: Maintain an internal AWS Signature Version 4 signer (`backend/internal/awsclient/sigv4.go`) using Go's standard library for Cognito IDP, DynamoDB JSON API, S3 (presigned URLs, object operations, and multipart XML), and SQS.
- **Consequences**: Tiny static binary and zero external dependency tree in `backend/go.mod`. For future ECS/App Runner deployments with dynamic IAM Task Roles, credential loading can be extended with the ECS/IMDS metadata endpoint or `aws-sdk-go-v2/config`.

---

## ADR-004: Asynchronous Thumbnail Architecture (`S3 -> SQS (+ DLQ) -> Go Worker/Lambda`)

- **Status**: Accepted and Implemented
- **Date**: 2026-12-20

### Context
In CloudDrive's grid view, users expect crisp visual previews for images and common documents (PDF, Word, Excel, PowerPoint, text/code) without downloading raw multi-megabyte originals. Three key architectural questions had to be evaluated:
1. Should we introduce **Redis + workers** or use **AWS event-driven serverless primitives (S3 + SQS + Lambda)**?
2. Do **images** actually need generated thumbnails, or can we just render the original image directly?
3. Which file types should have thumbnails, and should eligibility be evaluated by **file extension**, **MIME type**, or **magic bytes**?

---

### Decision 1: `S3 -> SQS (+ DLQ) -> Go Processor` Instead of Redis

| Criterion | A. Redis + Worker (BullMQ/Asynq) | B. S3 Event -> Lambda Direct | C. S3 Event -> SQS (+ DLQ) -> Go Processor *(Chosen)* | D. On-Demand (CloudFront + Lambda@Edge) |
| --- | --- | --- | --- | --- |
| **Idle AWS cost** | High (~$15–$50/mo ElastiCache + compute) | **$0** | **$0** | **$0** |
| **Operational overhead** | High (Redis cluster, AOF/RDB persistence, workers) | Low | Low (fully managed AWS queues) | High (CloudFront Signed Cookies for private files) |
| **Burst handling (100+ uploads)** | Good | Weak (sudden concurrent Lambda spikes / throttling) | **Excellent** (SQS buffering + controlled concurrency) | Weak (latency on first folder open) |
| **Failure isolation** | Library-managed retries | Limited async retry visibility | **Excellent** (Visibility Timeout + **Dead-Letter Queue**) | Errors surface in user requests |
| **LocalStack parity** | Requires extra Redis container | Flaky in LocalStack Community (Docker-in-Docker) | **Excellent** (native `S3 -> SQS` in LocalStack + Go poller) | Not supported cleanly in LocalStack |

```mermaid
flowchart LR
  Browser["Browser (Direct S3 Upload)"] -->|"PUT users/..."| S3["Amazon S3 (prefix: users/)"]
  S3 -->|"ObjectCreated (prefix: users/)"| SQS["Amazon SQS Queue"]
  SQS -->|"After 3 failed receives"| DLQ["SQS Dead-Letter Queue"]
  SQS -->|"AWS: Lambda / Local: Go SQS Worker"| Worker["Go Thumbnail Processor"]
  Worker -->|"GET original + PUT thumbnails/..."| S3
  Worker -->|"Set thumbnailKey & thumbnailStatus=READY"| DDB["Amazon DynamoDB"]
```

- **No Redis**: Avoiding Redis eliminates fixed ElastiCache cost and operational complexity while staying 100% native to AWS.
- **Zero infinite recursion**: S3 notifications filter strictly on the `users/` prefix, while generated thumbnails are written under `thumbnails/<userSub>/<itemId>.jpg`. Writing a thumbnail can never re-trigger the pipeline.
- **Same Go engine in AWS and LocalStack**: The core package (`backend/internal/thumbnail`) runs as a background SQS long-polling worker inside the Go backend (ideal for LocalStack and ECS/App Runner) and can also be deployed as a standalone AWS Lambda binary (`provided.al2023`).

---

### Decision 2: Do Images Need Thumbnails, or Should We Render Originals Directly?

**Yes — images definitely need thumbnails.**

- Modern smartphone and DSLR photos are routinely **3–12 MB** (`4000×3000` px or larger). Rendering 30 original photos directly in Grid View forces the browser to download **150–300 MB** of raw bytes, decode ~360 megapixels into GPU/RAM (causing jank or mobile browser crashes), and incur unnecessary S3 egress charges.
- A resized `400×400` max JPEG thumbnail is typically **10–25 KB** (**100×–500× smaller**).
- **Optimization**: If an uploaded image is already tiny (`<= 64 KB` and `<= 400×400` px), it can be re-encoded/stored quickly with negligible cost; all larger images are downscaled cleanly using area-averaged/bilinear resampling while preserving aspect ratio.
- **Decompression-bomb protection**: Always inspect image dimensions with `image.DecodeConfig` *before* full pixel decoding and reject images exceeding `40 megapixels` or `10000×10000` px (or `> 25 MB` file size).

---

### Decision 3: Supported File Types (Allowlist) and MIME vs. Extension vs. Magic Bytes

#### Why NOT Generate Thumbnails for Every File Type?
Generating thumbnails for arbitrary binaries (`.exe`, `.dmg`, `.iso`, `.zip`, `.tar.gz`, encrypted blobs, huge videos) wastes compute, increases attack surface for parser vulnerabilities, and adds no visual value over clean file-type icons. Therefore, CloudDrive uses an **explicit allowlist**:

| Category | Supported Formats | Thumbnail Generation Strategy (Pure Go) |
| --- | --- | --- |
| **Images** | JPEG, PNG, GIF | Real aspect-preserving downscaled JPEG (max `400×400` px) |
| **Word Documents** | `.docx` | Inspects OOXML ZIP (`word/document.xml`), extracts opening paragraphs, renders a `400×300` miniature document page card |
| **PDF Documents** | `.pdf` | Validates `%PDF-` header, extracts title/page count/readable text snippets, renders a `400×300` miniature PDF page card |
| **Spreadsheets & Slides** | `.xlsx`, `.pptx` | Inspects OOXML ZIP (`xl/sharedStrings.xml`, `ppt/slides/slide1.xml`), extracts text snippets, renders a `400×300` miniature preview card |
| **Text / Markdown / Code** | `.txt`, `.md`, `.json`, `.csv`, `.yaml`, `.xml`, `.html`, `.css`, `.js`, `.ts`, `.go`, `.py`, `.sql`, `.log` | Validates non-binary UTF-8 content, renders a `400×300` miniature text/code page card |
| **Excluded Types** | Executables, archives (`.zip`/`.tar`), disk images, videos/audio, unknown binaries | Skipped immediately (`thumbnailStatus = NONE`); UI renders semantic icon |

> Note: Keeping a clean renderer abstraction allows upgrading PDF/Office rasterization later (e.g., containerized Lambda with `poppler`/`libreoffice` or `ffmpeg` for video frames) without changing the `S3 -> SQS (+ DLQ)` pipeline, DynamoDB schema, or API contract.

#### Evaluation: Extension vs. MIME Type vs. Magic Bytes
- **File extension alone (insufficient)**: Easily spoofed (`malware.exe` renamed to `photo.jpg`), inconsistent across aliases (`.jpg`/`.jpeg`, `.htm`/`.html`), and absent on extensionless files.
- **Client-supplied MIME (`Content-Type`) alone (insufficient)**: Browsers frequently report `application/octet-stream` or empty strings for `.docx`, `.xlsx`, `.md`, `.ts`, or `.csv` on Windows/Linux, and clients can spoof headers.
- **Chosen Strategy — 3-Layer Hybrid Detection**:
  1. **Fast Pre-Download Gate (Normalized MIME + Extension Allowlist)**: Before downloading from S3 (and on upload completion), check whether either the normalized MIME type or the extension is in the allowlist. Unsupported files (e.g., `.zip`, `.mp4`, `.exe`) are skipped immediately without incurring an S3 `GetObject` call.
  2. **Authoritative Magic-Byte & Container Sniffing (Post-Download)**: After downloading (capped at `25 MB` via `io.LimitReader`), inspect actual file bytes before parsing:
     - JPEG (`FF D8 FF`), PNG (`89 50 4E 47`), GIF (`GIF87a`/`GIF89a`)
     - PDF (`%PDF-`)
     - OOXML (`PK 03 04` ZIP header **plus** required internal entry: `word/document.xml` for Word, `xl/workbook.xml` for Excel, `ppt/presentation.xml` for PowerPoint — preventing generic `.zip` files from masquerading as Office docs)
     - Text/Code: valid UTF-8 with no NUL bytes (blocks binary files renamed to `.txt`)
  3. **Safe Failure**: If actual bytes do not match any allowed format (e.g., a spoofed extension), abort safely and mark `thumbnailStatus = FAILED` (or `NONE`) without crashing or retrying endlessly.

---

### Serving & Lifecycle
- **No N+1 requests**: `GET /api/items` embeds a short-lived (15 min) presigned `thumbnailUrl` directly on items where `thumbnailStatus == READY`, so Grid View renders all thumbnails in parallel immediately.
- **Idempotency**: SQS delivers *at-least-once*. The processor skips work if `thumbnailStatus == READY` already exists for the item.
- **Cleanup**: `DeleteItemPermanently` and `EmptyTrash` also delete `thumbnailKey` from S3 so no orphaned thumbnails remain.

---

## ADR-005: Multi-Instance Security State Persistence in DynamoDB with TTL

- **Status**: Accepted and Implemented
- **Date**: 2026-12-20

### Context
Initially, OAuth step-up password setup tokens (`PasswordSetupStore`) and authentication rate limits (`RateLimiter`) lived in Go process memory. Under horizontal scaling (multiple ECS/App Runner replicas behind a load balancer), an OAuth callback hitting Instance A followed by `POST /auth/password/setup` hitting Instance B would fail, and rate limits would be split per replica.

### Decision
Reuse the existing `cloud-drive-items` DynamoDB table with **`timeToLiveAttribute: "ttl"`** enabled in CDK and LocalStack (avoiding Redis/ElastiCache):

1. **Step-up password setup tokens (`PWSETUP#<sha256(token)>`, `SK = META`)**:
   - Raw tokens are hashed with SHA-256 before storage so read access to DynamoDB cannot hijack an active token.
   - `Consume` executes an atomic conditional `DeleteItem` (`ReturnValues: "ALL_OLD"`, asserting `attribute_exists(PK) AND expiresAt >= :now AND #sub = :sub AND email = :email`), guaranteeing strict single-use semantics even under concurrent requests across multiple replicas.
   - Because DynamoDB TTL background deletion is asynchronous/eventual, `ttl` is used strictly for garbage collection — exact 5-minute expiry is enforced atomically in the `ConditionExpression` (`expiresAt >= :now`), verified under concurrent expiration tests before TTL cleanup occurs.
2. **Distributed fixed-window rate limiter (`RATELIMIT#<action>:<ip>`, `SK = W#<windowBucket>`)**:
   - `Allow` executes an atomic conditional `UpdateItem` (`ADD #count :one` conditioned on `attribute_not_exists(#count) OR #count < :limit`) with `ttl` set to window end + 60 seconds.
   - If DynamoDB is transiently unreachable, the limiter logs a warning and falls back to a local in-memory limiter so auth endpoints remain fail-safe.

### Consequences
- Backend replicas become completely stateless while preserving strict single-use step-up security and consistent rate limiting, with zero extra infrastructure or idle cost.

---

## ADR-006: Production ECS Fargate IAM Roles, SSR Proxy Refresh, and Role/Password Sharing

- **Status**: Accepted and Implemented
- **Date**: 2026-12-20

### Decisions
1. **Native AWS IAM Task Role Credentials (Zero Static Keys in Production)**:
   - Added `awsclient.DefaultCredentialsProvider` supporting static credentials (LocalStack/dev), ECS Fargate / App Runner container credentials (`AWS_CONTAINER_CREDENTIALS_RELATIVE_URI` / `FULL_URI`), and EC2 IMDSv2 with thread-safe caching and automatic refresh 5 minutes before expiration.
   - Added optional `ApplicationLoadBalancedFargateService` deployments for both the Go backend and Next.js (`output: "standalone"`) frontend in CDK with ACM HTTPS (`redirectHTTP: true`, `COOKIE_SECURE=true`), Route53 domain wiring, least-privilege IAM Task Role grants (S3, DynamoDB, SQS, Cognito), and CloudWatch Alarms (Thumbnail DLQ depth, PreSignUp Lambda errors, DynamoDB throttles, ALB 5xx).
2. **SSR Session Auto-Refresh (`frontend/web/proxy.ts`)**:
   - Next.js 16 `proxy.ts` runs before protected routes (`/drive/*`, `/set-password/*`), checks `cd_id_token` expiry locally, calls `/auth/refresh` server-to-server when `cd_refresh_token` is present, and forwards rotated `HttpOnly` cookies both to Server Components (preventing 1-hour reload logouts) and back to the browser.
3. **Password-Protected Public Shares & Email Collaborators**:
   - Public share links support optional password protection hashed with **PBKDF2-HMAC-SHA256** (120,000 iterations, random 16-byte salt, constant-time verification) and verified via `POST` JSON body so passwords never appear in URLs or access logs.
   - Collaborator grants (`PK = GRANT#<ownerSub>#<itemId>`, `SK = EMAIL#<recipient>`, `GSI1PK = SHARED_WITH#<recipient>`) enforce `viewer` (preview/download) vs `editor` (preview/download/rename) roles and require `email_verified=true` before exposing shared items.

---

## ADR-007: Production Alert Routing (CloudWatch -> SNS) and Automated HTTPS/Deployment Guardrails

- **Status**: Accepted and Implemented
- **Date**: 2026-12-20

### Context
CloudWatch Alarms alone do not notify operators unless attached to an action target. In addition, deploying to production AWS requires safe defaults for TLS/HTTPS, Cognito callback URLs, S3 CORS origins, and stateful data retention.

### Decisions
1. **TLS-Enforced SNS Alert Topic (`cloud-drive-alerts`)**:
   - Every CloudWatch Alarm (`ThumbnailDLQDepthAlarm`, `PreSignUpLambdaErrorsAlarm`, `DynamoDBThrottleAlarm`, and `BackendAlb5xxAlarm`) publishes both `ALARM` and `OK` transitions to a dedicated `sns.Topic` with `enforceSSL: true`.
   - Operators can subscribe email addresses (`ALARM_NOTIFICATION_EMAILS`, CSV) and/or an HTTPS webhook (`ALARM_WEBHOOK_URL`, e.g., Slack/PagerDuty/AWS Chatbot) directly via CDK, or bind AWS Chatbot to the exported `AlertsTopicArn` output.
2. **Automated DNS-Validated ACM Certificates & HTTPS Origin Wiring**:
   - When `HOSTED_ZONE_ID` + `HOSTED_ZONE_NAME` + (`API_DOMAIN_NAME` / `FRONTEND_DOMAIN_NAME`) are configured without an explicit `ACM_CERTIFICATE_ARN`, CDK automatically provisions a DNS-validated ACM certificate covering both domains.
   - Cognito `CallbackURLs`/`LogoutURLs` and S3 CORS `AllowedOrigins` automatically include the derived `https://` custom domains so production deployments never fail due to stale `localhost` defaults.
3. **Production Data Retention (`RETAIN_DATA=true`) & Preflight Script**:
   - Setting `RETAIN_DATA=true` switches Cognito UserPool, S3 `filesBucket` (`autoDeleteObjects: false`), and DynamoDB `itemsTable` (plus DynamoDB Point-in-Time Recovery) from `DESTROY` to `RETAIN`.
   - Added `pnpm cdk:preflight` (`scripts/cdk-preflight.mjs`) to verify AWS CLI credentials, `CDKToolkit` bootstrap status, domain/ACM consistency, Google OAuth settings, and SNS alert subscribers before running `pnpm cdk:deploy`.

---

## ADR-008: Folder Sharing Inheritance, S3 File Versioning, and CI Playwright E2E

- **Status**: Accepted and Implemented
- **Date**: 2026-12-20

### Decisions
1. **Folder Collaborator Sharing with Inherited Subtree Access**:
   - Collaborator grants (`viewer` / `editor`) now support both `FILE` and `FOLDER` items without duplicating grant rows per child object.
   - `resolveSharedAccess` walks the active parent chain (up to 64 levels with cycle detection) from any target item to `root`, picking the highest granted role (`editor` > `viewer`) and immediately revoking subtree access if any ancestor folder is trashed.
   - `GET /api/shared/{ownerSub}/{folderId}/items` returns children and **scoped breadcrumbs** rooted at the shared folder so ancestor folder names outside the shared subtree are never exposed.
2. **Native S3 Versioning & Non-Destructive Restore**:
   - Enabled `versioned: true` on `CloudDriveFilesBucket` (with a 90-day noncurrent version lifecycle rule retaining up to 10 revisions) and in LocalStack provisioning (`put-bucket-versioning`).
   - Added pure-Go SigV4 S3 versioning operations (`ListObjectVersions`, `PresignGetObjectVersion`, `CopyObjectVersion`, `DeleteAllObjectVersions`) and `/api/files/{id}/versions*` routes.
   - Uploading a new version writes directly to the same `S3Key` (adjusting user quota by the byte delta); restoring an older version uses `CopyObjectVersion` to create a new latest version non-destructively while preserving full revision history. Permanent delete / empty trash purges every S3 version and delete marker via `DeleteAllObjectVersions`.
3. **Full-Stack E2E in CI (`e2e-localstack`)**:
   - GitHub Actions runs a dedicated `e2e-localstack` job using `localstack/localstack:3.8` (`s3,dynamodb,sqs`), executing both the 11-suite live AWS API/S3/DynamoDB/SQS suite (`pnpm test:e2e:local`) and a real Chromium Playwright browser E2E suite (`pnpm test:e2e:browser`) covering registration, SSR session reload, folder creation, direct S3 upload, version upload/restore, folder sharing, password-protected public links, and logout.

---

## ADR-009: Asynchronous Share Notification Emails (`SQS + DLQ` with In-Memory Fallback & `wneessen/go-mail`)

- **Status**: Accepted and Implemented
- **Date**: 2026-12-21

### Context
When an owner shares a file or folder with a collaborator by email and opts in to notify them (`notify: true`), CloudDrive sends an invitation email containing the item name, access role, optional personal note, and a direct deep link (`/drive?view=shared&owner=...&folder=...` or `&item=...`).

Two architectural questions had to be evaluated:
1. **Email library**: Should SMTP delivery stay on Go's bare `net/smtp` stdlib or adopt a dedicated Nodemailer-style Go library (`github.com/wneessen/go-mail`)?
2. **Asynchronous dispatch**: Sending an email over SMTP or SES typically takes **500 ms – 4 s** and can suffer transient network or provider failures. Blocking `POST /api/items/{id}/collaborators` degrades UX and couples authorization writes to external mail latency. Which asynchronous mechanism best fits CloudDrive?

---

### Decision 1: Use `github.com/wneessen/go-mail` for SMTP (Alongside Pure-Go SES v2)
- While CloudDrive keeps AWS service calls on pure-Go SigV4 (ADR-003), SMTP + MIME + TLS negotiation has numerous real-world quirks (implicit TLS on port `465`, `STARTTLS` on port `587`, plain local servers like Mailpit on `1025`, UTF-8 header encoding, and `multipart/alternative` boundaries) that `net/smtp` handles poorly.
- **`github.com/wneessen/go-mail`** is the modern, actively maintained Go equivalent of Node.js `nodemailer`:
  - Native support for `STARTTLS` (`587`), implicit SSL/TLS (`465`), and configurable TLS policy (`SMTP_TLS_POLICY=auto|mandatory|opportunistic|none`).
  - Safe MIME `multipart/alternative` (`text/plain` + `text/html`), `Reply-To`, context-aware timeouts, and zero manual MIME boundary assembly.
- **Provider priority**:
  1. **Amazon SES v2** (if `SES_FROM_EMAIL` is set) — zero SMTP credentials needed on ECS Fargate thanks to the native IAM Task Role (`ses:SendEmail` scoped to `ses:FromAddress`).
  2. **SMTP via `wneessen/go-mail`** (if `SMTP_HOST` is set) — plug-and-play with Gmail App Passwords, Resend, Brevo, Postmark, or local Mailpit.
  3. **Structured dev log fallback** (when neither is configured) — logs the invitation and deep link cleanly without failing local development.

---

### Decision 2: Dedicated Amazon SQS Queue (+ DLQ) with Bounded In-Memory Worker Pool Fallback

| Criterion | A. Fire-and-forget `go func()` | B. Bounded In-Memory Worker Pool | C. Amazon SQS (+ DLQ) with In-Memory Fallback *(Chosen)* | D. Redis / Asynq / Outbox |
| --- | --- | --- | --- | --- |
| **API latency** | `< 20 ms` | `< 20 ms` | **`< 30 ms`** (`SQS.SendMessage` or instant local enqueue) | `< 20 ms` |
| **Crash / deploy durability** | None (lost on restart/OOM) | Partial (graceful drain only; lost on `SIGKILL`) | **Full** (SQS persists jobs across ECS rolling deploys & crashes) | Full |
| **Retry & failure visibility** | None | In-process only | **Excellent** (Visibility Timeout + **DLQ** + CloudWatch -> SNS alarm) | High (extra infra) |
| **Idle AWS cost** | `$0` | `$0` | **`$0`** (SQS free tier covers 1M requests/month) | ~$15–$50/mo ElastiCache |
| **Local dev / test ergonomics** | Simple | Simple | **Excellent** (SQS in LocalStack; automatic in-memory worker pool when `SQS_EMAIL_QUEUE_URL` is unset) | Requires Redis |
| **Codebase consistency** | Poor | Fair | **100% aligned with ADR-004** (reuses `awsclient.SQSClient`, CDK SQS+DLQ+Alarm pattern) | Breaks no-Redis design |

```mermaid
flowchart LR
  Owner["Owner clicks Share & send email"] -->|"POST /api/items/:id/collaborators"| API["Go API"]
  API -->|"1. Persist grant"| DDB["Amazon DynamoDB"]
  API -->|"2. Enqueue ShareEmail JSON"| Queue["SQS Email Queue (or In-Memory Pool)"]
  API -->|"3. 201 Created (status: queued)"| Owner
  Queue -->|"Long-poll worker"| Worker["Go Email Worker"]
  Worker -->|"SES v2 or go-mail SMTP"| Provider["Amazon SES / SMTP"]
  Queue -->|"After 3 failed receives"| DLQ["SQS Email DLQ -> CloudWatch Alarm -> SNS"]
```

### Key Implementation Rules
1. **Grant first, notify async**: The collaborator permission is always written to DynamoDB before enqueueing the email. If enqueueing fails, the grant still succeeds (`201 Created`) and `notification.status = "failed"` is returned honestly to the UI.
2. **Opt-in by default**: `notify` defaults to `false` so emails are only queued when the owner explicitly opts in.
3. **Graceful shutdown & backpressure**: When running in in-memory fallback mode (no `SQS_EMAIL_QUEUE_URL`), the dispatcher uses a bounded buffered channel (preventing unbounded goroutine growth), retries transient delivery failures up to 3 times with short exponential backoff, and drains pending jobs during `server.Shutdown`.
4. **Observability**: The SQS email queue (`cloud-drive-emails`) pairs with a Dead-Letter Queue (`cloud-drive-emails-dlq`, `maxReceiveCount: 3`) and a CloudWatch alarm (`EmailDLQDepthAlarm`) routed to `cloud-drive-alerts` (SNS).

### Consequences
- `POST /api/items/{id}/collaborators` responds immediately regardless of SMTP/SES latency.
- Production AWS deployments get durable retries, DLQ isolation, and CloudWatch alerting at `$0` idle cost while preserving seamless local development via LocalStack SQS or the automatic in-memory fallback.

---

## ADR-010: Isolated Thumbnail Lambda, Cost-Tiered Compute Profiles, and Secrets Manager OAuth

- **Status**: Accepted and Implemented
- **Date**: 2026-12-30

### Context
A review of the initial production stack surfaced three operational and cost improvements:
1. **API vs. Thumbnail Resource Contention**: Running the SQS thumbnail worker in goroutines inside the same `256 CPU / 512 MiB` HTTP API container meant bursts of large images (`<= 25 MB`) competed directly with API request latency and memory headroom.
2. **Fixed Idle Compute Cost**: Activating `deployBackend=true` always provisioned 1 NAT Gateway, up to 2 ALBs, and 2 tasks per service (~$90–$100/month fixed idle cost), even for staging or public portfolio demos.
3. **Plaintext OAuth Secret in Synthesized Templates**: Passing `GOOGLE_CLIENT_SECRET` via `cdk.SecretValue.unsafePlainText(...)` embedded the secret directly into CloudFormation templates (`cdk.out`) instead of resolving it dynamically from AWS Secrets Manager.

### Decisions
1. **Isolated ARM64 Go Thumbnail Worker (`backend/cmd/thumbnail-worker` + AWS Lambda `provided.al2023`)**:
   - Added a dedicated pure-Go worker binary (`backend/cmd/thumbnail-worker`) that runs automatically as an AWS Lambda custom runtime (`provided.al2023`, ARM64, `1024 MiB`, `60s` timeout) when `AWS_LAMBDA_RUNTIME_API` is set, or as a standalone SQS long-polling process otherwise.
   - Wired to `CloudDriveThumbnailQueue` via `SqsEventSource` with `reportBatchItemFailures: true` (Partial Batch Response) and `maxConcurrency: 5`, plus a `ThumbnailLambdaErrorsAlarm` routed to SNS.
   - Added `ENABLE_EMBEDDED_THUMBNAIL_WORKER` to `cmd/server` (default `true` for LocalStack dev; automatically set to `false` in AWS CDK when the dedicated Thumbnail Lambda is active, removing thumbnail queue permissions from the API IAM role).
2. **Cost-Tiered Compute Profiles (`BACKEND_COMPUTE` & `DEPLOYMENT_PROFILE`)**:
   - **`BACKEND_COMPUTE=lambda`**: Deploys `backend/cmd/server` on ARM64 AWS Lambda (`provided.al2023`) behind an HTTPS Lambda Function URL via a pure-Go Function URL v2 adapter (`backend/internal/lambdahttp`) — zero VPC, zero NAT Gateway, zero ALB, and **`$0/month` idle cost** when paired with Next.js on Vercel or Cloudflare Pages (avoiding AWS App Runner, which entered maintenance mode in March 2026).
   - **`BACKEND_COMPUTE=fargate` + `DEPLOYMENT_PROFILE=budget` (default)**: Places Fargate tasks in public subnets (`natGateways: 0`, `assignPublicIp: true`), scales to `1` task per service, and shares **one ALB** between backend and frontend (host-based routing for custom domains or `/api/*`, `/auth/*`, `/health` vs `/*` path routing on a single DNS name), eliminating NAT Gateway and second-ALB fixed charges.
   - **`BACKEND_COMPUTE=fargate` + `DEPLOYMENT_PROFILE=ha`**: Preserves the multi-AZ private-subnet + NAT Gateway + dedicated ALB + 2-task topology for high-availability production.
3. **AWS Secrets Manager for Google OAuth2 (`GOOGLE_CLIENT_SECRET_NAME`)**:
   - Replaced plaintext secret usage with `cdk.SecretValue.secretsManager(name, jsonField ? { jsonField } : undefined)` so CloudFormation resolves `{{resolve:secretsmanager:...}}` dynamically at deploy time.
   - Added a hard synthesis and preflight guardrail rejecting plaintext `GOOGLE_CLIENT_SECRET` whenever `RETAIN_DATA=true`.

### Consequences
- Image/document thumbnail spikes no longer impact API tail latency or memory stability, while remaining `$0` at idle.
- Public demos can run end-to-end on AWS for `$0/month` idle (`BACKEND_COMPUTE=lambda` + Vercel/Cloudflare Pages) or low fixed cost (`DEPLOYMENT_PROFILE=budget`), while HA production remains one flag away (`DEPLOYMENT_PROFILE=ha`).
- Google OAuth client secrets never appear in synthesized CloudFormation artifacts in production.
