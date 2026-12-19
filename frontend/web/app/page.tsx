import Image from "next/image";
import { redirect } from "next/navigation";
import { Suspense } from "react";
import { LoginForm } from "@/components/login-form";
import { ModeToggle } from "@/components/ui/mode-toggle";
import { getSessionUser } from "@/lib/session";

async function LoginContent({
  searchParams,
}: {
  searchParams: Promise<{ error?: string; error_description?: string }>;
}) {
  const user = await getSessionUser();
  if (user) {
    redirect("/drive");
  }

  const params = await searchParams;
  return (
    <LoginForm
      error={params.error}
      errorDescription={params.error_description}
    />
  );
}

export default function LoginPage({
  searchParams,
}: {
  searchParams: Promise<{ error?: string; error_description?: string }>;
}) {
  return (
    <div className="flex min-h-svh flex-col items-center justify-center gap-6 bg-muted p-6 md:p-10">
      <div className="flex w-full max-w-sm flex-col gap-6">
        <div className="flex items-center gap-2 self-center font-medium">
          <div className="flex size-12 items-center justify-center">
            <Image
              src="/favicon.svg"
              width={12}
              height={12}
              className="size-12"
              alt="CloudDrive logo"
            />
          </div>
          CloudDrive
        </div>
        <Suspense fallback={<LoginForm />}>
          <LoginContent searchParams={searchParams} />
        </Suspense>
        <div className="flex justify-end">
          <ModeToggle />
        </div>
      </div>
    </div>
  );
}
