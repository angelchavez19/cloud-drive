import { redirect } from "next/navigation";
import { Suspense } from "react";
import { SecuritySettings } from "@/components/security-settings";
import { Skeleton } from "@/components/ui/skeleton";
import { getSessionUser } from "@/lib/session";

async function SecurityContent() {
  const user = await getSessionUser();
  if (!user) {
    redirect("/");
  }
  return <SecuritySettings user={user} />;
}

function SecurityFallback() {
  return (
    <div className="flex min-h-svh flex-col bg-muted/30 p-6">
      <div className="mx-auto flex w-full max-w-2xl flex-col gap-4">
        <Skeleton className="h-12 w-full" />
        <Skeleton className="h-44 w-full" />
        <Skeleton className="h-64 w-full" />
      </div>
    </div>
  );
}

export default function SecurityPage() {
  return (
    <Suspense fallback={<SecurityFallback />}>
      <SecurityContent />
    </Suspense>
  );
}
