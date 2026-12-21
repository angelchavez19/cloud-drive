"use client";

import { Download, FileText, Loader2 } from "lucide-react";
import { useEffect, useState } from "react";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import {
  type DriveItem,
  formatBytes,
  formatDate,
  getFileDownloadUrl,
  getPreviewKind,
  getSharedFileDownloadUrl,
} from "@/lib/drive-api";

export function FilePreviewDialog({
  item,
  sharedOwnerSub,
  onOpenChange,
  onDownload,
}: {
  item: DriveItem | null;
  sharedOwnerSub?: string;
  onOpenChange: (open: boolean) => void;
  onDownload: (item: DriveItem) => void;
}) {
  const [url, setUrl] = useState<string | null>(null);
  const [textContent, setTextContent] = useState<string | null>(null);
  const [loading, setLoading] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const kind = item ? getPreviewKind(item.mimeType, item.name) : "none";

  useEffect(() => {
    if (!item) {
      setUrl(null);
      setTextContent(null);
      setError(null);
      return;
    }

    let cancelled = false;
    setLoading(true);
    setError(null);
    setUrl(null);
    setTextContent(null);

    const fetchUrl = sharedOwnerSub
      ? getSharedFileDownloadUrl(sharedOwnerSub, item.id, "inline")
      : getFileDownloadUrl(item.id, "inline");

    fetchUrl
      .then(async (res) => {
        if (cancelled) return;
        setUrl(res.url);
        if (getPreviewKind(item.mimeType, item.name) === "text") {
          try {
            const textRes = await fetch(res.url);
            if (!textRes.ok) {
              throw new Error("Could not load file preview.");
            }
            const raw = await textRes.text();
            if (!cancelled) {
              setTextContent(
                raw.length > 200_000
                  ? `${raw.slice(0, 200_000)}\n\n... (truncated for preview)`
                  : raw,
              );
            }
          } catch {
            if (!cancelled) {
              setError(
                "Inline text preview unavailable. Download the file to view it.",
              );
            }
          }
        }
      })
      .catch((err) => {
        if (!cancelled) {
          setError(
            err instanceof Error ? err.message : "Could not load file preview.",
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
  }, [item, sharedOwnerSub]);

  return (
    <Dialog open={Boolean(item)} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <div className="flex items-start justify-between gap-4 pr-8">
            <div className="min-w-0">
              <DialogTitle className="truncate">{item?.name}</DialogTitle>
              <DialogDescription>
                {item
                  ? `${formatBytes(item.size)} · Updated ${formatDate(item.updatedAt)}`
                  : ""}
              </DialogDescription>
            </div>
            {item && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => onDownload(item)}
              >
                <Download />
                Download
              </Button>
            )}
          </div>
        </DialogHeader>

        <div className="flex min-h-64 max-h-[70vh] items-center justify-center overflow-auto rounded-lg border bg-muted/30 p-3">
          {loading ? (
            <div className="flex items-center gap-2 text-sm text-muted-foreground">
              <Loader2 className="size-4 animate-spin" />
              Loading preview...
            </div>
          ) : error ? (
            <p className="text-center text-sm text-muted-foreground">{error}</p>
          ) : kind === "image" && url ? (
            // biome-ignore lint/performance/noImgElement: presigned S3 URLs are dynamic and short-lived
            <img
              src={url}
              alt={item?.name || "Preview"}
              className="max-h-[65vh] max-w-full rounded-md object-contain"
            />
          ) : kind === "pdf" && url ? (
            <iframe
              src={url}
              title={item?.name || "PDF Preview"}
              className="h-[65vh] w-full rounded-md border-0 bg-white"
            />
          ) : kind === "video" && url ? (
            // biome-ignore lint/a11y/useMediaCaption: user-uploaded personal video preview
            <video
              src={url}
              controls
              className="max-h-[65vh] max-w-full rounded-md"
            />
          ) : kind === "audio" && url ? (
            // biome-ignore lint/a11y/useMediaCaption: user-uploaded personal audio preview
            <audio src={url} controls className="w-full max-w-md" />
          ) : kind === "text" && textContent !== null ? (
            <pre className="h-[60vh] w-full overflow-auto rounded-md bg-background p-4 font-mono text-xs whitespace-pre-wrap">
              {textContent}
            </pre>
          ) : (
            <div className="flex flex-col items-center gap-3 py-10 text-center">
              <FileText className="size-10 text-muted-foreground" />
              <div className="space-y-1">
                <p className="text-sm font-medium">
                  No inline preview available
                </p>
                <p className="text-xs text-muted-foreground">
                  {item?.mimeType || "Binary file"}
                </p>
              </div>
              {item && (
                <Button
                  type="button"
                  size="sm"
                  onClick={() => onDownload(item)}
                >
                  <Download />
                  Download file
                </Button>
              )}
            </div>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}
