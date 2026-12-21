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

    // 5. Share the entire folder with a collaborator by email
    await page.getByRole("button", { name: "Actions for Team Folder" }).click();
    await page.getByRole("menuitem", { name: "Share" }).click();
    const folderShareDialog = page.getByRole("dialog");
    await folderShareDialog
      .getByPlaceholder("colleague@example.com")
      .fill("teammate@example.com");
    await folderShareDialog
      .getByLabel("Collaborator role")
      .selectOption("editor");
    await folderShareDialog
      .getByRole("button", { name: "Share with user" })
      .click();
    await expect(
      folderShareDialog.getByText("teammate@example.com"),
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

    // Wrong password rejected
    await anonPage.locator("#unlock-share-password").fill("WrongPass");
    await anonPage.getByRole("button", { name: "Unlock file" }).click();
    await expect(anonPage.getByText(/incorrect|invalid/i)).toBeVisible();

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
});
