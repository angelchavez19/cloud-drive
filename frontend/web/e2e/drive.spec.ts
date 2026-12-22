import crypto from "node:crypto";
import { expect, test } from "@playwright/test";

test.describe("CloudDrive browser E2E against LocalStack", () => {
  test("register, create folder, upload file, manage versions, share folder & password link, sign out", async ({
    browser,
    page,
  }) => {
    const runId = crypto.randomBytes(4).toString("hex");
    const email = `e2e-${runId}@example.com`;
    const password = "CloudDrive#2026!";

    // 1. Register a new account via the Sign Up tab
    await page.goto("/");
    await page.getByRole("tab", { name: "Create account" }).click();
    await page.locator("#signup-name").fill("Playwright User");
    await page.locator("#signup-email").fill(email);
    await page.locator("#signup-password").fill(password);
    await page.locator("#signup-confirm-password").fill(password);
    await page.getByRole("button", { name: "Create account" }).click();

    await expect(page).toHaveURL(/\/drive/);
    await expect(page.getByText("My Drive").first()).toBeVisible();

    // Reload to verify SSR proxy.ts preserves the authenticated session
    await page.reload();
    await expect(page).toHaveURL(/\/drive/);
    await expect(page.getByText("My Drive").first()).toBeVisible();

    // Switch to Grid view, reload, and verify preference persists via cookie/localStorage
    await page.getByRole("button", { name: "Grid view" }).click();
    await page.reload();
    await expect(page).toHaveURL(/\/drive/);
    const savedLayout = await page.evaluate(() =>
      window.localStorage.getItem("cd_pref_layout"),
    );
    expect(savedLayout).toBe("grid");
    await page.getByRole("button", { name: "List view" }).click();

    // 2. Create a folder
    await page.getByRole("button", { name: "New", exact: true }).click();
    await page.getByRole("menuitem", { name: "New folder" }).click();
    await page.locator("#new-folder-name").fill("Team Folder");
    await page.getByRole("button", { name: "Create" }).click();
    await expect(
      page.getByRole("button", { name: "Team Folder", exact: true }),
    ).toBeVisible();

    // 3. Upload a file directly to LocalStack S3 via presigned PUT
    const fileInput = page.locator('input[type="file"]').first();
    await fileInput.setInputFiles({
      name: "notes-v1.txt",
      mimeType: "text/plain",
      buffer: Buffer.from(`Hello CloudDrive v1 (${runId})`),
    });
    await expect(
      page.getByRole("button", { name: "notes-v1.txt", exact: true }),
    ).toBeVisible();

    // 3b. Drag notes-v1.txt into Team Folder, navigate inside, then drag onto My Drive breadcrumb to move back
    await page
      .locator("tr", { hasText: "notes-v1.txt" })
      .dragTo(page.locator("tr", { hasText: "Team Folder" }));
    await expect(
      page.getByText(/Moved "notes-v1.txt" to "Team Folder"/),
    ).toBeVisible();
    await expect(
      page.getByRole("button", { name: "notes-v1.txt", exact: true }),
    ).not.toBeVisible();

    await page
      .getByRole("button", { name: "Team Folder", exact: true })
      .click();
    await expect(
      page.getByRole("button", { name: "notes-v1.txt", exact: true }),
    ).toBeVisible();

    await page
      .locator("tr", { hasText: "notes-v1.txt" })
      .dragTo(
        page.getByLabel("Breadcrumb").getByRole("button", { name: "My Drive" }),
      );
    await expect(
      page.getByText(/Moved "notes-v1.txt" to "My Drive"/),
    ).toBeVisible();
    await page
      .getByLabel("Breadcrumb")
      .getByRole("button", { name: "My Drive" })
      .click();
    await expect(
      page.getByRole("button", { name: "notes-v1.txt", exact: true }),
    ).toBeVisible();

    // 3c. Verify right-click context menus on both an item row and the explorer container
    await page
      .locator("tr", { hasText: "notes-v1.txt" })
      .click({ button: "right" });
    await expect(
      page.getByRole("menuitem", { name: "Move to..." }),
    ).toBeVisible();
    await expect(page.getByRole("menuitem", { name: "Rename" })).toBeVisible();
    await page.getByRole("menuitem", { name: "Move to..." }).click();
    await expect(
      page.getByRole("dialog").locator('button[data-depth="1"]', {
        hasText: "Team Folder",
      }),
    ).toBeVisible();
    await page.keyboard.press("Escape");

    const explorerArea = page.getByTestId("drive-explorer-area");
    const explorerBox = await explorerArea.boundingBox();
    expect(explorerBox).not.toBeNull();
    await explorerArea.click({
      button: "right",
      position: {
        x: 40,
        y: Math.max(40, Math.floor((explorerBox?.height ?? 300) - 40)),
      },
    });
    await expect(
      page.getByRole("menuitem", { name: "New folder" }),
    ).toBeVisible();
    await expect(
      page.getByRole("menuitem", { name: "Upload files" }),
    ).toBeVisible();
    await page.keyboard.press("Escape");

    // 3d. Selecting via Gmail-style selector + clicking empty space deselects
    await page.getByRole("button", { name: "Selection options" }).click();
    await page.getByRole("menuitem", { name: /^All/ }).click();
    await expect(page.getByText("2 selected")).toBeVisible();
    await page.getByRole("button", { name: "Selection options" }).click();
    await page.getByRole("menuitem", { name: /^Folders/ }).click();
    await expect(page.getByText("1 selected")).toBeVisible();
    await page
      .getByRole("checkbox", { name: "Deselect all", exact: true })
      .click();
    await expect(page.getByText("1 selected")).not.toBeVisible();

    await page.getByRole("checkbox", { name: "Select notes-v1.txt" }).click();
    await expect(page.getByText("1 selected")).toBeVisible();
    await explorerArea.click({
      position: {
        x: 40,
        y: Math.max(40, Math.floor((explorerBox?.height ?? 300) - 40)),
      },
    });
    await expect(page.getByText("1 selected")).not.toBeVisible();

    // 4. Open Version History, upload v2, and restore v1
    await page
      .getByRole("button", { name: "Actions for notes-v1.txt" })
      .click();
    await page.getByRole("menuitem", { name: "Version history" }).click();
    await expect(page.getByText("Version 1")).toBeVisible();

    const versionDialog = page.getByRole("dialog");
    await versionDialog.locator('input[type="file"]').setInputFiles({
      name: "notes-v2.txt",
      mimeType: "text/plain",
      buffer: Buffer.from(`Hello CloudDrive v2 updated content (${runId})`),
    });
    await expect(versionDialog.getByText("Version 2")).toBeVisible();

    await versionDialog
      .getByRole("button", { name: "Restore version 1" })
      .click();
    await expect(versionDialog.getByText("Version 3")).toBeVisible();
    await page.keyboard.press("Escape");

    // 5. Share the entire folder with a collaborator by email (with opt-in email notification)
    await page.getByRole("button", { name: "Actions for Team Folder" }).click();
    await page.getByRole("menuitem", { name: "Share" }).click();
    const folderShareDialog = page.getByRole("dialog");
    await folderShareDialog
      .getByPlaceholder("colleague@example.com")
      .fill("teammate@example.com");
    await folderShareDialog.getByLabel("Collaborator role").click();
    await page.getByRole("option", { name: "Editor" }).click();
    await folderShareDialog
      .getByRole("checkbox", { name: /Notify recipient by email/i })
      .click();
    await folderShareDialog
      .locator("#share-notify-message")
      .fill("Check out our shared docs");
    await folderShareDialog
      .getByRole("button", { name: "Share & send email" })
      .click();
    await expect(
      folderShareDialog.getByText("teammate@example.com", { exact: true }),
    ).toBeVisible();
    await expect(
      folderShareDialog.getByText(/Shared with teammate@example\.com/),
    ).toBeVisible();
    await page.keyboard.press("Escape");

    // 6. Create a password-protected public share link and unlock it in an anonymous context
    await page
      .getByRole("button", { name: "Actions for notes-v1.txt" })
      .click();
    await page.getByRole("menuitem", { name: "Share" }).click();
    const fileShareDialog = page.getByRole("dialog");
    await fileShareDialog.getByRole("tab", { name: /Public link/ }).click();
    await fileShareDialog
      .locator("#share-link-password")
      .fill("Playwright#2026");
    await fileShareDialog.getByRole("button", { name: "Create link" }).click();

    const shareUrlEl = fileShareDialog.locator("p.font-mono").first();
    await expect(shareUrlEl).toBeVisible();
    const shareUrl = (await shareUrlEl.textContent())?.trim() || "";
    expect(shareUrl).toContain("/share/");
    await page.keyboard.press("Escape");

    const anonContext = await browser.newContext();
    const anonPage = await anonContext.newPage();
    await anonPage.goto(shareUrl);
    await expect(anonPage.getByText("password-protected")).toBeVisible();

    // Wrong password rejected and clears password input
    await anonPage.locator("#unlock-share-password").fill("WrongPass");
    await anonPage.getByRole("button", { name: "Unlock file" }).click();
    await expect(anonPage.getByText(/incorrect|invalid/i)).toBeVisible();
    await expect(anonPage.locator("#unlock-share-password")).toHaveValue("");

    // Correct password unlocks text preview (showing restored v1 content!)
    await anonPage.locator("#unlock-share-password").fill("Playwright#2026");
    await anonPage.getByRole("button", { name: "Unlock file" }).click();
    await expect(
      anonPage.getByText(`Hello CloudDrive v1 (${runId})`),
    ).toBeVisible();
    await anonContext.close();

    // 7. Sign out cleanly
    await page.locator("header").getByRole("button").last().click();
    await page.getByRole("button", { name: "Sign out" }).click();
    await expect(page).toHaveURL(/\/$/);
  });

  test("enroll TOTP MFA with QR code, sign in via 6-digit MFA challenge, and disable MFA", async ({
    page,
  }) => {
    const runId = crypto.randomBytes(4).toString("hex");
    const email = `mfa-e2e-${runId}@example.com`;
    const password = "CloudDrive#2026!";

    // Register & land on /drive
    await page.goto("/");
    await page.getByRole("tab", { name: "Create account" }).click();
    await page.locator("#signup-email").fill(email);
    await page.locator("#signup-password").fill(password);
    await page.locator("#signup-confirm-password").fill(password);
    await page.getByRole("button", { name: "Create account" }).click();
    await expect(page).toHaveURL(/\/drive/);

    // Open Account security page (/security) -> Enable authenticator app
    await page.locator("header").getByRole("button").last().click();
    await page.getByRole("menuitem", { name: "Account security" }).click();
    await expect(page).toHaveURL(/\/security/);
    await page
      .getByRole("button", { name: "Enable authenticator app" })
      .click();

    await expect(page.getByAltText("Authenticator QR code")).toBeVisible();
    const secret =
      (await page.getByTestId("mfa-secret-code").textContent())?.trim() || "";
    expect(secret.length).toBeGreaterThanOrEqual(16);

    // Compute live RFC 6238 6-digit TOTP code and activate MFA
    await page.locator("#mfa-setup-code").fill(generateTotp(secret));
    await page.getByRole("button", { name: "Verify & enable" }).click();
    await expect(page.getByText("MFA Enabled")).toBeVisible();

    // Sign out from /security header
    await page.getByRole("button", { name: "Sign out" }).click();
    await expect(page).toHaveURL(/\/$/);

    // Sign back in -> must show Two-factor verification screen
    await page.waitForLoadState("networkidle");
    await page.locator("#login-email:visible").fill(email);
    await page.locator("#login-password:visible").fill(password);
    await page.getByRole("button", { name: "Sign in" }).first().click();
    await expect(page.getByText("Two-factor verification")).toBeVisible();

    // Reject wrong 6-digit code
    const validCode = generateTotp(secret);
    const wrongCode = validCode === "000000" ? "111111" : "000000";
    await page.locator("#login-mfa-code").fill(wrongCode);
    await page.getByRole("button", { name: "Verify & sign in" }).click();
    await expect(page.getByText(/invalid/i)).toBeVisible();

    // Accept valid 6-digit code -> redirect to /drive
    await page.locator("#login-mfa-code").fill(generateTotp(secret));
    await page.getByRole("button", { name: "Verify & sign in" }).click();
    await expect(page).toHaveURL(/\/drive/);

    // Disable MFA from /security page and return to Drive
    await page.locator("header").getByRole("button").last().click();
    await page.getByRole("menuitem", { name: "Account security" }).click();
    await expect(page).toHaveURL(/\/security/);
    await page
      .getByRole("button", { name: "Disable two-factor authentication" })
      .click();
    await page.locator("#mfa-disable-password").fill(password);
    await page.getByRole("button", { name: "Disable MFA" }).click();
    await expect(
      page.getByText(/two-factor authentication has been disabled/i),
    ).toBeVisible();

    await page.getByRole("link", { name: "Back to Drive" }).click();
    await expect(page).toHaveURL(/\/drive/);
  });

  test("collaborator browses shared folder with scoped breadcrumbs in Shared with me", async ({
    browser,
  }) => {
    const runId = crypto.randomBytes(4).toString("hex");
    const ownerEmail = `owner-${runId}@example.com`;
    const collabEmail = `collab-${runId}@example.com`;
    const password = "CloudDrive#2026!";

    // Owner creates folder, uploads file inside it, and shares folder with collaborator
    const ownerCtx = await browser.newContext();
    const ownerPage = await ownerCtx.newPage();
    await ownerPage.goto("/");
    await ownerPage.getByRole("tab", { name: "Create account" }).click();
    await ownerPage.locator("#signup-email").fill(ownerEmail);
    await ownerPage.locator("#signup-password").fill(password);
    await ownerPage.locator("#signup-confirm-password").fill(password);
    await ownerPage.getByRole("button", { name: "Create account" }).click();
    await expect(ownerPage).toHaveURL(/\/drive/);

    await ownerPage.getByRole("button", { name: "New", exact: true }).click();
    await ownerPage.getByRole("menuitem", { name: "New folder" }).click();
    await ownerPage.locator("#new-folder-name").fill("Shared Project");
    await ownerPage.getByRole("button", { name: "Create" }).click();
    await expect(
      ownerPage.getByRole("button", { name: "Shared Project", exact: true }),
    ).toBeVisible();

    // Navigate into Shared Project and upload a file
    await ownerPage
      .getByRole("button", { name: "Shared Project", exact: true })
      .click();
    await ownerPage
      .locator('input[type="file"]')
      .first()
      .setInputFiles({
        name: "brief.txt",
        mimeType: "text/plain",
        buffer: Buffer.from("Shared folder brief"),
      });
    await expect(
      ownerPage.getByRole("button", { name: "brief.txt", exact: true }),
    ).toBeVisible();

    // Return to My Drive and share Shared Project with collabEmail as editor
    await ownerPage.getByRole("button", { name: "My Drive" }).first().click();
    await ownerPage
      .getByRole("button", { name: "Actions for Shared Project" })
      .click();
    await ownerPage.getByRole("menuitem", { name: "Share" }).click();
    const shareDialog = ownerPage.getByRole("dialog");
    await shareDialog
      .getByPlaceholder("colleague@example.com")
      .fill(collabEmail);
    await shareDialog.getByLabel("Collaborator role").click();
    await ownerPage.getByRole("option", { name: "Editor" }).click();
    await shareDialog.getByRole("button", { name: "Share with user" }).click();
    await expect(
      shareDialog.getByText(collabEmail, { exact: true }),
    ).toBeVisible();
    await ownerCtx.close();

    // Collaborator registers, opens Shared with me, opens Shared Project, and sees brief.txt
    const collabCtx = await browser.newContext();
    const collabPage = await collabCtx.newPage();
    await collabPage.goto("/");
    await collabPage.getByRole("tab", { name: "Create account" }).click();
    await collabPage.locator("#signup-email").fill(collabEmail);
    await collabPage.locator("#signup-password").fill(password);
    await collabPage.locator("#signup-confirm-password").fill(password);
    await collabPage.getByRole("button", { name: "Create account" }).click();
    await expect(collabPage).toHaveURL(/\/drive/);

    await collabPage.getByRole("button", { name: "Shared with me" }).click();
    await expect(
      collabPage.getByRole("button", { name: "Shared Project", exact: true }),
    ).toBeVisible();

    await collabPage
      .getByRole("button", { name: "Shared Project", exact: true })
      .click();
    await expect(
      collabPage.getByRole("button", { name: "brief.txt", exact: true }),
    ).toBeVisible();
    await collabCtx.close();
  });
});

function generateTotp(base32Secret: string): string {
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  const clean = base32Secret.toUpperCase().replace(/[^A-Z2-7]/g, "");
  let bits = 0;
  let value = 0;
  const bytes: number[] = [];
  for (const ch of clean) {
    const idx = alphabet.indexOf(ch);
    if (idx < 0) continue;
    value = (value << 5) | idx;
    bits += 5;
    if (bits >= 8) {
      bytes.push((value >>> (bits - 8)) & 0xff);
      bits -= 8;
    }
  }
  const key = Buffer.from(bytes);
  const counter = Math.floor(Date.now() / 1000 / 30);
  const msg = Buffer.alloc(8);
  msg.writeBigUInt64BE(BigInt(counter), 0);
  const hmac = crypto.createHmac("sha1", key).update(msg).digest();
  const offset = hmac[hmac.length - 1] & 0x0f;
  const binary =
    ((hmac[offset] & 0x7f) << 24) |
    ((hmac[offset + 1] & 0xff) << 16) |
    ((hmac[offset + 2] & 0xff) << 8) |
    (hmac[offset + 3] & 0xff);
  return String(binary % 1_000_000).padStart(6, "0");
}
