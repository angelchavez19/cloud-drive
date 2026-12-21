"use client";

import {
  Check,
  Copy,
  Folder,
  KeyRound,
  Link2,
  Loader2,
  ShieldCheck,
  Trash2,
} from "lucide-react";
import { type FormEvent, useCallback, useEffect, useState } from "react";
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
import {
  type AuthUser,
  changePassword,
  getOAuthSetPasswordUrl,
} from "@/lib/api";
import {
  createShareLink,
  type DriveItem,
  formatDate,
  listDriveFolders,
  listItemShares,
  revokeShareLink,
  type ShareLink,
} from "@/lib/drive-api";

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

export function ShareDialog({
  item,
  onOpenChange,
}: {
  item: DriveItem | null;
  onOpenChange: (open: boolean) => void;
}) {
  const [shares, setShares] = useState<ShareLink[]>([]);
  const [loading, setLoading] = useState(false);
  const [creating, setCreating] = useState(false);
  const [expiresInHours, setExpiresInHours] = useState<number>(168);
  const [copiedToken, setCopiedToken] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);

  const loadShares = useCallback(async (itemId: string) => {
    setLoading(true);
    setError(null);
    try {
      const res = await listItemShares(itemId);
      setShares(res.shares);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not load share links.",
      );
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (item) {
      void loadShares(item.id);
    } else {
      setShares([]);
      setCopiedToken(null);
      setError(null);
    }
  }, [item, loadShares]);

  async function handleCreate() {
    if (!item) return;
    setCreating(true);
    setError(null);
    try {
      const res = await createShareLink(item.id, expiresInHours);
      setShares((prev) => [res.share, ...prev]);
      await copyToClipboard(res.share.token, res.share.url);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not create share link.",
      );
    } finally {
      setCreating(false);
    }
  }

  async function handleRevoke(token: string) {
    setError(null);
    try {
      await revokeShareLink(token);
      setShares((prev) => prev.filter((s) => s.token !== token));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not revoke share link.",
      );
    }
  }

  async function copyToClipboard(token: string, url: string) {
    try {
      await navigator.clipboard.writeText(url);
      setCopiedToken(token);
      setTimeout(() => {
        setCopiedToken((curr) => (curr === token ? null : curr));
      }, 2000);
    } catch {
      // Clipboard API unavailable in some non-HTTPS contexts
    }
  }

  return (
    <Dialog open={Boolean(item)} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <Link2 className="size-4 text-primary" />
            Share &ldquo;{item?.name}&rdquo;
          </DialogTitle>
          <DialogDescription>
            Anyone with an active link can preview or download this file.
          </DialogDescription>
        </DialogHeader>

        <div className="space-y-4">
          <div className="flex items-end gap-2">
            <div className="flex-1 space-y-1.5">
              <label
                htmlFor="share-expiry"
                className="text-xs font-medium text-muted-foreground"
              >
                Link expiration
              </label>
              <select
                id="share-expiry"
                value={expiresInHours}
                onChange={(e) => setExpiresInHours(Number(e.target.value))}
                className="flex h-8 w-full rounded-lg border border-input bg-background px-2.5 text-sm outline-none focus-visible:border-ring"
              >
                <option value={24}>24 hours</option>
                <option value={168}>7 days</option>
                <option value={720}>30 days</option>
                <option value={0}>Never expires</option>
              </select>
            </div>
            <Button
              type="button"
              size="sm"
              onClick={() => void handleCreate()}
              disabled={creating}
            >
              {creating && <Loader2 className="animate-spin" />}
              Create link
            </Button>
          </div>

          {error && <FieldError>{error}</FieldError>}

          <div className="space-y-2">
            <p className="text-xs font-medium text-muted-foreground">
              Active links ({shares.length})
            </p>
            {loading ? (
              <div className="flex justify-center py-4 text-muted-foreground">
                <Loader2 className="size-4 animate-spin" />
              </div>
            ) : shares.length === 0 ? (
              <p className="rounded-lg border border-dashed py-4 text-center text-xs text-muted-foreground">
                No active share links yet.
              </p>
            ) : (
              <div className="max-h-48 space-y-2 overflow-y-auto">
                {shares.map((share) => (
                  <div
                    key={share.token}
                    className="flex items-center justify-between gap-2 rounded-lg border p-2 text-xs"
                  >
                    <div className="min-w-0 flex-1 space-y-0.5">
                      <p className="truncate font-mono text-[11px]">
                        {share.url}
                      </p>
                      <p className="text-muted-foreground">
                        {share.expiresAt
                          ? `Expires ${formatDate(share.expiresAt)}`
                          : "No expiration"}
                      </p>
                    </div>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label="Copy link"
                      onClick={() =>
                        void copyToClipboard(share.token, share.url)
                      }
                    >
                      {copiedToken === share.token ? (
                        <Check className="size-3.5 text-emerald-600" />
                      ) : (
                        <Copy className="size-3.5" />
                      )}
                    </Button>
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label="Revoke link"
                      onClick={() => void handleRevoke(share.token)}
                    >
                      <Trash2 className="size-3.5 text-destructive" />
                    </Button>
                  </div>
                ))}
              </div>
            )}
          </div>
        </div>

        <DialogFooter showCloseButton />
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
  const [currentPassword, setCurrentPassword] = useState("");
  const [newPassword, setNewPassword] = useState("");
  const [confirmPassword, setConfirmPassword] = useState("");
  const [saving, setSaving] = useState(false);
  const [pwError, setPwError] = useState<string | null>(null);
  const [pwSuccess, setPwSuccess] = useState<string | null>(null);

  useEffect(() => {
    if (!open) {
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
      setPwError(null);
      setPwSuccess(null);
    }
  }, [open]);

  const providers =
    user.providers && user.providers.length > 0
      ? user.providers
      : user.hasPassword
        ? ["password"]
        : ["Google"];

  async function handleChangePassword(e: FormEvent) {
    e.preventDefault();
    setPwError(null);
    setPwSuccess(null);
    if (newPassword !== confirmPassword) {
      setPwError("New passwords do not match.");
      return;
    }
    setSaving(true);
    try {
      const res = await changePassword({ currentPassword, newPassword });
      setPwSuccess(res.message);
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
    } catch (err) {
      setPwError(
        err instanceof Error ? err.message : "Could not change password.",
      );
    } finally {
      setSaving(false);
    }
  }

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
            <form
              onSubmit={handleChangePassword}
              className="space-y-3 rounded-lg border p-3"
            >
              <p className="text-xs font-medium">Change password</p>
              <Field>
                <FieldLabel htmlFor="change-current-pw">
                  Current password
                </FieldLabel>
                <Input
                  id="change-current-pw"
                  type="password"
                  autoComplete="current-password"
                  value={currentPassword}
                  onChange={(e) => setCurrentPassword(e.target.value)}
                  required
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="change-new-pw">New password</FieldLabel>
                <Input
                  id="change-new-pw"
                  type="password"
                  autoComplete="new-password"
                  placeholder="8+ chars, upper, lower, digit"
                  value={newPassword}
                  onChange={(e) => setNewPassword(e.target.value)}
                  required
                />
              </Field>
              <Field>
                <FieldLabel htmlFor="change-confirm-pw">
                  Confirm new password
                </FieldLabel>
                <Input
                  id="change-confirm-pw"
                  type="password"
                  autoComplete="new-password"
                  value={confirmPassword}
                  onChange={(e) => setConfirmPassword(e.target.value)}
                  required
                />
              </Field>
              {pwError && <FieldError>{pwError}</FieldError>}
              {pwSuccess && (
                <p className="text-xs text-emerald-600 dark:text-emerald-400">
                  {pwSuccess}
                </p>
              )}
              <Button
                type="submit"
                size="sm"
                className="w-full"
                disabled={saving}
              >
                {saving && <Loader2 className="animate-spin" />}
                Update password
              </Button>
            </form>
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
