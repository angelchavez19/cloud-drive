import { cookies } from "next/headers";
import { redirect } from "next/navigation";
import { Suspense } from "react";
import { DriveWorkspace } from "@/components/drive/drive-workspace";
import { Skeleton } from "@/components/ui/skeleton";
import {
  PREF_KEYS,
  parseLayoutPref,
  parseNavViewPref,
} from "@/lib/preferences";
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

  const [params, cookieStore] = await Promise.all([searchParams, cookies()]);
  const initialLayout = parseLayoutPref(
    cookieStore.get(PREF_KEYS.layout)?.value,
  );
  const initialNavView = parseNavViewPref(
    cookieStore.get(PREF_KEYS.navView)?.value,
  );

  return (
    <DriveWorkspace
      user={user}
      initialNotice={params.notice}
      initialLayout={initialLayout}
      initialNavView={initialNavView}
    />
  );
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
