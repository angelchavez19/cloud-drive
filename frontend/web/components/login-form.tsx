"use client";

import { Icon } from "@iconify/react";
import { cn } from "cn";
import { Check, KeyRound, Loader2, MailCheck, ShieldCheck } from "lucide-react";
import { useRouter } from "next/navigation";
import { type FormEvent, useState } from "react";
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
  FieldSeparator,
} from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  ApiError,
  confirmPasswordReset,
  confirmSignUp,
  getGoogleLoginUrl,
  getOAuthSetPasswordUrl,
  loginWithPassword,
  registerWithPassword,
  requestPasswordReset,
  resendConfirmationCode,
  verifyLoginMfa,
} from "@/lib/api";

const ERROR_MESSAGES: Record<string, string> = {
  access_denied: "You cancelled the Google sign-in.",
  invalid_state: "Security validation failed. Please try signing in again.",
  invalid_callback: "Your sign-in session expired. Please try again.",
  email_not_verified:
    "Your OAuth email address must be verified before you can set a password.",
  missing_config:
    "Cognito environment variables are not configured in the Go backend yet. Check backend/.env.",
  auth_failed:
    "Could not complete authentication with Cognito. Verify your Go backend and LocalStack setup.",
};

function checkPasswordRules(password: string) {
  return {
    length: password.length >= 8,
    upper: /[A-Z]/.test(password),
    lower: /[a-z]/.test(password),
    digit: /\d/.test(password),
  };
}

export interface LoginFormProps extends React.ComponentProps<"div"> {
  error?: string;
  errorDescription?: string;
}

