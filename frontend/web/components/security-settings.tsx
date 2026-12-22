"use client";

import {
  ArrowLeft,
  Check,
  Copy,
  KeyRound,
  Loader2,
  LogOut,
  ShieldCheck,
  Smartphone,
} from "lucide-react";
import Image from "next/image";
import Link from "next/link";
import QRCode from "qrcode";
import { type FormEvent, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { ModeToggle } from "@/components/ui/mode-toggle";
import {
  type AuthUser,
  changePassword,
  disableMfa,
  getLogoutUrl,
  getOAuthSetPasswordUrl,
  startMfaSetup,
  verifyMfaSetup,
} from "@/lib/api";

export function SecuritySettings({ user }: { user: AuthUser }) {
  // Password change state
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [savingPassword, setSavingPassword] = useState(false);
  const [pwError, setPwError] = useState<string | null>(null);
  const [pwSuccess, setPwSuccess] = useState<string | null>(null);

  // TOTP MFA state
  const [mfaEnabled, setMfaEnabled] = useState(Boolean(user.mfaEnabled));
  const [mfaStep, setMfaStep] = useState<"idle" | "setup" | "disable">("idle");
  const [mfaSecret, setMfaSecret] = useState("");
  const [mfaQrDataUrl, setMfaQrDataUrl] = useState("");
  const [mfaCode, setMfaCode] = useState("");
  const [mfaDisablePassword, setMfaDisablePassword] = useState("");
  const [mfaBusy, setMfaBusy] = useState(false);
  const [mfaError, setMfaError] = useState<string | null>(null);
  const [mfaSuccess, setMfaSuccess] = useState<string | null>(null);
  const [copiedSecret, setCopiedSecret] = useState(false);

  const providers =
    user.providers && user.providers.length > 0
      ? user.providers
      : user.hasPassword
        ? ["password"]
        : ["Google"];

  async function handleStartMfaSetup() {
    setMfaBusy(true);
    setMfaError(null);
    setMfaSuccess(null);
    try {
      const res = await startMfaSetup();
      const qr = await QRCode.toDataURL(res.otpauthUrl, {
        width: 200,
        margin: 1,
      });
      setMfaSecret(res.secretCode);
      setMfaQrDataUrl(qr);
      setMfaCode("");
      setMfaStep("setup");
    } catch (err) {
      setMfaError(
        err instanceof Error ? err.message : "Could not start MFA setup.",
      );
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleConfirmMfaSetup(e: FormEvent) {
    e.preventDefault();
    setMfaBusy(true);
    setMfaError(null);
    try {
      const res = await verifyMfaSetup(mfaCode.trim());
      setMfaEnabled(res.mfaEnabled);
      setMfaStep("idle");
      setMfaSecret("");
      setMfaQrDataUrl("");
      setMfaCode("");
      setMfaSuccess(res.message);
    } catch (err) {
      setMfaError(
        err instanceof Error ? err.message : "Could not verify code.",
      );
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleDisableMfa(e: FormEvent) {
    e.preventDefault();
    setMfaBusy(true);
    setMfaError(null);
    try {
      const res = await disableMfa({
        currentPassword: mfaDisablePassword || undefined,
        code: mfaCode.trim() || undefined,
      });
      setMfaEnabled(res.mfaEnabled);
      setMfaStep("idle");
      setMfaDisablePassword("");
      setMfaCode("");
      setMfaSuccess(res.message);
    } catch (err) {
      setMfaError(
        err instanceof Error ? err.message : "Could not disable MFA.",
      );
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleCopySecret() {
    if (!mfaSecret) return;
    try {
      await navigator.clipboard.writeText(mfaSecret);
      setCopiedSecret(true);
      setTimeout(() => setCopiedSecret(false), 2000);
    } catch {
      // Clipboard unavailable
    }
  }

  async function handleChangePassword(e: FormEvent) {
    e.preventDefault();
    setPwError(null);
    setPwSuccess(null);
    if (newPassword !== confirmPassword) {
      setPwError("New passwords do not match.");
      return;
    }
    setSavingPassword(true);
    try {
      const res = await changePassword({ currentPassword, newPassword });
      setPwSuccess(res.message);
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
    } catch (err) {
      setPwError(
        err instanceof Error ? err.message : "Could not change password.",
      );
    } finally {
      setSavingPassword(false);
    }
  }

  return (
    <div className="flex min-h-svh flex-col bg-muted/30">
      <header className="sticky top-0 z-20 flex h-14 items-center justify-between gap-3 border-b bg-background px-4 lg:px-6">
        <div className="flex items-center gap-3">
          <Button asChild variant="ghost" size="sm">
            <Link href="/drive">
              <ArrowLeft className="size-4" />
              Back to Drive
            </Link>
          </Button>
          <div className="hidden h-4 w-px bg-border sm:block" />
          <Link
            href="/drive"
            className="hidden items-center gap-2 font-medium sm:flex"
          >
            <Image
              src="/favicon.svg"
              width={24}
              height={24}
              className="size-6"
              alt="CloudDrive logo"
            />
            <span>CloudDrive</span>
          </Link>
        </div>

        <div className="flex items-center gap-2">
          <ModeToggle />
          <form action={getLogoutUrl()} method="POST">
            <Button type="submit" variant="outline" size="sm">
              <LogOut className="size-4" />
              Sign out
            </Button>
          </form>
        </div>
      </header>

      <main className="mx-auto flex w-full max-w-2xl flex-1 flex-col gap-6 p-4 py-8 lg:p-8">
        <div className="space-y-1">
          <h1 className="flex items-center gap-2 text-2xl font-semibold tracking-tight">
            <ShieldCheck className="size-6 text-primary" />
            Account security
          </h1>
          <p className="text-sm text-muted-foreground">
            Manage sign-in methods, two-factor authentication, and password
            settings for{" "}
            <span className="font-medium text-foreground">{user.email}</span>.
          </p>
        </div>

        {/* Active sign-in methods */}
        <Card>
          <CardHeader>
            <CardTitle className="text-base">Active sign-in methods</CardTitle>
            <CardDescription>
              Authentication providers linked to your account.
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-wrap gap-2">
            {providers.map((provider) => (
              <Badge key={provider} variant="secondary">
                {provider === "password" ? "Email & Password" : provider}
              </Badge>
            ))}
            {mfaEnabled && (
              <Badge
                variant="outline"
                className="border-emerald-500/40 text-emerald-700 dark:text-emerald-400"
              >
                <Smartphone className="size-3" />
                MFA Enabled
              </Badge>
            )}
          </CardContent>
        </Card>

        {/* Two-factor authentication (TOTP) */}
        <Card>
          <CardHeader className="flex flex-row items-start justify-between gap-4 space-y-0">
            <div className="space-y-1">
              <CardTitle className="flex items-center gap-2 text-base">
                <Smartphone className="size-4 text-primary" />
                Two-factor authentication (TOTP)
              </CardTitle>
              <CardDescription>
                Add an extra layer of protection with Google Authenticator,
                Authy, or 1Password.
              </CardDescription>
            </div>
            <Badge variant={mfaEnabled ? "secondary" : "outline"}>
              {mfaEnabled ? "Enabled" : "Off"}
            </Badge>
          </CardHeader>

          <CardContent className="space-y-4">
            {mfaError && <FieldError>{mfaError}</FieldError>}
            {mfaSuccess && (
              <p className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-400">
                {mfaSuccess}
              </p>
            )}

            {mfaStep === "idle" && !mfaEnabled && (
              <Button
                type="button"
                variant="outline"
                disabled={mfaBusy}
                onClick={() => void handleStartMfaSetup()}
              >
                {mfaBusy ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <Smartphone className="size-4" />
                )}
                Enable authenticator app
              </Button>
            )}

            {mfaStep === "idle" && mfaEnabled && (
              <Button
                type="button"
                variant="outline"
                onClick={() => {
                  setMfaStep("disable");
                  setMfaError(null);
                  setMfaSuccess(null);
                }}
              >
                Disable two-factor authentication
              </Button>
            )}

            {mfaStep === "setup" && (
              <form onSubmit={handleConfirmMfaSetup} className="space-y-4">
                <div className="grid gap-4 sm:grid-cols-[auto_1fr] sm:items-center">
                  {mfaQrDataUrl && (
                    <div className="flex justify-center rounded-xl border bg-white p-3">
                      {/* biome-ignore lint/performance/noImgElement: locally generated base64 QR data URL */}
                      <img
                        src={mfaQrDataUrl}
                        alt="Authenticator QR code"
                        className="size-44"
                      />
                    </div>
                  )}
                  <div className="space-y-3">
                    <div className="space-y-1">
                      <p className="text-xs font-medium">1. Scan the QR code</p>
                      <p className="text-xs text-muted-foreground">
                        Open your authenticator app and scan this QR code, or
                        enter the manual setup key below.
                      </p>
                    </div>
                    <div className="flex items-center gap-1.5">
                      <code
                        data-testid="mfa-secret-code"
                        className="flex-1 break-all rounded-md bg-muted px-2.5 py-1.5 font-mono text-xs"
                      >
                        {mfaSecret}
                      </code>
                      <Button
                        type="button"
                        size="icon-sm"
                        variant="ghost"
                        aria-label="Copy setup key"
                        onClick={() => void handleCopySecret()}
                      >
                        {copiedSecret ? (
                          <Check className="size-3.5 text-emerald-600" />
                        ) : (
                          <Copy className="size-3.5" />
                        )}
                      </Button>
                    </div>
                  </div>
                </div>

                <Field>
                  <FieldLabel htmlFor="mfa-setup-code">
                    2. Enter the 6-digit verification code
                  </FieldLabel>
                  <Input
                    id="mfa-setup-code"
                    type="text"
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    maxLength={6}
                    placeholder="123456"
                    value={mfaCode}
                    onChange={(e) =>
                      setMfaCode(e.target.value.replace(/\D/g, "").slice(0, 6))
                    }
                    required
                  />
                </Field>

                <div className="flex flex-wrap gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => setMfaStep("idle")}
                    disabled={mfaBusy}
                  >
                    Cancel
                  </Button>
                  <Button
                    type="submit"
                    disabled={mfaBusy || mfaCode.length !== 6}
                  >
                    {mfaBusy && <Loader2 className="animate-spin" />}
                    Verify &amp; enable
                  </Button>
                </div>
              </form>
            )}

            {mfaStep === "disable" && (
              <form onSubmit={handleDisableMfa} className="space-y-3">
                {user.hasPassword && (
                  <Field>
                    <FieldLabel htmlFor="mfa-disable-password">
                      Current password
                    </FieldLabel>
                    <Input
                      id="mfa-disable-password"
                      type="password"
                      autoComplete="current-password"
                      value={mfaDisablePassword}
                      onChange={(e) => setMfaDisablePassword(e.target.value)}
                      required
                    />
                  </Field>
                )}
                <Field>
                  <FieldLabel htmlFor="mfa-disable-code">
                    6-digit authenticator code{" "}
                    <span className="font-normal text-muted-foreground">
                      (optional)
                    </span>
                  </FieldLabel>
                  <Input
                    id="mfa-disable-code"
                    type="text"
                    inputMode="numeric"
                    maxLength={6}
                    placeholder="123456"
                    value={mfaCode}
                    onChange={(e) =>
                      setMfaCode(e.target.value.replace(/\D/g, "").slice(0, 6))
                    }
                  />
                </Field>
                <div className="flex flex-wrap gap-2">
                  <Button
                    type="button"
                    variant="outline"
                    onClick={() => setMfaStep("idle")}
                    disabled={mfaBusy}
                  >
                    Cancel
                  </Button>
                  <Button
                    type="submit"
                    variant="destructive"
                    disabled={mfaBusy}
                  >
                    {mfaBusy && <Loader2 className="animate-spin" />}
                    Disable MFA
                  </Button>
                </div>
              </form>
            )}
          </CardContent>
        </Card>

        {/* Password management */}
        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <KeyRound className="size-4 text-primary" />
              Password
            </CardTitle>
            <CardDescription>
              {user.hasPassword
                ? "Update your password to keep your account secure."
                : "Create a password so you can sign in with email & password in addition to Google."}
            </CardDescription>
          </CardHeader>
          <CardContent>
            {user.hasPassword ? (
              <form onSubmit={handleChangePassword} className="space-y-4">
                <Field>
                  <FieldLabel htmlFor="change-current-pw">
                    Current password
                  </FieldLabel>
                  <Input
                    id="change-current-pw"
                    type="password"
                    autoComplete="current-password"
                    value={currentPassword}
                    onChange={(e) => setCurrentPassword(e.target.value)}
                    required
                  />
                </Field>
                <Field>
                  <FieldLabel htmlFor="change-new-pw">New password</FieldLabel>
                  <Input
                    id="change-new-pw"
                    type="password"
                    autoComplete="new-password"
                    placeholder="8+ chars, upper, lower, digit"
                    value={newPassword}
                    onChange={(e) => setNewPassword(e.target.value)}
                    required
                  />
                </Field>
                <Field>
                  <FieldLabel htmlFor="change-confirm-pw">
                    Confirm new password
                  </FieldLabel>
                  <Input
                    id="change-confirm-pw"
                    type="password"
                    autoComplete="new-password"
                    value={confirmPassword}
                    onChange={(e) => setConfirmPassword(e.target.value)}
                    required
                  />
                </Field>
                {pwError && <FieldError>{pwError}</FieldError>}
                {pwSuccess && (
                  <p className="rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3 py-2 text-xs text-emerald-700 dark:text-emerald-400">
                    {pwSuccess}
                  </p>
                )}
                <Button type="submit" disabled={savingPassword}>
                  {savingPassword && <Loader2 className="animate-spin" />}
                  Update password
                </Button>
              </form>
            ) : (
              <div className="space-y-3">
                <p className="text-xs text-muted-foreground">
                  You currently sign in with OAuth. To add a password securely,
                  re-verify your identity with Google first.
                </p>
                <Button asChild>
                  <a href={getOAuthSetPasswordUrl()}>
                    <KeyRound className="size-4" />
                    Verify with Google &amp; create password
                  </a>
                </Button>
              </div>
            )}
          </CardContent>
        </Card>
      </main>
    </div>
  );
}
