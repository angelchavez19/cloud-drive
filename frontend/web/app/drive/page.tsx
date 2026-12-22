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

type DriveSearchParams = {
  notice?: string;
  view?: string;
  owner?: string;
  folder?: string;
  item?: string;
};

async function DriveContent({
  searchParams,
}: {
  searchParams: Promise<DriveSearchParams>;
}) {
  const user = await getSessionUser();
  if (!user) {
    redirect("/");
  }

  const [params, cookieStore] = await Promise.all([searchParams, cookies()]);
  const initialLayout = parseLayoutPref(
    cookieStore.get(PREF_KEYS.layout)?.value,
  );
  const explicitView = params.view ? parseNavViewPref(params.view) : undefined;
  const hasSharedDeepLink = Boolean(
    params.owner && (params.folder || params.item),
  );
  const initialNavView = hasSharedDeepLink
    ? "shared"
    : (explicitView ??
      parseNavViewPref(cookieStore.get(PREF_KEYS.navView)?.value));

  return (
    <DriveWorkspace
      user={user}
      initialNotice={params.notice}
      initialLayout={initialLayout}
      initialNavView={initialNavView}
      lockInitialNavView={Boolean(explicitView || hasSharedDeepLink)}
      initialSharedFolder={
        params.owner && params.folder
          ? { ownerSub: params.owner, folderId: params.folder }
          : null
      }
      initialSharedFile={
        params.owner && params.item
          ? { ownerSub: params.owner, itemId: params.item }
          : null
      }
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
  searchParams: Promise<DriveSearchParams>;
}) {
  return (
    <Suspense fallback={<DriveFallback />}>
      <DriveContent searchParams={searchParams} />
    </Suspense>
  );
}
