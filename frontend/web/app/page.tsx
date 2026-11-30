import { LoginForm } from "@/components/login-form"
import { ModeToggle } from "@/components/ui/mode-toggle"

export default function LoginPage() {
  return (
    <div className="flex min-h-svh flex-col items-center justify-center gap-6 bg-muted p-6 md:p-10">
      <div className="flex w-full max-w-sm flex-col gap-6">
        <div className="flex items-center gap-2 self-center font-medium">
          <div className="flex size-12 items-center justify-center">
            <img src="/favicon.svg" className="size-12" />
          </div>
          CloudDrive
        </div>
        <LoginForm />
        <div className="flex justify-end">
          <ModeToggle/>
        </div>
      </div>
    </div>
  )
}

