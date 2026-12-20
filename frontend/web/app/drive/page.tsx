import { CheckCircle2, KeyRound, LogOut, ShieldCheck } from "lucide-react";
import Image from "next/image";
import { redirect } from "next/navigation";
import { Suspense } from "react";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { ModeToggle } from "@/components/ui/mode-toggle";
import { Skeleton } from "@/components/ui/skeleton";
import { getLogoutUrl, getOAuthSetPasswordUrl } from "@/lib/api";
import { getSessionUser } from "@/lib/session";

const NOTICE_MESSAGES: Record<string, string> = {
  password_created:
    "Password created! You can now sign in with either your email & password or Google.",
  password_already_set:
    "This account already has email & password sign-in enabled.",
};

function getInitials(name?: string, email?: string): string {
  const source = name || email || "U";
  return source
    .split(/\s+/)
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() ?? "")
    .join("");
}

function formatProviderLabel(provider: string): string {
  if (provider === "password") {
    return "Email & Password";
  }
  return provider;
}

async function DriveContent({
  searchParams,
}: {
  searchParams: Promise<{ notice?: string }>;
}) {
  const user = await getSessionUser();
  if (!user) {
    redirect("/");
  }

  const params = await searchParams;
  const noticeMessage = params.notice ? NOTICE_MESSAGES[params.notice] : null;
  const providers =
    user.providers && user.providers.length > 0
      ? user.providers
      : user.hasPassword
        ? ["password"]
        : ["Google"];

  return (
    <>
      <header className="flex items-center justify-between border-b bg-background px-6 py-3">
        <div className="flex items-center gap-2 font-medium">
          <Image
            src="/favicon.svg"
            width={28}
            height={28}
            className="size-7"
            alt="CloudDrive logo"
          />
          <span>CloudDrive</span>
        </div>
        <div className="flex items-center gap-3">
          <div className="flex items-center gap-2">
            <Avatar>
              {user.picture && (
                <AvatarImage src={user.picture} alt={user.name || user.email} />
              )}
              <AvatarFallback>
                {getInitials(user.name, user.email)}
              </AvatarFallback>
            </Avatar>
            <div className="hidden text-right text-sm sm:block">
              {user.name && (
                <p className="font-medium leading-none">{user.name}</p>
              )}
              <p className="text-xs text-muted-foreground">{user.email}</p>
            </div>
          </div>
          <ModeToggle />
          <form action={getLogoutUrl()} method="POST">
            <Button variant="outline" size="sm" type="submit">
              <LogOut />
              Sign out
            </Button>
          </form>
        </div>
      </header>
      <main className="mx-auto flex w-full max-w-4xl flex-1 flex-col gap-6 p-6">
        {noticeMessage && (
          <output className="flex items-center gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-4 py-3 text-sm text-emerald-700 dark:text-emerald-400">
            <CheckCircle2 className="size-4 shrink-0" />
            <span>{noticeMessage}</span>
          </output>
        )}

        <Card>
          <CardHeader>
            <CardTitle>Welcome, {user.name || user.email}</CardTitle>
            <CardDescription>
              Signed in with Amazon Cognito ({user.email})
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col gap-4 text-sm text-muted-foreground">
            <p>
              Your CloudDrive workspace is authenticated and ready for S3 file
              storage integration.
            </p>
            <div className="flex flex-wrap items-center gap-2">
              <span className="text-xs font-medium text-foreground">
                Active sign-in methods:
              </span>
              {providers.map((provider) => (
                <Badge key={provider} variant="secondary">
                  {formatProviderLabel(provider)}
                </Badge>
              ))}
            </div>
          </CardContent>
        </Card>

        <Card>
          <CardHeader>
            <CardTitle className="flex items-center gap-2 text-base">
              <ShieldCheck className="size-4" />
              Account security
            </CardTitle>
            <CardDescription>
              Manage how you sign in to CloudDrive
            </CardDescription>
          </CardHeader>
          <CardContent className="flex flex-col justify-between gap-4 sm:flex-row sm:items-center">
            {user.hasPassword ? (
              <div className="space-y-1 text-sm">
                <p className="font-medium text-foreground">
                  Email &amp; password sign-in is enabled
                </p>
                <p className="text-muted-foreground">
                  You can sign in using your email and password or with your
                  Google account.
                </p>
              </div>
            ) : (
              <>
                <div className="space-y-1 text-sm">
                  <p className="font-medium text-foreground">
                    Create a password for email sign-in
                  </p>
                  <p className="text-muted-foreground">
                    You currently sign in with OAuth. For your security, you
                    will re-verify with Google before setting a password.
                  </p>
                </div>
                <Button asChild variant="outline" size="sm">
                  <a href={getOAuthSetPasswordUrl()}>
                    <KeyRound />
                    Verify with Google &amp; create password
                  </a>
                </Button>
              </>
            )}
          </CardContent>
        </Card>
      </main>
    </>
  );
}

function DriveFallback() {
  return (
    <div className="mx-auto flex w-full max-w-4xl flex-1 flex-col gap-4 p-6">
      <Skeleton className="h-12 w-full" />
      <Skeleton className="h-40 w-full" />
    </div>
  );
}

export default function DrivePage({
  searchParams,
}: {
  searchParams: Promise<{ notice?: string }>;
}) {
  return (
    <div className="flex min-h-svh flex-col bg-muted/40">
      <Suspense fallback={<DriveFallback />}>
        <DriveContent searchParams={searchParams} />
      </Suspense>
    </div>
  );
}
