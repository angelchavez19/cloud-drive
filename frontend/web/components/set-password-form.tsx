"use client";

import { Icon } from "@iconify/react";
import { cn } from "cn";
import { Check, KeyRound, Loader2, ShieldCheck } from "lucide-react";
import Link from "next/link";
import { useRouter } from "next/navigation";
import { type FormEvent, useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import {
  Field,
  FieldDescription,
  FieldError,
  FieldGroup,
  FieldLabel,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Skeleton } from "@/components/ui/skeleton";
import {
  ApiError,
  completePasswordSetup,
  getOAuthSetPasswordUrl,
  getPasswordSetupStatus,
  type PasswordSetupStatus,
} from "@/lib/api";

function checkPasswordRules(password: string) {
  return {
    length: password.length >= 8,
    upper: /[A-Z]/.test(password),
    lower: /[a-z]/.test(password),
    digit: /\d/.test(password),
  };
}

export function SetPasswordForm() {
  const router = useRouter();
  const [status, setStatus] = useState<PasswordSetupStatus | null>(null);
  const [isLoading, setIsLoading] = useState(true);
  const [isRedirecting, setIsRedirecting] = useState(false);
  const [isSubmitting, setIsSubmitting] = useState(false);
  const [password, setPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [errorMessage, setErrorMessage] = useState<string | null>(null);

  useEffect(() => {
    let active = true;
    getPasswordSetupStatus()
      .then((res) => {
        if (active) {
          setStatus(res);
          setIsLoading(false);
        }
      })
      .catch(() => {
        if (active) {
          setStatus({
            authenticated: false,
            allowed: false,
            requiresOAuth: true,
          });
          setIsLoading(false);
        }
      });

    return () => {
      active = false;
    };
  }, []);

  const rules = checkPasswordRules(password);
  const policyMet = rules.length && rules.upper && rules.lower && rules.digit;

  function handleReauthOAuth() {
    setIsRedirecting(true);
    window.location.assign(getOAuthSetPasswordUrl());
  }

  async function handleSubmit(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setErrorMessage(null);

    if (!policyMet) {
      setErrorMessage(
        "Password must be at least 8 characters and include uppercase, lowercase, and a number.",
      );
      return;
    }
    if (password !== confirmPassword) {
      setErrorMessage("Passwords do not match.");
      return;
    }

    setIsSubmitting(true);
    try {
      await completePasswordSetup(password);
      router.push("/drive?notice=password_created");
      router.refresh();
    } catch (err) {
      if (err instanceof ApiError && err.code === "oauth_reauth_required") {
        setStatus((prev) => ({
          authenticated: prev?.authenticated ?? false,
          allowed: false,
          requiresOAuth: true,
          email: prev?.email,
        }));
        setErrorMessage(err.message);
      } else {
        setErrorMessage(
          err instanceof Error
            ? err.message
            : "Could not create password. Please try again.",
        );
      }
    } finally {
      setIsSubmitting(false);
    }
  }

  if (isLoading) {
    return (
      <Card>
        <CardHeader>
          <Skeleton className="mx-auto h-6 w-48" />
          <Skeleton className="mx-auto h-4 w-64" />
        </CardHeader>
        <CardContent className="flex flex-col gap-3">
          <Skeleton className="h-9 w-full" />
          <Skeleton className="h-9 w-full" />
        </CardContent>
      </Card>
    );
  }

  if (status?.hasPassword) {
    return (
      <Card>
        <CardHeader className="text-center">
          <div className="mx-auto mb-2 flex size-10 items-center justify-center rounded-full bg-emerald-500/10 text-emerald-600 dark:text-emerald-400">
            <ShieldCheck className="size-5" />
          </div>
          <CardTitle className="text-xl">Password already enabled</CardTitle>
          <CardDescription>
            {status.email
              ? `${status.email} already supports email & password sign-in.`
              : "Your account already has a password configured."}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Button asChild className="w-full">
            <Link href="/drive">Go to CloudDrive</Link>
          </Button>
        </CardContent>
      </Card>
    );
  }

  if (!status?.allowed) {
    return (
      <Card>
        <CardHeader className="text-center">
          <div className="mx-auto mb-2 flex size-10 items-center justify-center rounded-full bg-primary/10 text-primary">
            <ShieldCheck className="size-5" />
          </div>
          <CardTitle className="text-xl">OAuth verification required</CardTitle>
          <CardDescription>
            Sign in with Google first to prove ownership before creating a
            password.
          </CardDescription>
        </CardHeader>
        <CardContent>
          <FieldGroup>
            {errorMessage && (
              <FieldError className="text-center">{errorMessage}</FieldError>
            )}
            <Field>
              <Button
                type="button"
                disabled={isRedirecting}
                onClick={handleReauthOAuth}
              >
                {isRedirecting ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <Icon icon="simple-icons:google" width={18} ssr />
                )}
                {isRedirecting ? "Redirecting..." : "Verify with Google"}
              </Button>
            </Field>
            <Field>
              <Button asChild variant="ghost">
                <Link href={status?.authenticated ? "/drive" : "/"}>
                  {status?.authenticated ? "Back to Drive" : "Back to sign in"}
                </Link>
              </Button>
            </Field>
          </FieldGroup>
        </CardContent>
      </Card>
    );
  }

  return (
    <Card>
      <CardHeader className="text-center">
        <div className="mx-auto mb-2 flex size-10 items-center justify-center rounded-full bg-primary/10 text-primary">
          <KeyRound className="size-5" />
        </div>
        <CardTitle className="text-xl">Create your password</CardTitle>
        <CardDescription>
          Add password sign-in to your verified account
        </CardDescription>
        <div className="mt-2 flex items-center justify-center gap-2">
          <Badge variant="secondary">
            <ShieldCheck />
            Verified via {status.provider || "OAuth"}
          </Badge>
        </div>
      </CardHeader>
      <CardContent>
        <form onSubmit={handleSubmit}>
          <FieldGroup>
            <Field>
              <FieldLabel htmlFor="setup-email">Account email</FieldLabel>
              <Input
                id="setup-email"
                type="email"
                value={status.email || ""}
                disabled
                readOnly
              />
              <FieldDescription className="text-xs">
                After setting a password, you can sign in with either this
                password or {status.provider || "Google"}.
              </FieldDescription>
            </Field>

            <Field>
              <FieldLabel htmlFor="setup-password">New password</FieldLabel>
              <Input
                id="setup-password"
                type="password"
                autoComplete="new-password"
                placeholder="Create a strong password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                required
              />
              <ul className="grid grid-cols-2 gap-1 pt-1 text-xs text-muted-foreground">
                <PasswordRule met={rules.length} label="8+ characters" />
                <PasswordRule met={rules.upper} label="Uppercase letter" />
                <PasswordRule met={rules.lower} label="Lowercase letter" />
                <PasswordRule met={rules.digit} label="One number" />
              </ul>
            </Field>

            <Field>
              <FieldLabel htmlFor="setup-confirm-password">
                Confirm password
              </FieldLabel>
              <Input
                id="setup-confirm-password"
                type="password"
                autoComplete="new-password"
                placeholder="Repeat your new password"
                value={confirmPassword}
                onChange={(e) => setConfirmPassword(e.target.value)}
                required
              />
            </Field>

            {errorMessage && (
              <FieldError className="text-center">{errorMessage}</FieldError>
            )}

            <Field>
              <Button type="submit" disabled={isSubmitting}>
                {isSubmitting && <Loader2 className="animate-spin" />}
                Create password
              </Button>
            </Field>

            <Field>
              <Button asChild variant="ghost" disabled={isSubmitting}>
                <Link href="/drive">Cancel</Link>
              </Button>
            </Field>
          </FieldGroup>
        </form>
      </CardContent>
    </Card>
  );
}

function PasswordRule({ met, label }: { met: boolean; label: string }) {
  return (
    <li
      className={cn(
        "flex items-center gap-1.5",
        met && "text-emerald-600 dark:text-emerald-400",
      )}
    >
      <Check className={cn("size-3", !met && "opacity-35")} />
      <span>{label}</span>
    </li>
  );
}
