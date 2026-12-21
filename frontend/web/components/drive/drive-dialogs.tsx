"use client";

import { Folder, KeyRound, Loader2, ShieldCheck, Trash2 } from "lucide-react";
import { type FormEvent, useEffect, useState } from "react";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  Dialog,
  DialogContent,
  DialogDescription,
  DialogFooter,
  DialogHeader,
  DialogTitle,
} from "@/components/ui/dialog";
import { Field, FieldError, FieldLabel } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { type AuthUser, getOAuthSetPasswordUrl } from "@/lib/api";
import { type DriveItem, listDriveFolders } from "@/lib/drive-api";

export function NewFolderDialog({
  open,
  onOpenChange,
  onCreate,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onCreate: (name: string) => Promise<void>;
}) {
  const [name, setName] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (open) {
      setName("");
      setError(null);
    }
  }, [open]);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (!name.trim()) return;
    setSubmitting(true);
    setError(null);
    try {
      await onCreate(name.trim());
      onOpenChange(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not create folder.");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>New folder</DialogTitle>
          <DialogDescription>
            Create a folder inside the current location.
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="space-y-4">
          <Field>
            <FieldLabel htmlFor="new-folder-name">Folder name</FieldLabel>
            <Input
              id="new-folder-name"
              placeholder="Untitled folder"
              value={name}
              onChange={(e) => setName(e.target.value)}
              autoFocus
              required
            />
          </Field>
          {error && <FieldError>{error}</FieldError>}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={submitting}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={submitting || !name.trim()}>
              {submitting && <Loader2 className="animate-spin" />}
              Create
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function RenameDialog({
  item,
  onOpenChange,
  onRename,
}: {
  item: DriveItem | null;
  onOpenChange: (open: boolean) => void;
  onRename: (item: DriveItem, newName: string) => Promise<void>;
}) {
  const [name, setName] = useState("");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (item) {
      setName(item.name);
      setError(null);
    }
  }, [item]);

  async function handleSubmit(e: FormEvent) {
    e.preventDefault();
    if (!item || !name.trim()) return;
    setSubmitting(true);
    setError(null);
    try {
      await onRename(item, name.trim());
      onOpenChange(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not rename item.");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog open={Boolean(item)} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Rename</DialogTitle>
          <DialogDescription>
            Enter a new name for {item?.name}.
          </DialogDescription>
        </DialogHeader>
        <form onSubmit={handleSubmit} className="space-y-4">
          <Field>
            <FieldLabel htmlFor="rename-item-input">Name</FieldLabel>
            <Input
              id="rename-item-input"
              value={name}
              onChange={(e) => setName(e.target.value)}
              autoFocus
              required
            />
          </Field>
          {error && <FieldError>{error}</FieldError>}
          <DialogFooter>
            <Button
              type="button"
              variant="outline"
              onClick={() => onOpenChange(false)}
              disabled={submitting}
            >
              Cancel
            </Button>
            <Button type="submit" disabled={submitting || !name.trim()}>
              {submitting && <Loader2 className="animate-spin" />}
              Save
            </Button>
          </DialogFooter>
        </form>
      </DialogContent>
    </Dialog>
  );
}

export function MoveDialog({
  item,
  onOpenChange,
  onMove,
}: {
  item: DriveItem | null;
  onOpenChange: (open: boolean) => void;
  onMove: (item: DriveItem, destinationFolderId: string) => Promise<void>;
}) {
  const [folders, setFolders] = useState<DriveItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [selectedId, setSelectedId] = useState("root");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  useEffect(() => {
    if (!item) return;
    setSelectedId(item.parentId || "root");
    setError(null);
    setLoading(true);
    listDriveFolders()
      .then((res) => setFolders(res.folders))
      .catch((err) =>
        setError(
          err instanceof Error ? err.message : "Could not load folders.",
        ),
      )
      .finally(() => setLoading(false));
  }, [item]);

  // Exclude the folder itself and any direct/nested children to avoid circular moves.
  const excludedIds = new Set<string>();
  if (item?.type === "FOLDER") {
    excludedIds.add(item.id);
    let added = true;
    while (added) {
      added = false;
      for (const f of folders) {
        if (!excludedIds.has(f.id) && excludedIds.has(f.parentId)) {
          excludedIds.add(f.id);
          added = true;
        }
      }
    }
  }
  const availableFolders = folders.filter((f) => !excludedIds.has(f.id));

  async function handleSubmit() {
    if (!item) return;
    setSubmitting(true);
    setError(null);
    try {
      await onMove(item, selectedId);
      onOpenChange(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not move item.");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog open={Boolean(item)} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>Move &ldquo;{item?.name}&rdquo;</DialogTitle>
          <DialogDescription>Choose a destination folder.</DialogDescription>
        </DialogHeader>

        <div className="max-h-60 space-y-1 overflow-y-auto rounded-lg border p-1.5">
          {loading ? (
            <div className="flex items-center justify-center py-6 text-muted-foreground">
              <Loader2 className="size-4 animate-spin" />
            </div>
          ) : (
            <>
              <button
                type="button"
                onClick={() => setSelectedId("root")}
                className={`flex w-full items-center gap-2 rounded-md px-2.5 py-2 text-left text-sm transition-colors ${
                  selectedId === "root"
                    ? "bg-primary/10 font-medium text-primary"
                    : "hover:bg-muted"
                }`}
              >
                <Folder className="size-4 shrink-0" />
                <span>My Drive (Root)</span>
              </button>
              {availableFolders.map((folder) => (
                <button
                  key={folder.id}
                  type="button"
                  onClick={() => setSelectedId(folder.id)}
                  className={`flex w-full items-center gap-2 rounded-md px-2.5 py-2 text-left text-sm transition-colors ${
                    selectedId === folder.id
                      ? "bg-primary/10 font-medium text-primary"
                      : "hover:bg-muted"
                  }`}
                >
                  <Folder className="size-4 shrink-0" />
                  <span className="truncate">{folder.name}</span>
                </button>
              ))}
            </>
          )}
        </div>

        {error && <FieldError>{error}</FieldError>}

        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={submitting}
          >
            Cancel
          </Button>
          <Button
            type="button"
            onClick={handleSubmit}
            disabled={
              submitting || loading || selectedId === (item?.parentId || "root")
            }
          >
            {submitting && <Loader2 className="animate-spin" />}
            Move here
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function ConfirmDeleteDialog({
  open,
  title,
  description,
  confirmLabel,
  onOpenChange,
  onConfirm,
}: {
  open: boolean;
  title: string;
  description: string;
  confirmLabel: string;
  onOpenChange: (open: boolean) => void;
  onConfirm: () => Promise<void>;
}) {
  const [submitting, setSubmitting] = useState(false);

  async function handleConfirm() {
    setSubmitting(true);
    try {
      await onConfirm();
      onOpenChange(false);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Trash2 className="size-4 text-destructive" />
            {title}
          </DialogTitle>
          <DialogDescription>{description}</DialogDescription>
        </DialogHeader>
        <DialogFooter>
          <Button
            type="button"
            variant="outline"
            onClick={() => onOpenChange(false)}
            disabled={submitting}
          >
            Cancel
          </Button>
          <Button
            type="button"
            variant="destructive"
            onClick={handleConfirm}
            disabled={submitting}
          >
            {submitting && <Loader2 className="animate-spin" />}
            {confirmLabel}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

export function AccountSecurityDialog({
  open,
  onOpenChange,
  user,
}: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  user: AuthUser;
}) {
  const providers =
    user.providers && user.providers.length > 0
      ? user.providers
      : user.hasPassword
        ? ["password"]
        : ["Google"];

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <ShieldCheck className="size-4 text-primary" />
            Account security
          </DialogTitle>
          <DialogDescription>{user.email}</DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          <div className="space-y-2">
            <p className="text-xs font-medium text-muted-foreground">
              Active sign-in methods
            </p>
            <div className="flex flex-wrap gap-2">
              {providers.map((provider) => (
                <Badge key={provider} variant="secondary">
                  {provider === "password" ? "Email & Password" : provider}
                </Badge>
              ))}
            </div>
          </div>

          {user.hasPassword ? (
            <p className="rounded-lg bg-muted/60 p-3 text-xs text-muted-foreground">
              Email &amp; password sign-in is enabled. You can sign in using
              either your password or your linked Google account.
            </p>
          ) : (
            <div className="space-y-3 rounded-lg border p-3">
              <p className="text-xs text-muted-foreground">
                You currently sign in with OAuth. To add a password securely,
                re-verify your identity with Google first.
              </p>
              <Button asChild size="sm" className="w-full">
                <a href={getOAuthSetPasswordUrl()}>
                  <KeyRound />
                  Verify with Google &amp; create password
                </a>
              </Button>
            </div>
          )}
        </div>

        <DialogFooter showCloseButton />
      </DialogContent>
    </Dialog>
  );
}
