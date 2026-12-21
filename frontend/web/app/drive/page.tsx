import { redirect } from "next/navigation";
import { Suspense } from "react";
import { DriveWorkspace } from "@/components/drive/drive-workspace";
import { Skeleton } from "@/components/ui/skeleton";
import { getSessionUser } from "@/lib/session";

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
  return <DriveWorkspace user={user} initialNotice={params.notice} />;
}

function DriveFallback() {
  return (
    <div className="flex min-h-svh flex-col bg-muted/30 p-6">
      <div className="mx-auto flex w-full max-w-5xl flex-col gap-4">
        <Skeleton className="h-12 w-full" />
        <Skeleton className="h-64 w-full" />
      </div>
    </div>
  );
}

export default function DrivePage({
  searchParams,
}: {
  searchParams: Promise<{ notice?: string }>;
}) {
  return (
    <Suspense fallback={<DriveFallback />}>
      <DriveContent searchParams={searchParams} />
    </Suspense>
  );
}
