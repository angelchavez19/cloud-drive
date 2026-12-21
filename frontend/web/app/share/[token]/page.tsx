import Image from "next/image";
import Link from "next/link";
import { Suspense } from "react";
import { PublicShareView } from "@/components/drive/public-share-view";
import { ModeToggle } from "@/components/ui/mode-toggle";
import { Skeleton } from "@/components/ui/skeleton";

async function ShareContent({
  params,
}: {
  params: Promise<{ token: string }>;
}) {
  const { token } = await params;
  return <PublicShareView token={token} />;
}

export default function SharePage({
  params,
}: {
  params: Promise<{ token: string }>;
}) {
  return (
    <div className="flex min-h-svh flex-col bg-muted/40">
      <header className="flex h-14 items-center justify-between border-b bg-background px-6">
        <Link href="/" className="flex items-center gap-2 font-medium">
          <Image
            src="/favicon.svg"
            width={28}
            height={28}
            className="size-7"
            alt="CloudDrive logo"
          />
          <span>CloudDrive</span>
        </Link>
        <ModeToggle />
      </header>
      <main className="flex flex-1 flex-col items-center justify-center p-6">
        <Suspense fallback={<Skeleton className="h-72 w-full max-w-2xl" />}>
          <ShareContent params={params} />
        </Suspense>
      </main>
    </div>
  );
}
