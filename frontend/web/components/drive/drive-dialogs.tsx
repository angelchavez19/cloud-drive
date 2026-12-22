"use client";

import {
  Check,
  Copy,
  Download,
  Folder,
  History,
  Link2,
  Loader2,
  Lock,
  Mail,
  RotateCcw,
  Trash2,
  Upload,
  UserPlus,
  Users,
} from "lucide-react";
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
import { Checkbox } from "@/components/ui/checkbox";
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
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
} from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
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
import {
  PREF_KEYS,
  parseShareExpiryPref,
  readClientPreference,
  saveViewPreference,
} from "@/lib/preferences";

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
  items,
  onOpenChange,
  onMove,
}: {
  items: DriveItem[];
  onOpenChange: (open: boolean) => void;
  onMove: (
    items: DriveItem[],
    destinationFolderId: string,
    destinationName: string,
  ) => Promise<void>;
}) {
  const [folders, setFolders] = useState<DriveItem[]>([]);
  const [loading, setLoading] = useState(false);
  const [selectedId, setSelectedId] = useState("root");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const open = items.length > 0;
  const firstParentId = items[0]?.parentId || "root";

  useEffect(() => {
    if (!open) return;
    setSelectedId(firstParentId);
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
  }, [open, firstParentId]);

  // Exclude selected folders and any direct/nested children to avoid circular moves.
  const excludedIds = new Set<string>();
  for (const item of items) {
    if (item.type === "FOLDER") {
      excludedIds.add(item.id);
    }
  }
  if (excludedIds.size > 0) {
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

  // Order folders as a depth-first tree under "root" so nested folders render indented under their parent.
  const folderTree = (() => {
    const byId = new Map(availableFolders.map((f) => [f.id, f]));
    const childrenByParent = new Map<string, DriveItem[]>();
    for (const folder of availableFolders) {
      const parentKey =
        folder.parentId && byId.has(folder.parentId) ? folder.parentId : "root";
      const list = childrenByParent.get(parentKey) ?? [];
      list.push(folder);
      childrenByParent.set(parentKey, list);
    }
    for (const list of childrenByParent.values()) {
      list.sort((a, b) => a.name.localeCompare(b.name));
    }

    const ordered: { folder: DriveItem; depth: number; path: string }[] = [];
    const visited = new Set<string>();
    const visit = (parentId: string, depth: number, parentPath: string) => {
      const children = childrenByParent.get(parentId) ?? [];
      for (const child of children) {
        if (visited.has(child.id)) continue;
        visited.add(child.id);
        const path = `${parentPath} / ${child.name}`;
        ordered.push({ folder: child, depth, path });
        visit(child.id, depth + 1, path);
      }
    };
    visit("root", 1, "My Drive");
    return ordered;
  })();

  async function handleSubmit() {
    if (items.length === 0) return;
    setSubmitting(true);
    setError(null);
    try {
      const destName =
        selectedId === "root"
          ? "My Drive"
          : (folders.find((f) => f.id === selectedId)?.name ?? "folder");
      await onMove(items, selectedId, destName);
      onOpenChange(false);
    } catch (err) {
      setError(err instanceof Error ? err.message : "Could not move item.");
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent>
        <DialogHeader>
          <DialogTitle>
            {items.length === 1
              ? `Move "${items[0]?.name}"`
              : `Move ${items.length} items`}
          </DialogTitle>
          <DialogDescription>Choose a destination folder.</DialogDescription>
        </DialogHeader>

        <div className="max-h-60 space-y-0.5 overflow-y-auto rounded-lg border p-1.5">
          {loading ? (
            <div className="flex items-center justify-center py-6 text-muted-foreground">
              <Loader2 className="size-4 animate-spin" />
            </div>
          ) : (
            <>
              <button
                type="button"
                onClick={() => setSelectedId("root")}
                className={`flex w-full items-center rounded-md px-2.5 py-2 text-left text-sm transition-colors ${
                  selectedId === "root"
                    ? "bg-primary/10 font-medium text-primary"
                    : "hover:bg-muted"
                }`}
              >
                <Folder className="mr-2 size-4 shrink-0" />
                <span className="truncate">My Drive (Root)</span>
              </button>
              {folderTree.map(({ folder, depth, path }) => (
                <button
                  key={folder.id}
                  type="button"
                  title={path}
                  data-depth={depth}
                  onClick={() => setSelectedId(folder.id)}
                  className={`flex w-full items-center rounded-md px-2.5 py-2 text-left text-sm transition-colors ${
                    selectedId === folder.id
                      ? "bg-primary/10 font-medium text-primary"
                      : "hover:bg-muted"
                  }`}
                >
                  <span
                    aria-hidden="true"
                    className="flex shrink-0 items-center"
                  >
                    {Array.from({ length: depth }, (_, level) => (
                      <span
                        key={`${folder.id}-lvl-${level}`}
                        className="ml-[7px] h-5 w-[17px] shrink-0 border-l border-border/70"
                      />
                    ))}
                  </span>
                  <Folder className="mr-2 size-4 shrink-0" />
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
              submitting ||
              loading ||
              items.length === 0 ||
              items.every((it) => (it.parentId || "root") === selectedId)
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
  const [linkNotice, setLinkNotice] = useState<string | null>(null);
  const copyTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);
  const noticeTimerRef = useRef<ReturnType<typeof setTimeout> | null>(null);

  const clearCopyTimers = useCallback(() => {
    if (copyTimerRef.current) {
      clearTimeout(copyTimerRef.current);
      copyTimerRef.current = null;
    }
    if (noticeTimerRef.current) {
      clearTimeout(noticeTimerRef.current);
      noticeTimerRef.current = null;
    }
  }, []);

  useEffect(() => {
    const saved = readClientPreference(PREF_KEYS.shareExpiry);
    if (saved !== null) {
      setExpiresInHours(parseShareExpiryPref(saved));
    }
    return () => clearCopyTimers();
  }, [clearCopyTimers]);

  // People sharing state
  const [inviteEmail, setInviteEmail] = useState("");
  const [inviteRole, setInviteRole] = useState<"viewer" | "editor">("viewer");
  const [notifyByEmail, setNotifyByEmail] = useState(false);
  const [inviteMessage, setInviteMessage] = useState("");
  const [inviteNotice, setInviteNotice] = useState<{
    tone: "success" | "info" | "warning";
    text: string;
  } | null>(null);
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
      clearCopyTimers();
      setShares([]);
      setCollaborators([]);
      setLinkPassword("");
      setInviteEmail("");
      setNotifyByEmail(false);
      setInviteMessage("");
      setInviteNotice(null);
      setCopiedToken(null);
      setLinkNotice(null);
      setError(null);
    }
  }, [item, loadAll, clearCopyTimers]);

  async function handleCreateLink() {
    if (!item) return;
    setCreatingLink(true);
    setError(null);
    clearCopyTimers();
    setCopiedToken(null);
    setLinkNotice(null);
    try {
      const res = await createShareLink(
        item.id,
        expiresInHours,
        linkPassword.trim() || undefined,
      );
      setShares((prev) => [res.share, ...prev]);
      setLinkPassword("");
      try {
        await navigator.clipboard.writeText(res.share.url);
        setLinkNotice("Link created and copied to clipboard.");
        noticeTimerRef.current = setTimeout(() => {
          setLinkNotice(null);
          noticeTimerRef.current = null;
        }, 2500);
      } catch {
        // Clipboard API unavailable in some non-HTTPS contexts
      }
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
      if (copiedToken === token) {
        if (copyTimerRef.current) {
          clearTimeout(copyTimerRef.current);
          copyTimerRef.current = null;
        }
        setCopiedToken(null);
      }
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
    setInviteNotice(null);
    try {
      const res = await grantCollaborator(
        item.id,
        inviteEmail.trim(),
        inviteRole,
        {
          notify: notifyByEmail,
          message: notifyByEmail
            ? inviteMessage.trim() || undefined
            : undefined,
        },
      );
      setCollaborators((prev) => {
        const filtered = prev.filter((c) => c.email !== res.collaborator.email);
        return [res.collaborator, ...filtered];
      });
      setInviteEmail("");
      setInviteMessage("");

      const notif = res.notification;
      if (notif?.requested) {
        if (notif.status === "queued") {
          setInviteNotice({
            tone: "success",
            text: `Shared with ${res.collaborator.email}. Email notification queued for delivery.`,
          });
        } else if (notif.status === "sent") {
          setInviteNotice({
            tone: "success",
            text: `Shared with ${res.collaborator.email} and sent an email notification.`,
          });
        } else if (notif.status === "simulated") {
          setInviteNotice({
            tone: "info",
            text: `Shared with ${res.collaborator.email}. No SES/SMTP email provider is configured, so the notification was logged on the server.`,
          });
        } else {
          setInviteNotice({
            tone: "warning",
            text:
              notif.detail ||
              `Shared with ${res.collaborator.email}, but the email notification could not be sent.`,
          });
        }
      } else {
        setInviteNotice({
          tone: "success",
          text: `Shared with ${res.collaborator.email}.`,
        });
      }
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
      if (copyTimerRef.current) {
        clearTimeout(copyTimerRef.current);
      }
      setCopiedToken(token);
      copyTimerRef.current = setTimeout(() => {
        setCopiedToken((curr) => (curr === token ? null : curr));
        copyTimerRef.current = null;
      }, 2000);
    } catch {
      // Clipboard API unavailable in some non-HTTPS contexts
    }
  }

  return (
    <Dialog open={Boolean(item)} onOpenChange={onOpenChange}>
      <DialogContent className="overflow-x-hidden sm:max-w-md">
        <DialogHeader className="min-w-0 pr-6">
          <DialogTitle className="flex min-w-0 items-center gap-2">
            {item?.type === "FOLDER" ? (
              <Users className="size-4 shrink-0 text-primary" />
            ) : (
              <Link2 className="size-4 shrink-0 text-primary" />
            )}
            <span className="truncate">Share &ldquo;{item?.name}&rdquo;</span>
          </DialogTitle>
          <DialogDescription>
            {item?.type === "FOLDER"
              ? "Share this folder and all items inside it with specific people by email."
              : "Share with specific people by email or create a public link."}
          </DialogDescription>
        </DialogHeader>

        <Tabs defaultValue="people" className="min-w-0 gap-4">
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

          <TabsContent value="people" className="min-w-0 space-y-4">
            <form onSubmit={handleInvite} className="space-y-2.5">
              <div className="flex items-center gap-2">
                <Input
                  type="email"
                  placeholder="colleague@example.com"
                  value={inviteEmail}
                  onChange={(e) => setInviteEmail(e.target.value)}
                  className="min-w-0 flex-1"
                  required
                />
                <Select
                  value={inviteRole}
                  onValueChange={(val) =>
                    setInviteRole(val as "viewer" | "editor")
                  }
                >
                  <SelectTrigger
                    aria-label="Collaborator role"
                    className="w-28 shrink-0"
                  >
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    <SelectItem value="viewer">Viewer</SelectItem>
                    <SelectItem value="editor">Editor</SelectItem>
                  </SelectContent>
                </Select>
              </div>

              <label
                htmlFor="share-notify-email"
                className="flex cursor-pointer items-center gap-2 pt-0.5 text-xs text-muted-foreground select-none"
              >
                <Checkbox
                  id="share-notify-email"
                  checked={notifyByEmail}
                  onCheckedChange={(checked) =>
                    setNotifyByEmail(checked === true)
                  }
                />
                <Mail className="size-3.5 shrink-0" />
                <span>Notify recipient by email with link</span>
              </label>

              {notifyByEmail && (
                <Textarea
                  id="share-notify-message"
                  rows={2}
                  maxLength={500}
                  placeholder="Add an optional note to include in the email..."
                  value={inviteMessage}
                  onChange={(e) => setInviteMessage(e.target.value)}
                  className="resize-none text-xs"
                />
              )}

              <Button
                type="submit"
                className="w-full"
                disabled={inviting || !inviteEmail.trim()}
              >
                {inviting ? (
                  <Loader2 className="animate-spin" />
                ) : (
                  <UserPlus className="size-3.5" />
                )}
                {notifyByEmail ? "Share & send email" : "Share with user"}
              </Button>
            </form>

            {error && <FieldError>{error}</FieldError>}
            {inviteNotice && (
              <p
                className={
                  inviteNotice.tone === "warning"
                    ? "text-xs text-amber-600 dark:text-amber-400"
                    : inviteNotice.tone === "info"
                      ? "text-xs text-muted-foreground"
                      : "text-xs text-emerald-600 dark:text-emerald-400"
                }
              >
                {inviteNotice.text}
              </p>
            )}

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

          <TabsContent value="links" className="min-w-0 space-y-4">
            <div className="space-y-2.5">
              <div className="flex items-end gap-2">
                <div className="min-w-0 flex-1 space-y-1.5">
                  <label
                    htmlFor="share-expiry"
                    className="block text-xs font-medium text-muted-foreground"
                  >
                    Link expiration
                  </label>
                  <Select
                    value={String(expiresInHours)}
                    onValueChange={(val) => {
                      const next = Number(val);
                      setExpiresInHours(next);
                      saveViewPreference(PREF_KEYS.shareExpiry, String(next));
                    }}
                  >
                    <SelectTrigger id="share-expiry" className="w-full">
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      <SelectItem value="24">24 hours</SelectItem>
                      <SelectItem value="168">7 days</SelectItem>
                      <SelectItem value="720">30 days</SelectItem>
                      <SelectItem value="0">Never expires</SelectItem>
                    </SelectContent>
                  </Select>
                </div>
                <Button
                  type="button"
                  onClick={() => void handleCreateLink()}
                  disabled={creatingLink}
                  className="shrink-0"
                >
                  {creatingLink && <Loader2 className="animate-spin" />}
                  Create link
                </Button>
              </div>

              <div className="space-y-1.5">
                <label
                  htmlFor="share-link-password"
                  className="block text-xs font-medium text-muted-foreground"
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
            {linkNotice && (
              <p className="text-xs text-emerald-600 dark:text-emerald-400">
                {linkNotice}
              </p>
            )}

            <div className="min-w-0 space-y-2">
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
                <div className="max-h-44 min-w-0 space-y-2 overflow-y-auto overflow-x-hidden">
                  {shares.map((share) => (
                    <div
                      key={share.token}
                      className="flex w-full min-w-0 items-center gap-2 overflow-hidden rounded-lg border p-2 text-xs"
                    >
                      <div className="min-w-0 flex-1 overflow-hidden space-y-0.5">
                        <p
                          title={share.url}
                          className="truncate font-mono text-[11px]"
                        >
                          {share.url}
                        </p>
                        <div className="flex flex-wrap items-center gap-1.5 text-muted-foreground">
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
                      <div className="flex shrink-0 items-center gap-0.5">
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