export function LoginForm({
  className,
  error,
  errorDescription,
  ...props
}: LoginFormProps) {
  const router = useRouter();
  const [activeTab, setActiveTab] = useState<"signin" | "signup">("signin");
  const [isRedirecting, setIsRedirecting] = useState(false);
  const [isSubmitting, setIsSubmitting] = useState(false);

  // Sign-in fields
  const [loginEmail, setLoginEmail] = useState("");
  const [loginPassword, setLoginPassword] = useState("");
  const [mfaChallengeActive, setMfaChallengeActive] = useState(false);
  const [mfaCode, setMfaCode] = useState("");

  // Sign-up fields
  const [signupName, setSignupName] = useState("");
  const [signupEmail, setSignupEmail] = useState("");
  const [signupPassword, setSignupPassword] = useState("");
  const [signupConfirmPassword, setSignupConfirmPassword] = useState("");

  // Email verification step
  const [pendingVerifyEmail, setPendingVerifyEmail] = useState<string | null>(
    null,
  );
  const [verifyCode, setVerifyCode] = useState("");
  const [isResending, setIsResending] = useState(false);

  // Forgot / reset password flow
  const [resetStep, setResetStep] = useState<"idle" | "request" | "confirm">(
    "idle",
  );
  const [resetEmail, setResetEmail] = useState("");
  const [resetCode, setResetCode] = useState("");
  const [resetNewPassword, setResetNewPassword] = useState("");
  const [resetConfirmPassword, setResetConfirmPassword] = useState("");

  // OAuth-first password setup prompt when email already exists via OAuth
  const [oauthExistsPrompt, setOauthExistsPrompt] = useState<{
    email: string;
    provider: string;
    message: string;
  } | null>(null);

  const [formError, setFormError] = useState<string | null>(null);
  const [infoMessage, setInfoMessage] = useState<string | null>(null);

  const urlErrorMessage = error
    ? errorDescription || ERROR_MESSAGES[error] || `Login error: ${error}`
    : null;
  const displayedError = formError ?? urlErrorMessage;

  const passwordRules = checkPasswordRules(signupPassword);
  const passwordPolicyMet =
    passwordRules.length &&
    passwordRules.upper &&
    passwordRules.lower &&
    passwordRules.digit;

  function handleGoogleLogin() {
    setIsRedirecting(true);
    window.location.assign(getGoogleLoginUrl());
  }

  function handleOAuthSetPassword() {
    setIsRedirecting(true);
    window.location.assign(getOAuthSetPasswordUrl());
  }

  async function handlePasswordSignIn(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setFormError(null);
    setInfoMessage(null);
    setIsSubmitting(true);

    try {
      const result = await loginWithPassword(loginEmail, loginPassword);
      if (result.mfaRequired) {
        setMfaChallengeActive(true);
        setMfaCode("");
        setInfoMessage(
          result.message ||
            "Enter the 6-digit code from your authenticator app.",
        );
        return;
      }
      if (result.authenticated) {
        router.push("/drive");
        router.refresh();
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === "email_not_verified") {
        setPendingVerifyEmail(err.email || loginEmail.trim().toLowerCase());
        setInfoMessage(err.message);
      } else if (err instanceof Error) {
        setFormError(err.message);
      } else {
        setFormError("Could not sign in. Please try again.");
      }
    } finally {
      setIsSubmitting(false);
    }
  }

  async function handleMfaVerify(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setFormError(null);
    setInfoMessage(null);
    setIsSubmitting(true);

    try {
      const result = await verifyLoginMfa(mfaCode.trim());
      if (result.authenticated) {
        router.push("/drive");
        router.refresh();
      }
    } catch (err) {
      if (err instanceof ApiError && err.code === "mfa_session_expired") {
        setMfaChallengeActive(false);
        setMfaCode("");
        setFormError(err.message);
      } else if (err instanceof Error) {
        setFormError(err.message);
      } else {
        setFormError("Invalid authenticator code. Please try again.");
      }
    } finally {
      setIsSubmitting(false);
    }
  }

  async function handleSignUp(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setFormError(null);
    setInfoMessage(null);
    setOauthExistsPrompt(null);

    if (!passwordPolicyMet) {
      setFormError(
        "Password must be at least 8 characters and include uppercase, lowercase, and a number.",
      );
      return;
    }
    if (signupPassword !== signupConfirmPassword) {
      setFormError("Passwords do not match.");
      return;
    }

    setIsSubmitting(true);
    try {
      const result = await registerWithPassword({
        name: signupName.trim() || undefined,
        email: signupEmail,
        password: signupPassword,
      });

      if (result.authenticated) {
        router.push("/drive");
        router.refresh();
        return;
      }

      if (result.requiresConfirmation) {
        setPendingVerifyEmail(result.email || signupEmail.trim().toLowerCase());
        setInfoMessage(
          result.message ||
            "We sent a verification code to your email. Enter it below to activate your account.",
        );
      }
    } catch (err) {
      if (err instanceof ApiError) {
        if (err.code === "oauth_account_exists") {
          setSignupPassword("");
          setSignupConfirmPassword("");
          setOauthExistsPrompt({
            email: signupEmail.trim().toLowerCase(),
            provider: err.provider || "Google",
            message: err.message,
          });
          return;
        }
        if (err.code === "email_not_verified") {
          setPendingVerifyEmail(err.email || signupEmail.trim().toLowerCase());
          setInfoMessage(err.message);
          return;
        }
        setFormError(err.message);
      } else if (err instanceof Error) {
        setFormError(err.message);
      } else {
        setFormError("Could not create your account. Please try again.");
      }
    } finally {
      setIsSubmitting(false);
    }
  }

  async function handleConfirmCode(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    if (!pendingVerifyEmail) return;

    setFormError(null);
    setInfoMessage(null);
    setIsSubmitting(true);

    try {
      const result = await confirmSignUp(pendingVerifyEmail, verifyCode.trim());
      setLoginEmail(pendingVerifyEmail);
      setLoginPassword("");
      setPendingVerifyEmail(null);
      setVerifyCode("");
      setActiveTab("signin");
      setInfoMessage(result.message);
    } catch (err) {
      setFormError(
        err instanceof Error
          ? err.message
          : "Could not verify code. Please try again.",
      );
    } finally {
      setIsSubmitting(false);
    }
  }

  async function handleResendCode() {
    if (!pendingVerifyEmail) return;
    setFormError(null);
    setIsResending(true);
    try {
      const result = await resendConfirmationCode(pendingVerifyEmail);
      setInfoMessage(result.message);
    } catch (err) {
      setFormError(
        err instanceof Error
          ? err.message
          : "Could not resend verification code.",
      );
    } finally {
      setIsResending(false);
    }
  }

  async function handleRequestPasswordReset(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setFormError(null);
    setInfoMessage(null);
    setIsSubmitting(true);
    try {
      const res = await requestPasswordReset(resetEmail);
      setInfoMessage(res.message);
      setResetStep("confirm");
    } catch (err) {
      setFormError(
        err instanceof Error
          ? err.message
          : "Could not send password reset code.",
      );
    } finally {
      setIsSubmitting(false);
    }
  }

  async function handleConfirmPasswordReset(e: FormEvent<HTMLFormElement>) {
    e.preventDefault();
    setFormError(null);
    setInfoMessage(null);

    const rules = checkPasswordRules(resetNewPassword);
    if (!rules.length || !rules.upper || !rules.lower || !rules.digit) {
      setFormError(
        "Password must be at least 8 characters and include uppercase, lowercase, and a number.",
      );
      return;
    }
    if (resetNewPassword !== resetConfirmPassword) {
      setFormError("Passwords do not match.");
      return;
    }

    setIsSubmitting(true);
    try {
      const res = await confirmPasswordReset({
        email: resetEmail,
        code: resetCode.trim(),
        newPassword: resetNewPassword,
      });
      setLoginEmail(resetEmail.trim().toLowerCase());
      setLoginPassword("");
      setResetStep("idle");
      setResetCode("");
      setResetNewPassword("");
      setResetConfirmPassword("");
      setActiveTab("signin");
      setInfoMessage(res.message);
    } catch (err) {
      setFormError(
        err instanceof Error ? err.message : "Could not reset password.",
      );
    } finally {
      setIsSubmitting(false);
    }
  }

  if (resetStep !== "idle") {
    const resetRules = checkPasswordRules(resetNewPassword);
    return (
      <div className={cn("flex flex-col gap-6", className)} {...props}>
        <Card>
          <CardHeader className="text-center">
            <div className="mx-auto mb-2 flex size-10 items-center justify-center rounded-full bg-primary/10 text-primary">
              <KeyRound className="size-5" />
            </div>
            <CardTitle className="text-xl">Reset password</CardTitle>
            <CardDescription>
              {resetStep === "request"
                ? "Enter your email to receive a password reset code"
                : `Enter the reset code sent to ${resetEmail}`}
            </CardDescription>
          </CardHeader>
          <CardContent>
            {resetStep === "request" ? (
              <form onSubmit={handleRequestPasswordReset}>
                <FieldGroup>
                  <Field>
                    <FieldLabel htmlFor="reset-email">Email</FieldLabel>
                    <Input
                      id="reset-email"
                      type="email"
                      autoComplete="email"
                      placeholder="you@example.com"
                      value={resetEmail}
                      onChange={(e) => setResetEmail(e.target.value)}
                      required
                    />
                  </Field>
                  {formError && (
                    <FieldError className="text-center">{formError}</FieldError>
                  )}
                  <Field>
                    <Button type="submit" disabled={isSubmitting}>
                      {isSubmitting && <Loader2 className="animate-spin" />}
                      Send reset code
                    </Button>
                  </Field>
                  <Field>
                    <Button
                      type="button"
                      variant="ghost"
                      onClick={() => {
                        setResetStep("idle");
                        setFormError(null);
                      }}
                    >
                      Back to sign in
                    </Button>
                  </Field>
                </FieldGroup>
              </form>
            ) : (
              <form onSubmit={handleConfirmPasswordReset}>
                <FieldGroup>
                  {infoMessage && (
                    <p className="rounded-md bg-muted px-3 py-2 text-center text-xs text-muted-foreground">
                      {infoMessage}
                    </p>
                  )}
                  <Field>
                    <FieldLabel htmlFor="reset-code">Reset code</FieldLabel>
                    <Input
                      id="reset-code"
                      type="text"
                      inputMode="numeric"
                      autoComplete="one-time-code"
                      placeholder="123456"
                      value={resetCode}
                      onChange={(e) => setResetCode(e.target.value)}
                      required
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="reset-new-password">
                      New password
                    </FieldLabel>
                    <Input
                      id="reset-new-password"
                      type="password"
                      autoComplete="new-password"
                      placeholder="Create a strong password"
                      value={resetNewPassword}
                      onChange={(e) => setResetNewPassword(e.target.value)}
                      required
                    />
                    <ul className="grid grid-cols-2 gap-1 pt-1 text-xs text-muted-foreground">
                      <PasswordRuleItem
                        met={resetRules.length}
                        label="8+ characters"
                      />
                      <PasswordRuleItem
                        met={resetRules.upper}
                        label="Uppercase letter"
                      />
                      <PasswordRuleItem
                        met={resetRules.lower}
                        label="Lowercase letter"
                      />
                      <PasswordRuleItem
                        met={resetRules.digit}
                        label="One number"
                      />
                    </ul>
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="reset-confirm-password">
                      Confirm new password
                    </FieldLabel>
                    <Input
                      id="reset-confirm-password"
                      type="password"
                      autoComplete="new-password"
                      placeholder="Repeat your new password"
                      value={resetConfirmPassword}
                      onChange={(e) => setResetConfirmPassword(e.target.value)}
                      required
                    />
                  </Field>
                  {formError && (
                    <FieldError className="text-center">{formError}</FieldError>
                  )}
                  <Field>
                    <Button type="submit" disabled={isSubmitting}>
                      {isSubmitting && <Loader2 className="animate-spin" />}
                      Update password
                    </Button>
                  </Field>
                  <Field>
                    <Button
                      type="button"
                      variant="ghost"
                      onClick={() => {
                        setResetStep("idle");
                        setFormError(null);
                      }}
                    >
                      Back to sign in
                    </Button>
                  </Field>
                </FieldGroup>
              </form>
            )}
          </CardContent>
        </Card>
      </div>
    );
  }

  if (oauthExistsPrompt) {
    return (
      <div className={cn("flex flex-col gap-6", className)} {...props}>
        <Card>
          <CardHeader className="text-center">
            <div className="mx-auto mb-2 flex size-10 items-center justify-center rounded-full bg-primary/10 text-primary">
              <ShieldCheck className="size-5" />
            </div>
            <CardTitle className="text-xl">
              Verify with {oauthExistsPrompt.provider} first
            </CardTitle>
            <CardDescription>{oauthExistsPrompt.email}</CardDescription>
          </CardHeader>
          <CardContent>
            <FieldGroup>
              <p className="text-center text-sm text-muted-foreground">
                This email is already registered via{" "}
                {oauthExistsPrompt.provider}. To protect your account, sign in
                with {oauthExistsPrompt.provider} first to verify ownership—you
                will then be guided to create your password.
              </p>
              <Field>
                <Button
                  type="button"
                  disabled={isRedirecting}
                  onClick={handleOAuthSetPassword}
                >
                  {isRedirecting ? (
                    <Loader2 className="animate-spin" />
                  ) : (
                    <Icon icon="simple-icons:google" width={18} ssr />
                  )}
                  {isRedirecting
                    ? "Redirecting..."
                    : `Continue with ${oauthExistsPrompt.provider} to set password`}
                </Button>
              </Field>
              <Field>
                <Button
                  type="button"
                  variant="ghost"
                  disabled={isRedirecting}
                  onClick={() => {
                    setOauthExistsPrompt(null);
                    setFormError(null);
                  }}
                >
                  Use a different email
                </Button>
              </Field>
            </FieldGroup>
          </CardContent>
        </Card>
      </div>
    );
  }

  if (pendingVerifyEmail) {
    return (
      <div className={cn("flex flex-col gap-6", className)} {...props}>
        <Card>
          <CardHeader className="text-center">
            <div className="mx-auto mb-2 flex size-10 items-center justify-center rounded-full bg-primary/10 text-primary">
              <MailCheck className="size-5" />
            </div>
            <CardTitle className="text-xl">Verify your email</CardTitle>
            <CardDescription>
              Enter the verification code sent to {pendingVerifyEmail}
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={handleConfirmCode}>
              <FieldGroup>
                {infoMessage && (
                  <p className="rounded-md bg-muted px-3 py-2 text-center text-xs text-muted-foreground">
                    {infoMessage}
                  </p>
                )}
                <Field>
                  <FieldLabel htmlFor="verify-code">
                    Verification code
                  </FieldLabel>
                  <Input
                    id="verify-code"
                    type="text"
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    placeholder="123456"
                    value={verifyCode}
                    onChange={(e) => setVerifyCode(e.target.value)}
                    required
                  />
                </Field>
                {formError && (
                  <FieldError className="text-center">{formError}</FieldError>
                )}
                <Field>
                  <Button type="submit" disabled={isSubmitting}>
                    {isSubmitting && <Loader2 className="animate-spin" />}
                    Verify email
                  </Button>
                </Field>
                <div className="flex items-center justify-between gap-2">
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    disabled={isResending}
                    onClick={handleResendCode}
                  >
                    {isResending ? "Sending..." : "Resend code"}
                  </Button>
                  <Button
                    type="button"
                    variant="ghost"
                    size="sm"
                    onClick={() => {
                      setPendingVerifyEmail(null);
                      setVerifyCode("");
                      setFormError(null);
                    }}
                  >
                    Back to sign in
                  </Button>
                </div>
              </FieldGroup>
            </form>
          </CardContent>
        </Card>
      </div>
    );
  }

  if (mfaChallengeActive) {
    return (
      <div className={cn("flex flex-col gap-6", className)} {...props}>
        <Card>
          <CardHeader className="text-center">
            <div className="mx-auto mb-2 flex size-10 items-center justify-center rounded-full bg-primary/10 text-primary">
              <ShieldCheck className="size-5" />
            </div>
            <CardTitle className="text-xl">Two-factor verification</CardTitle>
            <CardDescription>
              Enter the 6-digit code from your authenticator app for{" "}
              <span className="font-medium text-foreground">{loginEmail}</span>.
            </CardDescription>
          </CardHeader>
          <CardContent>
            <form onSubmit={handleMfaVerify}>
              <FieldGroup>
                <Field>
                  <FieldLabel htmlFor="login-mfa-code">
                    Authenticator code
                  </FieldLabel>
                  <Input
                    id="login-mfa-code"
                    type="text"
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    maxLength={6}
                    placeholder="123456"
                    value={mfaCode}
                    onChange={(e) =>
                      setMfaCode(e.target.value.replace(/\D/g, "").slice(0, 6))
                    }
                    autoFocus
                    required
                  />
                </Field>
                {formError && (
                  <FieldError className="text-center">{formError}</FieldError>
                )}
                <Field>
                  <Button
                    type="submit"
                    disabled={isSubmitting || mfaCode.length !== 6}
                  >
                    {isSubmitting && <Loader2 className="animate-spin" />}
                    Verify &amp; sign in
                  </Button>
                </Field>
                <Button
                  type="button"
                  variant="ghost"
                  size="sm"
                  onClick={() => {
                    setMfaChallengeActive(false);
                    setMfaCode("");
                    setFormError(null);
                    setInfoMessage(null);
                  }}
                >
                  Back to sign in
                </Button>
              </FieldGroup>
            </form>
          </CardContent>
        </Card>
      </div>
    );
  }

  return (
    <div className={cn("flex flex-col gap-6", className)} {...props}>
      <Card>
        <CardHeader className="text-center">
          <CardTitle className="text-xl">
            {activeTab === "signin" ? "Welcome back" : "Create an account"}
          </CardTitle>
          <CardDescription>
            {activeTab === "signin"
              ? "Sign in with your email and password or Google"
              : "Register with your email or continue with Google"}
          </CardDescription>
        </CardHeader>
        <CardContent>
          <Tabs
            value={activeTab}
            onValueChange={(value) => {
              setActiveTab(value as "signin" | "signup");
              setFormError(null);
              setInfoMessage(null);
            }}
            className="gap-5"
          >
            <TabsList className="grid w-full grid-cols-2">
              <TabsTrigger value="signin">Sign in</TabsTrigger>
              <TabsTrigger value="signup">Create account</TabsTrigger>
            </TabsList>

            <TabsContent value="signin">
              <form onSubmit={handlePasswordSignIn}>
                <FieldGroup>
                  {infoMessage && (
                    <p className="rounded-md bg-emerald-500/10 px-3 py-2 text-center text-xs text-emerald-700 dark:text-emerald-400">
                      {infoMessage}
                    </p>
                  )}
                  <Field>
                    <FieldLabel htmlFor="login-email">Email</FieldLabel>
                    <Input
                      id="login-email"
                      type="email"
                      autoComplete="email"
                      placeholder="you@example.com"
                      value={loginEmail}
                      onChange={(e) => setLoginEmail(e.target.value)}
                      required
                    />
                  </Field>
                  <Field>
                    <div className="flex items-center justify-between">
                      <FieldLabel htmlFor="login-password">Password</FieldLabel>
                      <button
                        type="button"
                        onClick={() => {
                          setResetEmail(loginEmail);
                          setResetStep("request");
                          setFormError(null);
                          setInfoMessage(null);
                        }}
                        className="text-xs text-muted-foreground underline-offset-4 hover:text-foreground hover:underline"
                      >
                        Forgot password?
                      </button>
                    </div>
                    <Input
                      id="login-password"
                      type="password"
                      autoComplete="current-password"
                      placeholder="Enter your password"
                      value={loginPassword}
                      onChange={(e) => setLoginPassword(e.target.value)}
                      required
                    />
                  </Field>
                  {displayedError && (
                    <FieldError className="text-center">
                      {displayedError}
                    </FieldError>
                  )}
                  <Field>
                    <Button
                      type="submit"
                      disabled={isSubmitting || isRedirecting}
                    >
                      {isSubmitting && <Loader2 className="animate-spin" />}
                      Sign in
                    </Button>
                  </Field>

                  <FieldSeparator>Or continue with</FieldSeparator>

                  <Field>
                    <Button
                      variant="outline"
                      type="button"
                      disabled={isRedirecting || isSubmitting}
                      onClick={handleGoogleLogin}
                    >
                      {isRedirecting ? (
                        <Loader2 className="animate-spin" />
                      ) : (
                        <Icon icon="simple-icons:google" width={18} ssr />
                      )}
                      {isRedirecting
                        ? "Redirecting..."
                        : "Continue with Google"}
                    </Button>
                    <FieldDescription className="text-center text-xs">
                      Signed up with Google before? Continue with Google to sign
                      in or add a password.
                    </FieldDescription>
                  </Field>
                </FieldGroup>
              </form>
            </TabsContent>

            <TabsContent value="signup">
              <form onSubmit={handleSignUp}>
                <FieldGroup>
                  <Field>
                    <FieldLabel htmlFor="signup-name">
                      Full name{" "}
                      <span className="font-normal text-muted-foreground">
                        (optional)
                      </span>
                    </FieldLabel>
                    <Input
                      id="signup-name"
                      type="text"
                      autoComplete="name"
                      placeholder="Jane Doe"
                      value={signupName}
                      onChange={(e) => setSignupName(e.target.value)}
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="signup-email">Email</FieldLabel>
                    <Input
                      id="signup-email"
                      type="email"
                      autoComplete="email"
                      placeholder="you@example.com"
                      value={signupEmail}
                      onChange={(e) => setSignupEmail(e.target.value)}
                      required
                    />
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="signup-password">Password</FieldLabel>
                    <Input
                      id="signup-password"
                      type="password"
                      autoComplete="new-password"
                      placeholder="Create a strong password"
                      value={signupPassword}
                      onChange={(e) => setSignupPassword(e.target.value)}
                      required
                    />
                    <ul className="grid grid-cols-2 gap-1 pt-1 text-xs text-muted-foreground">
                      <PasswordRuleItem
                        met={passwordRules.length}
                        label="8+ characters"
                      />
                      <PasswordRuleItem
                        met={passwordRules.upper}
                        label="Uppercase letter"
                      />
                      <PasswordRuleItem
                        met={passwordRules.lower}
                        label="Lowercase letter"
                      />
                      <PasswordRuleItem
                        met={passwordRules.digit}
                        label="One number"
                      />
                    </ul>
                  </Field>
                  <Field>
                    <FieldLabel htmlFor="signup-confirm-password">
                      Confirm password
                    </FieldLabel>
                    <Input
                      id="signup-confirm-password"
                      type="password"
                      autoComplete="new-password"
                      placeholder="Repeat your password"
                      value={signupConfirmPassword}
                      onChange={(e) => setSignupConfirmPassword(e.target.value)}
                      required
                    />
                  </Field>
                  {displayedError && (
                    <FieldError className="text-center">
                      {displayedError}
                    </FieldError>
                  )}
                  <Field>
                    <Button
                      type="submit"
                      disabled={isSubmitting || isRedirecting}
                    >
                      {isSubmitting && <Loader2 className="animate-spin" />}
                      Create account
                    </Button>
                  </Field>

                  <FieldSeparator>Or continue with</FieldSeparator>

                  <Field>
                    <Button
                      variant="outline"
                      type="button"
                      disabled={isRedirecting || isSubmitting}
                      onClick={handleGoogleLogin}
                    >
                      {isRedirecting ? (
                        <Loader2 className="animate-spin" />
                      ) : (
                        <Icon icon="simple-icons:google" width={18} ssr />
                      )}
                      {isRedirecting
                        ? "Redirecting..."
                        : "Continue with Google"}
                    </Button>
                  </Field>
                </FieldGroup>
              </form>
            </TabsContent>
          </Tabs>
        </CardContent>
      </Card>
    </div>
  );
}

function PasswordRuleItem({ met, label }: { met: boolean; label: string }) {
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
