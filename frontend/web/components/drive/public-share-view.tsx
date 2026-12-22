"use client";

import {
  AlertCircle,
  Clock,
  Download,
  FileText,
  Loader2,
  Lock,
} from "lucide-react";
import Link from "next/link";
import {
  type FormEvent,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Card,
  CardContent,
  CardDescription,
  CardHeader,
  CardTitle,
} from "@/components/ui/card";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import {
  formatBytes,
  formatDate,
  getPreviewKind,
  getPublicShare,
  getPublicShareDownloadUrl,
  type PublicShareFile,
} from "@/lib/drive-api";

export function PublicShareView({ token }: { token: string }) {
  const [file, setFile] = useState<PublicShareFile | null>(null);
  const [unlocked, setUnlocked] = useState(false);
  const [password, setPassword] = useState("");
  const [verifiedPassword, setVerifiedPassword] = useState<string | undefined>(
    undefined,
  );
  const [unlocking, setUnlocking] = useState(false);
  const [unlockError, setUnlockError] = useState<string | null>(null);
  const passwordInputRef = useRef<HTMLInputElement>(null);

  const [previewUrl, setPreviewUrl] = useState<string | null>(null);
  const [textContent, setTextContent] = useState<string | null>(null);
  const [loading, setLoading] = useState(true);
  const [downloading, setDownloading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const loadPreviewForFile = useCallback(
    async (target: PublicShareFile, sharePassword?: string) => {
      const kind = getPreviewKind(target.mimeType, target.name);
      const dl = await getPublicShareDownloadUrl(
        token,
        "inline",
        sharePassword,
      );
      setPreviewUrl(dl.url);
      if (kind === "text") {
        try {
          const textRes = await fetch(dl.url);
          if (textRes.ok) {
            const raw = await textRes.text();
            setTextContent(
              raw.length > 200_000
                ? `${raw.slice(0, 200_000)}\n\n... (truncated for preview)`
                : raw,
            );
          }
        } catch {
          // Fallback to download button
        }
      }
    },
    [token],
  );

  useEffect(() => {
    let cancelled = false;
    setLoading(true);
    setError(null);

    getPublicShare(token)
      .then(async (res) => {
        if (cancelled) return;
        setFile(res.file);
        if (!res.file.hasPassword) {
          setUnlocked(true);
          const kind = getPreviewKind(res.file.mimeType, res.file.name);
          if (kind !== "none") {
            await loadPreviewForFile(res.file);
          }
        }
      })
      .catch((err) => {
        if (!cancelled) {
          setError(
            err instanceof Error
              ? err.message
              : "This shared link is invalid or has expired.",
          );
        }
      })
      .finally(() => {
        if (!cancelled) {
          setLoading(false);
        }
      });

    return () => {
      cancelled = true;
    };
  }, [token, loadPreviewForFile]);

  async function handleUnlock(e: FormEvent) {
    e.preventDefault();
    if (!file || !password) return;
    setUnlocking(true);
    setUnlockError(null);
    try {
      await loadPreviewForFile(file, password);
      setVerifiedPassword(password);
      setUnlocked(true);
    } catch (err) {
      setPassword("");
      setUnlockError(
        err instanceof Error ? err.message : "Incorrect password.",
      );
      requestAnimationFrame(() => passwordInputRef.current?.focus());
    } finally {
      setUnlocking(false);
    }
  }

  async function handleDownload() {
    if (!file) return;
    setDownloading(true);
    try {
      const res = await getPublicShareDownloadUrl(
        token,
        "attachment",
        verifiedPassword,
      );
      const link = document.createElement("a");
      link.href = res.url;
      link.download = file.name;
      link.rel = "noopener noreferrer";
      document.body.appendChild(link);
      link.click();
      link.remove();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not download shared file.",
      );
    } finally {
      setDownloading(false);
    }
  }

  if (loading) {
    return (
      <Card className="w-full max-w-2xl">
        <CardContent className="flex items-center justify-center gap-2 py-16 text-sm text-muted-foreground">
          <Loader2 className="size-4 animate-spin" />
          Loading shared file...
        </CardContent>
      </Card>
    );
  }

  if (error || !file) {
    return (
      <Card className="w-full max-w-md">
        <CardHeader className="text-center">
          <div className="mx-auto mb-2 flex size-10 items-center justify-center rounded-full bg-destructive/10 text-destructive">
            <AlertCircle className="size-5" />
          </div>
          <CardTitle>Link unavailable</CardTitle>
          <CardDescription>
            {error || "This shared file link has expired or been revoked."}
          </CardDescription>
        </CardHeader>
        <CardContent className="flex justify-center">
          <Button asChild variant="outline">
            <Link href="/">Go to CloudDrive</Link>
          </Button>
        </CardContent>
      </Card>
    );
  }

  if (file.hasPassword && !unlocked) {
    return (
      <Card className="w-full max-w-sm">
        <CardHeader className="text-center">
          <div className="mx-auto mb-2 flex size-10 items-center justify-center rounded-full bg-primary/10 text-primary">
            <Lock className="size-5" />
          </div>
          <CardTitle className="truncate text-lg">{file.name}</CardTitle>
          <CardDescription>
            This shared file is password-protected ({formatBytes(file.size)}).
          </CardDescription>
        </CardHeader>
        <CardContent>
          <form onSubmit={handleUnlock} className="space-y-4">
            <Field>
              <FieldLabel htmlFor="unlock-share-password">Password</FieldLabel>
              <Input
                ref={passwordInputRef}
                id="unlock-share-password"
                type="password"
                placeholder="Enter share password"
                value={password}
                onChange={(e) => setPassword(e.target.value)}
                autoFocus
                required
              />
            </Field>
            {unlockError && (
              <FieldError className="text-center">{unlockError}</FieldError>
            )}
            <Button
              type="submit"
              className="w-full"
              disabled={unlocking || !password}
            >
              {unlocking && <Loader2 className="animate-spin" />}
              Unlock file
            </Button>
          </form>
        </CardContent>
      </Card>
    );
  }

  const kind = getPreviewKind(file.mimeType, file.name);

  return (
    <Card className="w-full max-w-3xl">
      <CardHeader>
        <div className="flex flex-wrap items-start justify-between gap-4">
          <div className="min-w-0 space-y-1">
            <CardTitle className="truncate text-lg">{file.name}</CardTitle>
            <CardDescription className="flex flex-wrap items-center gap-2">
              <span>{formatBytes(file.size)}</span>
              <span>·</span>
              <span>Updated {formatDate(file.updatedAt)}</span>
              {file.expiresAt && (
                <Badge variant="secondary">
                  <Clock />
                  Expires {formatDate(file.expiresAt)}
                </Badge>
              )}
              {file.hasPassword && (
                <Badge variant="outline">
                  <Lock />
                  Protected
                </Badge>
              )}
            </CardDescription>
          </div>
          <Button
            type="button"
            onClick={() => void handleDownload()}
            disabled={downloading}
          >
            {downloading ? <Loader2 className="animate-spin" /> : <Download />}
            Download
          </Button>
        </div>
      </CardHeader>

      <CardContent>
        <div className="flex min-h-64 max-h-[68vh] items-center justify-center overflow-auto rounded-lg border bg-muted/30 p-3">
          {kind === "image" && previewUrl ? (
            // biome-ignore lint/performance/noImgElement: dynamic short-lived presigned S3 URL
            <img
              src={previewUrl}
              alt={file.name}
              className="max-h-[62vh] max-w-full rounded-md object-contain"
            />
          ) : kind === "pdf" && previewUrl ? (
            <iframe
              src={previewUrl}
              title={file.name}
              className="h-[62vh] w-full rounded-md border-0 bg-white"
            />
          ) : kind === "video" && previewUrl ? (
            // biome-ignore lint/a11y/useMediaCaption: shared user video preview
            <video
              src={previewUrl}
              controls
              className="max-h-[62vh] max-w-full rounded-md"
            />
          ) : kind === "audio" && previewUrl ? (
            // biome-ignore lint/a11y/useMediaCaption: shared user audio preview
            <audio src={previewUrl} controls className="w-full max-w-md" />
          ) : kind === "text" && textContent !== null ? (
            <pre className="h-[58vh] w-full overflow-auto rounded-md bg-background p-4 font-mono text-xs whitespace-pre-wrap">
              {textContent}
            </pre>
          ) : (
            <div className="flex flex-col items-center gap-3 py-10 text-center">
              <FileText className="size-10 text-muted-foreground" />
              <div className="space-y-1">
                <p className="text-sm font-medium">Ready to download</p>
                <p className="text-xs text-muted-foreground">
                  {file.mimeType || "Binary file"}
                </p>
              </div>
            </div>
          )}
        </div>
      </CardContent>
    </Card>
  );
}
