"use client";

import {
  Check,
  Copy,
  Download,
  Folder,
  History,
  KeyRound,
  Link2,
  Loader2,
  Lock,
  RotateCcw,
  ShieldCheck,
  Smartphone,
  Trash2,
  Upload,
  UserPlus,
  Users,
} from "lucide-react";
import QRCode from "qrcode";
import {
  type ChangeEvent,
  type FormEvent,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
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
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import {
  type AuthUser,
  changePassword,
  disableMfa,
  getOAuthSetPasswordUrl,
  startMfaSetup,
  verifyMfaSetup,
} from "@/lib/api";
import {
  type CollaboratorGrant,
  completeFileVersionUpload,
  createShareLink,
  type DriveItem,
  type FileVersion,
  formatBytes,
  formatDate,
  getFileVersionDownloadUrl,
  grantCollaborator,
  initFileVersionUpload,
  listDriveFolders,
  listFileVersions,
  listItemCollaborators,
  listItemShares,
  restoreFileVersion,
  revokeCollaborator,
  revokeShareLink,
  type ShareLink,
  uploadToPresignedUrl,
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
  const [collaborators, setCollaborators] = useState<CollaboratorGrant[]>([]);
  const [loading, setLoading] = useState(false);

  // Public link state
  const [creatingLink, setCreatingLink] = useState(false);
  const [expiresInHours, setExpiresInHours] = useState<number>(168);
  const [linkPassword, setLinkPassword] = useState("");
  const [copiedToken, setCopiedToken] = useState<string | null>(null);

  // People sharing state
  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteRole, setInviteRole] = useState<"viewer" | "editor">("viewer");
  const [inviting, setInviting] = useState(false);

  const [error, setError] = useState<string | null>(null);

  const loadAll = useCallback(async (target: DriveItem) => {
    setLoading(true);
    setError(null);
    try {
      if (target.type === "FOLDER") {
        const collabsRes = await listItemCollaborators(target.id);
        setShares([]);
        setCollaborators(collabsRes.collaborators);
      } else {
        const [sharesRes, collabsRes] = await Promise.all([
          listItemShares(target.id),
          listItemCollaborators(target.id),
        ]);
        setShares(sharesRes.shares);
        setCollaborators(collabsRes.collaborators);
      }
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not load sharing settings.",
      );
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (item) {
      void loadAll(item);
    } else {
      setShares([]);
      setCollaborators([]);
      setLinkPassword("");
      setInviteEmail("");
      setCopiedToken(null);
      setError(null);
    }
  }, [item, loadAll]);

  async function handleCreateLink() {
    if (!item) return;
    setCreatingLink(true);
    setError(null);
    try {
      const res = await createShareLink(
        item.id,
        expiresInHours,
        linkPassword.trim() || undefined,
      );
      setShares((prev) => [res.share, ...prev]);
      setLinkPassword("");
      await copyToClipboard(res.share.token, res.share.url);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not create share link.",
      );
    } finally {
      setCreatingLink(false);
    }
  }

  async function handleRevokeLink(token: string) {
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

  async function handleInvite(e: FormEvent) {
    e.preventDefault();
    if (!item || !inviteEmail.trim()) return;
    setInviting(true);
    setError(null);
    try {
      const res = await grantCollaborator(
        item.id,
        inviteEmail.trim(),
        inviteRole,
      );
      setCollaborators((prev) => {
        const filtered = prev.filter((c) => c.email !== res.collaborator.email);
        return [res.collaborator, ...filtered];
      });
      setInviteEmail("");
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not share with user.",
      );
    } finally {
      setInviting(false);
    }
  }

  async function handleRevokeCollaborator(email: string) {
    if (!item) return;
    setError(null);
    try {
      await revokeCollaborator(item.id, email);
      setCollaborators((prev) => prev.filter((c) => c.email !== email));
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not remove collaborator.",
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
            {item?.type === "FOLDER" ? (
              <Users className="size-4 text-primary" />
            ) : (
              <Link2 className="size-4 text-primary" />
            )}
            Share &ldquo;{item?.name}&rdquo;
          </DialogTitle>
          <DialogDescription>
            {item?.type === "FOLDER"
              ? "Share this folder and all items inside it with specific people by email."
              : "Share with specific people by email or create a public link."}
          </DialogDescription>
        </DialogHeader>

        <Tabs defaultValue="people" className="gap-4">
          {item?.type !== "FOLDER" && (
            <TabsList className="grid w-full grid-cols-2">
              <TabsTrigger value="people">
                <Users className="size-3.5" />
                People ({collaborators.length})
              </TabsTrigger>
              <TabsTrigger value="links">
                <Link2 className="size-3.5" />
                Public link ({shares.length})
              </TabsTrigger>
            </TabsList>
          )}

          <TabsContent value="people" className="space-y-4">
            <form onSubmit={handleInvite} className="space-y-2.5">
              <div className="flex gap-2">
                <Input
                  type="email"
                  placeholder="colleague@example.com"
                  value={inviteEmail}
                  onChange={(e) => setInviteEmail(e.target.value)}
                  required
                />
                <select
                  aria-label="Collaborator role"
                  value={inviteRole}
                  onChange={(e) =>
                    setInviteRole(e.target.value as "viewer" | "editor")
                  }
                  className="h-8 rounded-lg border border-input bg-background px-2 text-xs outline-none focus-visible:border-ring"
                >
                  <option value="viewer">Viewer</option>
                  <option value="editor">Editor</option>
                </select>
              </div>
              <Button
                type="submit"
                size="sm"
                className="w-full"
                disabled={inviting || !inviteEmail.trim()}
              >
                {inviting ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <UserPlus className="size-3.5" />
                )}
                Share with user
              </Button>
            </form>

            {error && <FieldError>{error}</FieldError>}

            <div className="space-y-2">
              <p className="text-xs font-medium text-muted-foreground">
                People with access
              </p>
              {loading ? (
                <div className="flex justify-center py-4 text-muted-foreground">
                  <Loader2 className="size-4 animate-spin" />
                </div>
              ) : collaborators.length === 0 ? (
                <p className="rounded-lg border border-dashed py-4 text-center text-xs text-muted-foreground">
                  Not shared with anyone yet.
                </p>
              ) : (
                <div className="max-h-44 space-y-2 overflow-y-auto">
                  {collaborators.map((collab) => (
                    <div
                      key={collab.email}
                      className="flex items-center justify-between gap-2 rounded-lg border p-2 text-xs"
                    >
                      <div className="min-w-0 flex-1">
                        <p className="truncate font-medium">{collab.email}</p>
                        <p className="text-muted-foreground">
                          {collab.role === "editor"
                            ? "Can view, download & rename"
                            : "Can view & download"}
                        </p>
                      </div>
                      <Badge variant="secondary" className="capitalize">
                        {collab.role}
                      </Badge>
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        aria-label={`Remove ${collab.email}`}
                        onClick={() =>
                          void handleRevokeCollaborator(collab.email)
                        }
                      >
                        <Trash2 className="size-3.5 text-destructive" />
                      </Button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </TabsContent>

          <TabsContent value="links" className="space-y-4">
            <div className="space-y-2.5">
              <div className="flex items-end gap-2">
                <div className="flex-1 space-y-1">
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
                  onClick={() => void handleCreateLink()}
                  disabled={creatingLink}
                >
                  {creatingLink && <Loader2 className="animate-spin" />}
                  Create link
                </Button>
              </div>

              <div className="space-y-1">
                <label
                  htmlFor="share-link-password"
                  className="text-xs font-medium text-muted-foreground"
                >
                  Password protection{" "}
                  <span className="font-normal">(optional, min 4 chars)</span>
                </label>
                <Input
                  id="share-link-password"
                  type="password"
                  placeholder="Leave empty for open link"
                  value={linkPassword}
                  onChange={(e) => setLinkPassword(e.target.value)}
                />
              </div>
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
                <div className="max-h-44 space-y-2 overflow-y-auto">
                  {shares.map((share) => (
                    <div
                      key={share.token}
                      className="flex items-center justify-between gap-2 rounded-lg border p-2 text-xs"
                    >
                      <div className="min-w-0 flex-1 space-y-0.5">
                        <p className="truncate font-mono text-[11px]">
                          {share.url}
                        </p>
                        <div className="flex items-center gap-1.5 text-muted-foreground">
                          <span>
                            {share.expiresAt
                              ? `Expires ${formatDate(share.expiresAt)}`
                              : "No expiration"}
                          </span>
                          {share.hasPassword && (
                            <Badge
                              variant="outline"
                              className="h-4 px-1.5 text-[10px]"
                            >
                              <Lock className="size-2.5" />
                              Password
                            </Badge>
                          )}
                        </div>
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
                        onClick={() => void handleRevokeLink(share.token)}
                      >
                        <Trash2 className="size-3.5 text-destructive" />
                      </Button>
                    </div>
                  ))}
                </div>
              )}
            </div>
          </TabsContent>
        </Tabs>

        <DialogFooter showCloseButton />
      </DialogContent>
    </Dialog>
  );
}

export function VersionHistoryDialog({
  item,
  onOpenChange,
  onUpdated,
}: {
  item: DriveItem | null;
  onOpenChange: (open: boolean) => void;
  onUpdated: () => Promise<void>;
}) {
  const [versions, setVersions] = useState<FileVersion[]>([]);
  const [loading, setLoading] = useState(false);
  const [uploading, setUploading] = useState(false);
  const [restoringId, setRestoringId] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  const fileInputRef = useRef<HTMLInputElement>(null);

  const loadVersions = useCallback(async (itemId: string) => {
    setLoading(true);
    setError(null);
    try {
      const res = await listFileVersions(itemId);
      setVersions(res.versions);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not load version history.",
      );
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (item) {
      void loadVersions(item.id);
    } else {
      setVersions([]);
      setError(null);
    }
  }, [item, loadVersions]);

  async function handleUploadVersion(e: ChangeEvent<HTMLInputElement>) {
    const file = e.target.files?.[0];
    e.target.value = "";
    if (!item || !file) return;

    setUploading(true);
    setError(null);
    try {
      const mimeType = file.type || item.mimeType || "application/octet-stream";
      const init = await initFileVersionUpload(item.id, {
        mimeType,
        size: file.size,
      });
      await uploadToPresignedUrl(init.uploadUrl, file, init.headers);
      await completeFileVersionUpload(item.id, mimeType);
      await Promise.all([loadVersions(item.id), onUpdated()]);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not upload new version.",
      );
    } finally {
      setUploading(false);
    }
  }

  async function handleDownloadVersion(versionId: string) {
    if (!item) return;
    setError(null);
    try {
      const res = await getFileVersionDownloadUrl(
        item.id,
        versionId,
        "attachment",
      );
      const link = document.createElement("a");
      link.href = res.url;
      link.download = item.name;
      link.rel = "noopener noreferrer";
      document.body.appendChild(link);
      link.click();
      link.remove();
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not download version.",
      );
    }
  }

  async function handleRestoreVersion(versionId: string) {
    if (!item) return;
    setRestoringId(versionId);
    setError(null);
    try {
      await restoreFileVersion(item.id, versionId);
      await Promise.all([loadVersions(item.id), onUpdated()]);
    } catch (err) {
      setError(
        err instanceof Error ? err.message : "Could not restore version.",
      );
    } finally {
      setRestoringId(null);
    }
  }

  return (
    <Dialog open={Boolean(item)} onOpenChange={onOpenChange}>
      <DialogContent className="sm:max-w-md">
        <DialogHeader>
          <DialogTitle className="flex items-center gap-2">
            <History className="size-4 text-primary" />
            Version history
          </DialogTitle>
          <DialogDescription>
            {item?.name} — upload a new version or restore an earlier revision.
          </DialogDescription>
        </DialogHeader>

        <input
          ref={fileInputRef}
          type="file"
          className="hidden"
          onChange={(e) => void handleUploadVersion(e)}
        />

        <div className="space-y-3">
          <Button
            type="button"
            size="sm"
            variant="outline"
            className="w-full"
            disabled={uploading}
            onClick={() => fileInputRef.current?.click()}
          >
            {uploading ? (
              <Loader2 className="animate-spin" />
            ) : (
              <Upload className="size-3.5" />
            )}
            Upload new version
          </Button>

          {error && <FieldError>{error}</FieldError>}

          {loading ? (
            <div className="flex justify-center py-6 text-muted-foreground">
              <Loader2 className="size-4 animate-spin" />
            </div>
          ) : versions.length === 0 ? (
            <p className="rounded-lg border border-dashed py-6 text-center text-xs text-muted-foreground">
              No S3 versions recorded yet.
            </p>
          ) : (
            <div className="max-h-64 space-y-2 overflow-y-auto">
              {versions.map((ver, idx) => (
                <div
                  key={ver.versionId}
                  className="flex items-center justify-between gap-2 rounded-lg border p-2.5 text-xs"
                >
                  <div className="min-w-0 flex-1 space-y-0.5">
                    <div className="flex items-center gap-1.5">
                      <span className="font-medium">
                        Version {versions.length - idx}
                      </span>
                      {ver.isLatest && (
                        <Badge variant="secondary" className="h-4 text-[10px]">
                          Current
                        </Badge>
                      )}
                    </div>
                    <p className="text-muted-foreground">
                      {formatDate(ver.lastModified)} · {formatBytes(ver.size)}
                    </p>
                  </div>
                  <div className="flex items-center gap-1">
                    <Button
                      type="button"
                      variant="ghost"
                      size="icon-sm"
                      aria-label={`Download version ${versions.length - idx}`}
                      onClick={() => void handleDownloadVersion(ver.versionId)}
                    >
                      <Download className="size-3.5" />
                    </Button>
                    {!ver.isLatest && (
                      <Button
                        type="button"
                        variant="ghost"
                        size="icon-sm"
                        aria-label={`Restore version ${versions.length - idx}`}
                        disabled={restoringId === ver.versionId}
                        onClick={() => void handleRestoreVersion(ver.versionId)}
                      >
                        {restoringId === ver.versionId ? (
                          <Loader2 className="size-3.5 animate-spin" />
                        ) : (
                          <RotateCcw className="size-3.5" />
                        )}
                      </Button>
                    )}
                  </div>
                </div>
              ))}
            </div>
          )}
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

  // TOTP MFA state
  const [mfaEnabled, setMfaEnabled] = useState(Boolean(user.mfaEnabled));
  const [mfaStep, setMfaStep] = useState<"idle" | "setup" | "disable">("idle");
  const [mfaSecret, setMfaSecret] = useState("");
  const [mfaQrDataUrl, setMfaQrDataUrl] = useState("");
  const [mfaCode, setMfaCode] = useState("");
  const [mfaDisablePassword, setMfaDisablePassword] = useState("");
  const [mfaBusy, setMfaBusy] = useState(false);
  const [mfaError, setMfaError] = useState<string | null>(null);
  const [mfaSuccess, setMfaSuccess] = useState<string | null>(null);
  const [copiedSecret, setCopiedSecret] = useState(false);

  useEffect(() => {
    setMfaEnabled(Boolean(user.mfaEnabled));
  }, [user.mfaEnabled]);

  useEffect(() => {
    if (!open) {
      setCurrentPassword("");
      setNewPassword("");
      setConfirmPassword("");
      setPwError(null);
      setPwSuccess(null);
      setMfaStep("idle");
      setMfaSecret("");
      setMfaQrDataUrl("");
      setMfaCode("");
      setMfaDisablePassword("");
      setMfaError(null);
      setMfaSuccess(null);
      setCopiedSecret(false);
    }
  }, [open]);

  async function handleStartMfaSetup() {
    setMfaBusy(true);
    setMfaError(null);
    setMfaSuccess(null);
    try {
      const res = await startMfaSetup();
      const qr = await QRCode.toDataURL(res.otpauthUrl, {
        width: 180,
        margin: 1,
      });
      setMfaSecret(res.secretCode);
      setMfaQrDataUrl(qr);
      setMfaCode("");
      setMfaStep("setup");
    } catch (err) {
      setMfaError(
        err instanceof Error ? err.message : "Could not start MFA setup.",
      );
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleConfirmMfaSetup(e: FormEvent) {
    e.preventDefault();
    setMfaBusy(true);
    setMfaError(null);
    try {
      const res = await verifyMfaSetup(mfaCode.trim());
      setMfaEnabled(res.mfaEnabled);
      setMfaStep("idle");
      setMfaSecret("");
      setMfaQrDataUrl("");
      setMfaCode("");
      setMfaSuccess(res.message);
    } catch (err) {
      setMfaError(
        err instanceof Error ? err.message : "Could not verify code.",
      );
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleDisableMfa(e: FormEvent) {
    e.preventDefault();
    setMfaBusy(true);
    setMfaError(null);
    try {
      const res = await disableMfa({
        currentPassword: mfaDisablePassword || undefined,
        code: mfaCode.trim() || undefined,
      });
      setMfaEnabled(res.mfaEnabled);
      setMfaStep("idle");
      setMfaDisablePassword("");
      setMfaCode("");
      setMfaSuccess(res.message);
    } catch (err) {
      setMfaError(
        err instanceof Error ? err.message : "Could not disable MFA.",
      );
    } finally {
      setMfaBusy(false);
    }
  }

  async function handleCopySecret() {
    if (!mfaSecret) return;
    try {
      await navigator.clipboard.writeText(mfaSecret);
      setCopiedSecret(true);
      setTimeout(() => setCopiedSecret(false), 2000);
    } catch {
      // Clipboard unavailable
    }
  }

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
              {mfaEnabled && (
                <Badge
                  variant="outline"
                  className="border-emerald-500/40 text-emerald-700 dark:text-emerald-400"
                >
                  <Smartphone className="size-3" />
                  MFA Enabled
                </Badge>
              )}
            </div>
          </div>

          <div className="space-y-3 rounded-lg border p-3">
            <div className="flex items-center justify-between gap-2">
              <div className="space-y-0.5">
                <p className="text-xs font-medium">
                  Two-factor authentication (TOTP)
                </p>
                <p className="text-[11px] text-muted-foreground">
                  Protect sign-ins with Google Authenticator, Authy, or
                  1Password.
                </p>
              </div>
              <Badge variant={mfaEnabled ? "secondary" : "outline"}>
                {mfaEnabled ? "Enabled" : "Off"}
              </Badge>
            </div>

            {mfaError && <FieldError>{mfaError}</FieldError>}
            {mfaSuccess && (
              <p className="text-xs text-emerald-600 dark:text-emerald-400">
                {mfaSuccess}
              </p>
            )}

            {mfaStep === "idle" && !mfaEnabled && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="w-full"
                disabled={mfaBusy}
                onClick={() => void handleStartMfaSetup()}
              >
                {mfaBusy ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <Smartphone className="size-3.5" />
                )}
                Enable authenticator app
              </Button>
            )}

            {mfaStep === "idle" && mfaEnabled && (
              <Button
                type="button"
                size="sm"
                variant="outline"
                className="w-full"
                onClick={() => {
                  setMfaStep("disable");
                  setMfaError(null);
                  setMfaSuccess(null);
                }}
              >
                Disable two-factor authentication
              </Button>
            )}

            {mfaStep === "setup" && (
              <form onSubmit={handleConfirmMfaSetup} className="space-y-3">
                {mfaQrDataUrl && (
                  <div className="flex flex-col items-center gap-2 rounded-lg bg-white p-3">
                    {/* biome-ignore lint/performance/noImgElement: locally generated base64 QR data URL */}
                    <img
                      src={mfaQrDataUrl}
                      alt="Authenticator QR code"
                      className="size-40"
                    />
                  </div>
                )}
                <div className="space-y-1">
                  <p className="text-[11px] text-muted-foreground">
                    Or enter this setup key manually:
                  </p>
                  <div className="flex items-center gap-1.5">
                    <code
                      data-testid="mfa-secret-code"
                      className="flex-1 truncate rounded bg-muted px-2 py-1 font-mono text-[11px]"
                    >
                      {mfaSecret}
                    </code>
                    <Button
                      type="button"
                      size="icon-sm"
                      variant="ghost"
                      aria-label="Copy setup key"
                      onClick={() => void handleCopySecret()}
                    >
                      {copiedSecret ? (
                        <Check className="size-3.5 text-emerald-600" />
                      ) : (
                        <Copy className="size-3.5" />
                      )}
                    </Button>
                  </div>
                </div>
                <Field>
                  <FieldLabel htmlFor="mfa-setup-code">
                    6-digit verification code
                  </FieldLabel>
                  <Input
                    id="mfa-setup-code"
                    type="text"
                    inputMode="numeric"
                    autoComplete="one-time-code"
                    maxLength={6}
                    placeholder="123456"
                    value={mfaCode}
                    onChange={(e) =>
                      setMfaCode(e.target.value.replace(/\D/g, "").slice(0, 6))
                    }
                    required
                  />
                </Field>
                <div className="flex gap-2">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="flex-1"
                    onClick={() => setMfaStep("idle")}
                    disabled={mfaBusy}
                  >
                    Cancel
                  </Button>
                  <Button
                    type="submit"
                    size="sm"
                    className="flex-1"
                    disabled={mfaBusy || mfaCode.length !== 6}
                  >
                    {mfaBusy && <Loader2 className="animate-spin" />}
                    Verify &amp; enable
                  </Button>
                </div>
              </form>
            )}

            {mfaStep === "disable" && (
              <form onSubmit={handleDisableMfa} className="space-y-2.5">
                {user.hasPassword && (
                  <Field>
                    <FieldLabel htmlFor="mfa-disable-password">
                      Current password
                    </FieldLabel>
                    <Input
                      id="mfa-disable-password"
                      type="password"
                      autoComplete="current-password"
                      value={mfaDisablePassword}
                      onChange={(e) => setMfaDisablePassword(e.target.value)}
                      required
                    />
                  </Field>
                )}
                <Field>
                  <FieldLabel htmlFor="mfa-disable-code">
                    6-digit authenticator code{" "}
                    <span className="font-normal text-muted-foreground">
                      (optional)
                    </span>
                  </FieldLabel>
                  <Input
                    id="mfa-disable-code"
                    type="text"
                    inputMode="numeric"
                    maxLength={6}
                    placeholder="123456"
                    value={mfaCode}
                    onChange={(e) =>
                      setMfaCode(e.target.value.replace(/\D/g, "").slice(0, 6))
                    }
                  />
                </Field>
                <div className="flex gap-2">
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    className="flex-1"
                    onClick={() => setMfaStep("idle")}
                    disabled={mfaBusy}
                  >
                    Cancel
                  </Button>
                  <Button
                    type="submit"
                    size="sm"
                    variant="destructive"
                    className="flex-1"
                    disabled={mfaBusy}
                  >
                    {mfaBusy && <Loader2 className="animate-spin" />}
                    Disable MFA
                  </Button>
                </div>
              </form>
            )}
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
