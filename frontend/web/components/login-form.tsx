"use client";

import { Icon } from "@iconify/react";
import { cn } from "cn";
import { Loader2 } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Field, FieldError, FieldGroup } from "@/components/ui/field";
import { getGoogleLoginUrl } from "@/lib/api";

const ERROR_MESSAGES: Record<string, string> = {
  access_denied: "You cancelled the Google sign-in.",
  invalid_state: "Security validation failed. Please try signing in again.",
  invalid_callback: "Your sign-in session expired. Please try again.",
  missing_config:
    "Cognito environment variables are not configured in the Go backend yet. Check backend/.env.",
  auth_failed:
    "Could not complete authentication with Cognito. Verify your Go backend and LocalStack setup.",
};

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
  const [isRedirecting, setIsRedirecting] = useState(false);

  const errorMessage = error
    ? errorDescription || ERROR_MESSAGES[error] || `Login error: ${error}`
    : null;

  function handleGoogleLogin() {
    setIsRedirecting(true);
    window.location.assign(getGoogleLoginUrl());
  }

  return (
    <div className={cn("flex flex-col gap-6", className)} {...props}>
      <Card>
        <CardHeader className="text-center">
          <CardTitle className="text-xl">Welcome back</CardTitle>
          <CardDescription>Login with your Google account</CardDescription>
        </CardHeader>
        <CardContent>
          <FieldGroup>
            <Field>
              <Button
                variant="outline"
                type="button"
                disabled={isRedirecting}
                onClick={handleGoogleLogin}
              >
                {isRedirecting ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <Icon icon="simple-icons:google" width={24} ssr />
                )}
                {isRedirecting ? "Redirecting..." : "Login with Google"}
              </Button>
            </Field>
            {errorMessage && (
              <FieldError className="text-center">{errorMessage}</FieldError>
            )}
          </FieldGroup>
        </CardContent>
      </Card>
    </div>
  );
}
