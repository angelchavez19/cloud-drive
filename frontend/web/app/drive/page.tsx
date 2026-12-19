import { LogOut } from "lucide-react";
import Image from "next/image";
import { redirect } from "next/navigation";
import { Suspense } from "react";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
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
import { getLogoutUrl } from "@/lib/api";
import { getSessionUser } from "@/lib/session";

function getInitials(name?: string, email?: string): string {
  const source = name || email || "U";
  return source
    .split(/\s+/)
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() ?? "")
    .join("");
}

async function DriveContent() {
  const user = await getSessionUser();
  if (!user) {
    redirect("/");
  }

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
        <Card>
          <CardHeader>
            <CardTitle>Welcome, {user.name || user.email}</CardTitle>
            <CardDescription>
              Signed in with Amazon Cognito OAuth2 ({user.email})
            </CardDescription>
          </CardHeader>
          <CardContent className="text-sm text-muted-foreground">
            Your CloudDrive workspace is authenticated and ready for S3 file
            storage integration.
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

export default function DrivePage() {
  return (
    <div className="flex min-h-svh flex-col bg-muted/40">
      <Suspense fallback={<DriveFallback />}>
        <DriveContent />
      </Suspense>
    </div>
  );
}
