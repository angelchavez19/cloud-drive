"use client";

import { cn } from "cn";
import {
  AlertCircle,
  CheckCircle2,
  CheckSquare,
  ChevronDown,
  ChevronRight,
  Clock,
  Download,
  Eye,
  File,
  FileAudio,
  FileCode,
  FileImage,
  FileText,
  FileVideo,
  Folder,
  FolderInput,
  FolderOpen,
  FolderPlus,
  HardDrive,
  History,
  KeyRound,
  LayoutGrid,
  Link2,
  List,
  Loader2,
  LogOut,
  MoreVertical,
  Pencil,
  Plus,
  RefreshCw,
  RotateCcw,
  Search,
  ShieldCheck,
  Trash2,
  Upload,
  Users,
  X,
} from "lucide-react";
import Image from "next/image";
import Link from "next/link";
import {
  type ChangeEvent,
  type DragEvent,
  type MouseEvent as ReactMouseEvent,
  useCallback,
  useEffect,
  useRef,
  useState,
} from "react";
import {
  ConfirmDeleteDialog,
  MoveDialog,
  NewFolderDialog,
  RenameDialog,
  ShareDialog,
  VersionHistoryDialog,
} from "@/components/drive/drive-dialogs";
import { FilePreviewDialog } from "@/components/drive/file-preview-dialog";
import { Avatar, AvatarFallback, AvatarImage } from "@/components/ui/avatar";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuLabel,
  ContextMenuSeparator,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Input } from "@/components/ui/input";
import { ModeToggle } from "@/components/ui/mode-toggle";
import { Skeleton } from "@/components/ui/skeleton";
import {
  Table,
  TableBody,
  TableCell,
  TableHead,
  TableHeader,
  TableRow,
} from "@/components/ui/table";
import { type AuthUser, getLogoutUrl, getOAuthSetPasswordUrl } from "@/lib/api";
import {
  type Breadcrumb,
  completeFileUpload,
  createDriveFolder,
  type DriveItem,
  type DriveQuota,
  deleteDriveItemPermanently,
  emptyDriveTrash,
  formatBytes,
  formatDate,
  getDriveQuota,
  getFileDownloadUrl,
  getSharedFileDownloadUrl,
  initFileUpload,
  listDriveItems,
  listSharedFolderItems,
  listSharedWithMe,
  renameSharedFile,
  restoreDriveItem,
  type SharedWithMeItem,
  trashDriveItem,
  UploadCancelledError,
  updateDriveItem,
  uploadFileMultipart,
  uploadToPresignedUrl,
} from "@/lib/drive-api";
import {
  type DriveLayoutPref,
  type DriveNavViewPref,
  PREF_KEYS,
  parseLayoutPref,
  parseNavViewPref,
  readClientPreference,
  saveViewPreference,
} from "@/lib/preferences";

const INTERNAL_DRAG_MIME = "application/x-clouddrive-items";

const NOTICE_MESSAGES: Record<string, string> = {
  password_created:
    "Password created! You can now sign in with either your email & password or Google.",
  password_already_set:
    "This account already has email & password sign-in enabled.",
};

type ContextMenuTarget =
  | { kind: "container" }
  | { kind: "item"; item: DriveItem }
  | { kind: "multi"; items: DriveItem[] }
  | { kind: "shared"; entry: SharedWithMeItem };

interface UploadTask {
  localId: string;
  name: string;
  progress: number;
  status: "uploading" | "done" | "cancelled" | "error";
  multipart?: boolean;
  completedParts?: number;
  totalParts?: number;
  error?: string;
}

function getInitials(name?: string, email?: string): string {
  const source = name || email || "U";
  return source
    .split(/\s+/)
    .slice(0, 2)
    .map((part) => part[0]?.toUpperCase() ?? "")
    .join("");
}

function ItemIcon({
  item,
  className = "size-4",
}: {
  item: DriveItem;
  className?: string;
}) {
  if (item.type === "FOLDER") {
    return (
      <Folder
        className={cn(
          className,
          "fill-amber-500/20 text-amber-600 dark:text-amber-400",
        )}
      />
    );
  }
  const mt = (item.mimeType || "").toLowerCase();
  if (mt.startsWith("image/")) {
    return (
      <FileImage
        className={cn(className, "text-emerald-600 dark:text-emerald-400")}
      />
    );
  }
  if (mt.startsWith("video/")) {
    return (
      <FileVideo
        className={cn(className, "text-purple-600 dark:text-purple-400")}
      />
    );
  }
  if (mt.startsWith("audio/")) {
    return (
      <FileAudio
        className={cn(className, "text-pink-600 dark:text-pink-400")}
      />
    );
  }
  if (mt === "application/pdf") {
    return (
      <FileText className={cn(className, "text-red-600 dark:text-red-400")} />
    );
  }
  if (
    mt.startsWith("text/") ||
    mt === "application/json" ||
    mt === "application/javascript"
  ) {
    return (
      <FileCode className={cn(className, "text-blue-600 dark:text-blue-400")} />
    );
  }
  return <File className={cn(className, "text-muted-foreground")} />;
}

export function DriveWorkspace({
  user,
  initialNotice,
  initialLayout = "list",
  initialNavView = "drive",
  lockInitialNavView = false,
  initialSharedFolder = null,
  initialSharedFile = null,
}: {
  user: AuthUser;
  initialNotice?: string;
  initialLayout?: DriveLayoutPref;
  initialNavView?: DriveNavViewPref;
  lockInitialNavView?: boolean;
  initialSharedFolder?: { ownerSub: string; folderId: string } | null;
  initialSharedFile?: { ownerSub: string; itemId: string } | null;
}) {
  const [navView, setNavViewState] = useState<DriveNavViewPref>(initialNavView);
  const [currentFolderId, setCurrentFolderId] = useState("root");
  const [searchInput, setSearchInput] = useState("");
  const [debouncedSearch, setDebouncedSearch] = useState("");
  const [layout, setLayoutState] = useState<DriveLayoutPref>(initialLayout);

  const setLayout = useCallback((next: DriveLayoutPref) => {
    setLayoutState(next);
    saveViewPreference(PREF_KEYS.layout, next);
  }, []);

  const setNavView = useCallback((next: DriveNavViewPref) => {
    setNavViewState(next);
    saveViewPreference(PREF_KEYS.navView, next);
  }, []);

  // Hydrate from localStorage if cookies were cleared or not yet set.
  useEffect(() => {
    const storedLayout = readClientPreference(PREF_KEYS.layout);
    if (storedLayout) {
      const parsed = parseLayoutPref(storedLayout);
      setLayoutState(parsed);
      saveViewPreference(PREF_KEYS.layout, parsed);
    }
    if (!lockInitialNavView) {
      const storedNav = readClientPreference(PREF_KEYS.navView);
      if (storedNav) {
        const parsed = parseNavViewPref(storedNav);
        setNavViewState(parsed);
        saveViewPreference(PREF_KEYS.navView, parsed);
      }
    }
  }, [lockInitialNavView]);

  const [items, setItems] = useState<DriveItem[]>([]);
  const [sharedItems, setSharedItems] = useState<SharedWithMeItem[]>([]);
  const [sharedFolder, setSharedFolder] = useState<{
    ownerSub: string;
    folderId: string;
  } | null>(initialSharedFolder);
  const handledInitialSharedFileRef = useRef(false);
  const [breadcrumbs, setBreadcrumbs] = useState<Breadcrumb[]>([
    { id: "root", name: "My Drive" },
  ]);
  const [quota, setQuota] = useState<DriveQuota | null>(null);
  const [loading, setLoading] = useState(true);
  const [errorBanner, setErrorBanner] = useState<string | null>(null);
  const [statusBanner, setStatusBanner] = useState<string | null>(
    initialNotice ? (NOTICE_MESSAGES[initialNotice] ?? null) : null,
  );

  // Multi-select
  const [selectedIds, setSelectedIds] = useState<Set<string>>(new Set());
  const lastSelectedIdRef = useRef<string | null>(null);

  // Dialog states
  const [newFolderOpen, setNewFolderOpen] = useState(false);
  const [renameTarget, setRenameTarget] = useState<DriveItem | null>(null);
  const [renameSharedOwner, setRenameSharedOwner] = useState<string | null>(
    null,
  );
  const [moveTargets, setMoveTargets] = useState<DriveItem[]>([]);
  const [shareTarget, setShareTarget] = useState<DriveItem | null>(null);
  const [versionTarget, setVersionTarget] = useState<DriveItem | null>(null);
  const [previewTarget, setPreviewTarget] = useState<DriveItem | null>(null);
  const [previewSharedOwner, setPreviewSharedOwner] = useState<string | null>(
    null,
  );
  const [deleteDialog, setDeleteDialog] = useState<{
    title: string;
    description: string;
    confirmLabel: string;
    onConfirm: () => Promise<void>;
  } | null>(null);

  // Right-click context menu
  const [contextMenuOpen, setContextMenuOpen] = useState(false);
  const [contextMenuTarget, setContextMenuTarget] = useState<ContextMenuTarget>(
    { kind: "container" },
  );

  // Drag & drop (external uploads + internal move to folders/breadcrumbs)
  const [isDragging, setIsDragging] = useState(false);
  const [draggedItemIds, setDraggedItemIds] = useState<string[]>([]);
  const draggedItemIdsRef = useRef<string[]>([]);
  const [dropTargetId, setDropTargetId] = useState<string | null>(null);
  const [uploads, setUploads] = useState<UploadTask[]>([]);
  const [failedThumbIds, setFailedThumbIds] = useState<Set<string>>(new Set());
  const fileInputRef = useRef<HTMLInputElement>(null);
  const uploadControllersRef = useRef<Map<string, AbortController>>(new Map());
  const pendingPollAttemptsRef = useRef(0);

  useEffect(() => {
    const timer = setTimeout(() => {
      setDebouncedSearch(searchInput.trim());
    }, 250);
    return () => clearTimeout(timer);
  }, [searchInput]);

  const loadQuota = useCallback(async () => {
    try {
      const q = await getDriveQuota();
      setQuota(q);
    } catch {
      // Surface storage setup errors from main listing fetch
    }
  }, []);

  const loadItems = useCallback(
    async (silent = false) => {
      if (!silent) {
        setLoading(true);
        setErrorBanner(null);
        pendingPollAttemptsRef.current = 0;
      }
      try {
        if (navView === "shared" && !debouncedSearch) {
          if (sharedFolder) {
            const res = await listSharedFolderItems(
              sharedFolder.ownerSub,
              sharedFolder.folderId,
            );
            setSharedItems(
              res.items.map((child) => ({
                ownerSub: res.ownerSub,
                ownerEmail: res.ownerEmail,
                role: res.role,
                sharedAt: child.updatedAt,
                item: child,
              })),
            );
            setItems([]);
            setBreadcrumbs([
              { id: "shared-root", name: "Shared with me" },
              ...res.breadcrumbs,
            ]);
          } else {
            const res = await listSharedWithMe();
            setSharedItems(res.items);
            setItems([]);
            setBreadcrumbs([{ id: "shared-root", name: "Shared with me" }]);
          }
        } else {
          const res = await listDriveItems({
            view: navView === "shared" ? "drive" : navView,
            parentId: navView === "drive" ? currentFolderId : undefined,
            q: debouncedSearch || undefined,
          });
          setItems(res.items);
          setSharedItems([]);
          setBreadcrumbs(res.breadcrumbs);
        }
        if (!silent) {
          setSelectedIds(new Set());
          setFailedThumbIds(new Set());
        }
      } catch (err) {
        if (!silent) {
          setErrorBanner(
            err instanceof Error
              ? err.message
              : "Could not load your Drive files.",
          );
          setItems([]);
          setSharedItems([]);
        }
      } finally {
        if (!silent) {
          setLoading(false);
        }
      }
    },
    [navView, currentFolderId, debouncedSearch, sharedFolder],
  );

  useEffect(() => {
    void loadItems();
  }, [loadItems]);

  // Open a deep-linked shared file preview once Shared with me finishes loading.
  useEffect(() => {
    if (
      !initialSharedFile ||
      handledInitialSharedFileRef.current ||
      loading ||
      navView !== "shared"
    ) {
      return;
    }
    const match = sharedItems.find(
      (entry) =>
        entry.ownerSub === initialSharedFile.ownerSub &&
        entry.item.id === initialSharedFile.itemId,
    );
    handledInitialSharedFileRef.current = true;
    if (match) {
      if (match.item.type === "FOLDER") {
        setSharedFolder({
          ownerSub: match.ownerSub,
          folderId: match.item.id,
        });
      } else {
        setPreviewSharedOwner(match.ownerSub);
        setPreviewTarget(match.item);
      }
    }
  }, [initialSharedFile, loading, navView, sharedItems]);

  // Lightly poll for newly generated thumbnails while any visible item is PENDING.
  useEffect(() => {
    const hasPending = items.some((it) => it.thumbnailStatus === "PENDING");
    if (!hasPending || pendingPollAttemptsRef.current >= 4) {
      return;
    }
    const timer = setTimeout(() => {
      pendingPollAttemptsRef.current += 1;
      void loadItems(true);
    }, 3000);
    return () => clearTimeout(timer);
  }, [items, loadItems]);

  useEffect(() => {
    void loadQuota();
  }, [loadQuota]);

  // Clear selection when clicking outside interactive selection controls or pressing Escape.
  useEffect(() => {
    if (selectedIds.size === 0) return;

    function handleDocumentClick(e: MouseEvent) {
      if (e.button !== 0) return;
      const target = e.target instanceof Element ? e.target : null;
      if (!target) return;
      if (
        target.closest(
          '[data-keep-selection="true"], [data-context-item-id], [role="checkbox"], [role="dialog"], [role="menu"], [data-slot="context-menu-content"], [data-slot="dropdown-menu-content"]',
        )
      ) {
        return;
      }
      setSelectedIds(new Set());
    }

    function handleKeyDown(e: KeyboardEvent) {
      if (e.key !== "Escape") return;
      if (
        document.querySelector(
          '[role="dialog"], [role="menu"], [data-slot="context-menu-content"], [data-slot="dropdown-menu-content"]',
        )
      ) {
        return;
      }
      setSelectedIds(new Set());
    }

    document.addEventListener("click", handleDocumentClick);
    document.addEventListener("keydown", handleKeyDown);
    return () => {
      document.removeEventListener("click", handleDocumentClick);
      document.removeEventListener("keydown", handleKeyDown);
    };
  }, [selectedIds.size]);

  const refreshAll = useCallback(async () => {
    await Promise.all([loadItems(), loadQuota()]);
  }, [loadItems, loadQuota]);

  const handleCancelUpload = useCallback((localId: string) => {
    const controller = uploadControllersRef.current.get(localId);
    if (controller) {
      controller.abort();
      uploadControllersRef.current.delete(localId);
    }
  }, []);

  const handleUploadFiles = useCallback(
    async (fileList: FileList | File[]) => {
      const files = Array.from(fileList);
      if (files.length === 0) return;

      const targetParent = navView === "drive" ? currentFolderId : "root";
      const multipartThreshold =
        quota?.multipartThresholdBytes ?? 20 * 1024 * 1024;

      for (const file of files) {
        const localId = `${Date.now()}-${Math.random().toString(36).slice(2)}`;
        const useMultipart = file.size >= multipartThreshold && file.size > 0;
        const controller = new AbortController();
        uploadControllersRef.current.set(localId, controller);

        setUploads((prev) => [
          {
            localId,
            name: file.name,
            progress: 0,
            status: "uploading",
            multipart: useMultipart,
          },
          ...prev,
        ]);

        try {
          if (useMultipart) {
            await uploadFileMultipart({
              parentId: targetParent,
              file,
              signal: controller.signal,
              onProgress: ({ percent, completedParts, totalParts }) => {
                setUploads((prev) =>
                  prev.map((u) =>
                    u.localId === localId
                      ? {
                          ...u,
                          progress: percent,
                          completedParts,
                          totalParts,
                        }
                      : u,
                  ),
                );
              },
            });
          } else {
            const mimeType = file.type || "application/octet-stream";
            const init = await initFileUpload({
              parentId: targetParent,
              name: file.name,
              mimeType,
              size: file.size,
            });

            await uploadToPresignedUrl(
              init.uploadUrl,
              file,
              init.headers,
              (loaded, total) => {
                const progress =
                  total > 0
                    ? Math.min(100, Math.round((loaded / total) * 100))
                    : 100;
                setUploads((prev) =>
                  prev.map((u) =>
                    u.localId === localId ? { ...u, progress } : u,
                  ),
                );
              },
              controller.signal,
            );

            await completeFileUpload(init.item.id);
          }

          setUploads((prev) =>
            prev.map((u) =>
              u.localId === localId
                ? { ...u, progress: 100, status: "done" }
                : u,
            ),
          );
          await refreshAll();
        } catch (err) {
          if (err instanceof UploadCancelledError) {
            setUploads((prev) =>
              prev.map((u) =>
                u.localId === localId ? { ...u, status: "cancelled" } : u,
              ),
            );
          } else {
            setUploads((prev) =>
              prev.map((u) =>
                u.localId === localId
                  ? {
                      ...u,
                      status: "error",
                      error:
                        err instanceof Error ? err.message : "Upload failed.",
                    }
                  : u,
              ),
            );
          }
        } finally {
          uploadControllersRef.current.delete(localId);
        }
      }
    },
    [navView, currentFolderId, quota?.multipartThresholdBytes, refreshAll],
  );

  function handleFileInputChange(e: ChangeEvent<HTMLInputElement>) {
    if (e.target.files?.length) {
      void handleUploadFiles(e.target.files);
    }
    e.target.value = "";
  }

  function isExternalFileDrag(e: DragEvent): boolean {
    if (draggedItemIdsRef.current.length > 0 || draggedItemIds.length > 0) {
      return false;
    }
    const types = Array.from(e.dataTransfer.types || []);
    if (types.includes(INTERNAL_DRAG_MIME)) return false;
    return types.includes("Files");
  }

  function handleDragOver(e: DragEvent) {
    if (!isExternalFileDrag(e)) {
      return;
    }
    e.preventDefault();
    if (navView !== "trash") {
      setIsDragging(true);
    }
  }

  function handleDragLeave(e: DragEvent) {
    if (e.currentTarget === e.target) {
      setIsDragging(false);
    }
  }

  function handleDrop(e: DragEvent) {
    if (!isExternalFileDrag(e)) {
      return;
    }
    e.preventDefault();
    setIsDragging(false);
    if (navView === "trash") return;
    if (e.dataTransfer.files?.length) {
      void handleUploadFiles(e.dataTransfer.files);
    }
  }

  const handleMoveItems = useCallback(
    async (
      movingItems: DriveItem[],
      destinationFolderId: string,
      destinationName?: string,
    ) => {
      const movable = movingItems.filter(
        (it) =>
          it.id !== destinationFolderId && it.parentId !== destinationFolderId,
      );
      if (movable.length === 0) return;

      setErrorBanner(null);
      try {
        await Promise.all(
          movable.map((it) =>
            updateDriveItem(it.id, { parentId: destinationFolderId }),
          ),
        );
        const targetLabel = destinationName ? ` to "${destinationName}"` : "";
        setStatusBanner(
          movable.length === 1
            ? `Moved "${movable[0].name}"${targetLabel}.`
            : `Moved ${movable.length} items${targetLabel}.`,
        );
        setSelectedIds(new Set());
        await refreshAll();
      } catch (err) {
        setErrorBanner(
          err instanceof Error ? err.message : "Could not move item.",
        );
      }
    },
    [refreshAll],
  );

  function extractDraggedItems(e: DragEvent): DriveItem[] {
    let ids =
      draggedItemIdsRef.current.length > 0
        ? draggedItemIdsRef.current
        : draggedItemIds;
    if (ids.length === 0) {
      const raw = e.dataTransfer.getData(INTERNAL_DRAG_MIME);
      if (raw) {
        try {
          const parsed = JSON.parse(raw);
          if (Array.isArray(parsed)) {
            ids = parsed.filter((x): x is string => typeof x === "string");
          }
        } catch {
          // Ignore invalid drag payload
        }
      }
    }
    const idSet = new Set(ids);
    return items.filter((it) => idSet.has(it.id));
  }

  function handleItemDragStart(e: DragEvent, item: DriveItem) {
    if (navView === "trash") return;
    const ids = selectedIds.has(item.id) ? Array.from(selectedIds) : [item.id];
    draggedItemIdsRef.current = ids;
    setDraggedItemIds(ids);
    setIsDragging(false);
    e.dataTransfer.effectAllowed = "move";
    e.dataTransfer.setData(INTERNAL_DRAG_MIME, JSON.stringify(ids));
    e.dataTransfer.setData("text/plain", item.name);
  }

  function handleItemDragEnd() {
    draggedItemIdsRef.current = [];
    setDraggedItemIds([]);
    setDropTargetId(null);
    setIsDragging(false);
  }

  function canDropIntoFolder(targetFolderId: string): boolean {
    const activeIds =
      draggedItemIdsRef.current.length > 0
        ? draggedItemIdsRef.current
        : draggedItemIds;
    if (activeIds.length === 0) return false;
    return activeIds.some((id) => {
      const it = items.find((entry) => entry.id === id);
      return it && it.id !== targetFolderId && it.parentId !== targetFolderId;
    });
  }

  function handleFolderDragOver(
    e: DragEvent,
    targetFolderId: string,
    highlightKey: string,
  ) {
    if (!canDropIntoFolder(targetFolderId)) return;
    e.preventDefault();
    e.stopPropagation();
    e.dataTransfer.dropEffect = "move";
    if (dropTargetId !== highlightKey) {
      setDropTargetId(highlightKey);
    }
  }

  function handleFolderDragLeave(e: DragEvent, highlightKey: string) {
    if (
      dropTargetId === highlightKey &&
      !e.currentTarget.contains(e.relatedTarget as Node | null)
    ) {
      setDropTargetId(null);
    }
  }

  function handleFolderDrop(
    e: DragEvent,
    targetFolderId: string,
    targetName: string,
  ) {
    if (
      draggedItemIdsRef.current.length === 0 &&
      draggedItemIds.length === 0 &&
      !e.dataTransfer.types.includes(INTERNAL_DRAG_MIME)
    ) {
      return;
    }
    e.preventDefault();
    e.stopPropagation();
    const moving = extractDraggedItems(e);
    draggedItemIdsRef.current = [];
    setDraggedItemIds([]);
    setDropTargetId(null);
    setIsDragging(false);
    if (moving.length > 0) {
      void handleMoveItems(moving, targetFolderId, targetName);
    }
  }

  async function handleDownload(item: DriveItem, sharedOwnerSub?: string) {
    try {
      const res = sharedOwnerSub
        ? await getSharedFileDownloadUrl(sharedOwnerSub, item.id, "attachment")
        : await getFileDownloadUrl(item.id, "attachment");
      const link = document.createElement("a");
      link.href = res.url;
      link.download = item.name;
      link.rel = "noopener noreferrer";
      document.body.appendChild(link);
      link.click();
      link.remove();
    } catch (err) {
      setErrorBanner(
        err instanceof Error
          ? err.message
          : "Could not generate download link.",
      );
    }
  }

  function handleOpenItem(item: DriveItem, sharedOwnerSub?: string) {
    if (navView === "trash") return;
    if (item.type === "FOLDER") {
      if (sharedOwnerSub) {
        setNavView("shared");
        setSearchInput("");
        setDebouncedSearch("");
        setSharedFolder({ ownerSub: sharedOwnerSub, folderId: item.id });
      } else {
        setNavView("drive");
        setSearchInput("");
        setDebouncedSearch("");
        setCurrentFolderId(item.id);
      }
    } else {
      setPreviewSharedOwner(sharedOwnerSub ?? null);
      setPreviewTarget(item);
    }
  }

  async function handleTrashItems(ids: string[]) {
    setErrorBanner(null);
    try {
      await Promise.all(ids.map((id) => trashDriveItem(id)));
      setStatusBanner(
        ids.length === 1
          ? "Moved item to Trash."
          : `Moved ${ids.length} items to Trash.`,
      );
      await refreshAll();
    } catch (err) {
      setErrorBanner(
        err instanceof Error ? err.message : "Could not move item to Trash.",
      );
    }
  }

  async function handleRestoreItems(ids: string[]) {
    setErrorBanner(null);
    try {
      await Promise.all(ids.map((id) => restoreDriveItem(id)));
      setStatusBanner(
        ids.length === 1
          ? "Restored item to My Drive."
          : `Restored ${ids.length} items.`,
      );
      await refreshAll();
    } catch (err) {
      setErrorBanner(
        err instanceof Error ? err.message : "Could not restore item.",
      );
    }
  }

  function promptPermanentDelete(ids: string[], singleName?: string) {
    setDeleteDialog({
      title:
        ids.length === 1
          ? `Delete "${singleName}" forever?`
          : `Delete ${ids.length} items forever?`,
      description:
        "This permanently removes the selected files from S3 storage and cannot be undone.",
      confirmLabel: "Delete forever",
      onConfirm: async () => {
        await Promise.all(ids.map((id) => deleteDriveItemPermanently(id)));
        setStatusBanner("Permanently deleted.");
        await refreshAll();
      },
    });
  }

  function promptEmptyTrash() {
    setDeleteDialog({
      title: "Empty Trash?",
      description:
        "All items in Trash will be permanently deleted from storage and cannot be recovered.",
      confirmLabel: "Empty Trash",
      onConfirm: async () => {
        await emptyDriveTrash();
        setStatusBanner("Trash emptied.");
        await refreshAll();
      },
    });
  }

  function toggleSelect(id: string) {
    lastSelectedIdRef.current = id;
    setSelectedIds((prev) => {
      const next = new Set(prev);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }
      return next;
    });
  }

  function isInteractiveItemChild(target: EventTarget | null): boolean {
    if (!(target instanceof Element)) return false;
    return Boolean(
      target.closest('button, [role="checkbox"], a, input, [role="menu"]'),
    );
  }

  function handleItemSurfaceClick(e: ReactMouseEvent, item: DriveItem) {
    if (isInteractiveItemChild(e.target)) return;

    if (e.shiftKey && lastSelectedIdRef.current) {
      const startIdx = items.findIndex(
        (it) => it.id === lastSelectedIdRef.current,
      );
      const endIdx = items.findIndex((it) => it.id === item.id);
      if (startIdx !== -1 && endIdx !== -1) {
        const [from, to] =
          startIdx < endIdx ? [startIdx, endIdx] : [endIdx, startIdx];
        const rangeIds = items.slice(from, to + 1).map((it) => it.id);
        setSelectedIds((prev) => {
          const next =
            e.metaKey || e.ctrlKey ? new Set(prev) : new Set<string>();
          for (const id of rangeIds) {
            next.add(id);
          }
          return next;
        });
        return;
      }
    }

    if (e.metaKey || e.ctrlKey) {
      toggleSelect(item.id);
      return;
    }

    lastSelectedIdRef.current = item.id;
    setSelectedIds(new Set([item.id]));
  }

  function handleItemSurfaceDoubleClick(e: ReactMouseEvent, item: DriveItem) {
    if (isInteractiveItemChild(e.target)) return;
    handleOpenItem(item);
  }

  const folderCount = items.filter((i) => i.type === "FOLDER").length;
  const fileCount = items.filter((i) => i.type === "FILE").length;
  const allSelected = items.length > 0 && selectedIds.size === items.length;
  const someSelected = selectedIds.size > 0 && selectedIds.size < items.length;
  const masterCheckboxState: boolean | "indeterminate" = allSelected
    ? true
    : someSelected
      ? "indeterminate"
      : false;

  function toggleSelectAll() {
    if (selectedIds.size > 0) {
      setSelectedIds(new Set());
    } else {
      setSelectedIds(new Set(items.map((i) => i.id)));
    }
  }

  function selectByFilter(mode: "all" | "none" | "folders" | "files") {
    switch (mode) {
      case "all":
        setSelectedIds(new Set(items.map((i) => i.id)));
        break;
      case "none":
        setSelectedIds(new Set());
        break;
      case "folders":
        setSelectedIds(
          new Set(items.filter((i) => i.type === "FOLDER").map((i) => i.id)),
        );
        break;
      case "files":
        setSelectedIds(
          new Set(items.filter((i) => i.type === "FILE").map((i) => i.id)),
        );
        break;
    }
  }

  function handleExplorerContextMenuCapture(
    e: ReactMouseEvent<HTMLDivElement>,
  ) {
    const targetEl = e.target instanceof Element ? e.target : null;

    const driveItemEl = targetEl?.closest<HTMLElement>(
      "[data-context-item-id]",
    );
    if (driveItemEl) {
      const itemId = driveItemEl.dataset.contextItemId;
      const clickedItem = items.find((it) => it.id === itemId);
      if (clickedItem) {
        if (selectedIds.size > 1 && selectedIds.has(clickedItem.id)) {
          setContextMenuTarget({
            kind: "multi",
            items: items.filter((it) => selectedIds.has(it.id)),
          });
        } else {
          setContextMenuTarget({ kind: "item", item: clickedItem });
        }
        return;
      }
    }

    const sharedItemEl = targetEl?.closest<HTMLElement>(
      "[data-shared-context-key]",
    );
    if (sharedItemEl) {
      const key = sharedItemEl.dataset.sharedContextKey;
      const entry = sharedItems.find(
        (s) => `${s.ownerSub}:${s.item.id}` === key,
      );
      if (entry) {
        setContextMenuTarget({ kind: "shared", entry });
        return;
      }
    }

    setContextMenuTarget({ kind: "container" });
  }

  const quotaPercent =
    quota && quota.limitBytes > 0
      ? Math.min(100, Math.round((quota.usedBytes / quota.limitBytes) * 100))
      : 0;

  return (
    <div className="flex h-svh flex-col overflow-hidden bg-muted/30">
      <input
        ref={fileInputRef}
        type="file"
        multiple
        className="hidden"
        onChange={handleFileInputChange}
      />

      {/* Top Header */}
      <header className="z-20 flex h-14 shrink-0 items-center gap-3 border-b bg-background px-4 lg:px-6">
        <button
          type="button"
          onClick={() => {
            setNavView("drive");
            setCurrentFolderId("root");
            setSearchInput("");
          }}
          className="flex items-center gap-2 font-medium"
        >
          <Image
            src="/favicon.svg"
            width={28}
            height={28}
            className="size-7"
            alt="CloudDrive logo"
          />
          <span className="hidden sm:inline">CloudDrive</span>
        </button>

        <div className="relative mx-auto flex w-full max-w-md items-center">
          <Search className="pointer-events-none absolute left-2.5 size-4 text-muted-foreground" />
          <Input
            type="search"
            value={searchInput}
            onChange={(e) => setSearchInput(e.target.value)}
            placeholder="Search in CloudDrive"
            className="pl-8"
          />
        </div>

        <div className="flex items-center gap-2">
          <div className="hidden items-center rounded-lg border p-0.5 sm:flex">
            <Button
              type="button"
              variant={layout === "list" ? "secondary" : "ghost"}
              size="icon-sm"
              aria-label="List view"
              onClick={() => setLayout("list")}
            >
              <List className="size-4" />
            </Button>
            <Button
              type="button"
              variant={layout === "grid" ? "secondary" : "ghost"}
              size="icon-sm"
              aria-label="Grid view"
              onClick={() => setLayout("grid")}
            >
              <LayoutGrid className="size-4" />
            </Button>
          </div>

          <ModeToggle />

          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <button
                type="button"
                className="flex items-center gap-2 rounded-full p-0.5 outline-none focus-visible:ring-2 focus-visible:ring-ring"
              >
                <Avatar>
                  {user.picture && (
                    <AvatarImage
                      src={user.picture}
                      alt={user.name || user.email}
                    />
                  )}
                  <AvatarFallback>
                    {getInitials(user.name, user.email)}
                  </AvatarFallback>
                </Avatar>
              </button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end" className="w-60">
              <DropdownMenuLabel className="font-normal">
                <div className="flex flex-col space-y-0.5">
                  {user.name && (
                    <p className="text-sm font-medium text-foreground">
                      {user.name}
                    </p>
                  )}
                  <p className="truncate text-xs text-muted-foreground">
                    {user.email}
                  </p>
                </div>
              </DropdownMenuLabel>
              <DropdownMenuSeparator />
              <DropdownMenuItem asChild>
                <Link href="/security">
                  <ShieldCheck />
                  Account security
                </Link>
              </DropdownMenuItem>
              {!user.hasPassword && (
                <DropdownMenuItem asChild>
                  <a href={getOAuthSetPasswordUrl()}>
                    <KeyRound />
                    Create password (OAuth)
                  </a>
                </DropdownMenuItem>
              )}
              <DropdownMenuSeparator />
              <DropdownMenuItem asChild>
                <form action={getLogoutUrl()} method="POST" className="w-full">
                  <button
                    type="submit"
                    className="flex w-full items-center gap-1.5 text-left"
                  >
                    <LogOut className="size-4" />
                    Sign out
                  </button>
                </form>
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      </header>

      <div className="flex min-h-0 flex-1 overflow-hidden">
        {/* Sidebar */}
        <aside className="hidden w-60 shrink-0 flex-col justify-between overflow-y-auto border-r bg-background p-4 md:flex">
          <div className="space-y-4">
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button className="w-full justify-start gap-2">
                  <Plus className="size-4" />
                  New
                </Button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="start" className="w-52">
                <DropdownMenuItem
                  onSelect={() => {
                    if (navView === "trash") {
                      setNavView("drive");
                      setCurrentFolderId("root");
                    }
                    fileInputRef.current?.click();
                  }}
                >
                  <Upload />
                  Upload files
                </DropdownMenuItem>
                <DropdownMenuItem
                  onSelect={() => {
                    if (navView !== "drive") {
                      setNavView("drive");
                      setCurrentFolderId("root");
                    }
                    setNewFolderOpen(true);
                  }}
                >
                  <FolderPlus />
                  New folder
                </DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>

            <nav className="space-y-1">
              <SidebarButton
                active={navView === "drive" && !debouncedSearch}
                icon={<HardDrive className="size-4" />}
                label="My Drive"
                isDropTarget={dropTargetId === "sidebar:root"}
                onDragOver={(e) =>
                  handleFolderDragOver(e, "root", "sidebar:root")
                }
                onDragLeave={(e) => handleFolderDragLeave(e, "sidebar:root")}
                onDrop={(e) => handleFolderDrop(e, "root", "My Drive")}
                onClick={() => {
                  setNavView("drive");
                  setCurrentFolderId("root");
                  setSearchInput("");
                }}
              />
              <SidebarButton
                active={navView === "recent" && !debouncedSearch}
                icon={<Clock className="size-4" />}
                label="Recent"
                onClick={() => {
                  setNavView("recent");
                  setSearchInput("");
                }}
              />
              <SidebarButton
                active={navView === "shared" && !debouncedSearch}
                icon={<Users className="size-4" />}
                label="Shared with me"
                onClick={() => {
                  setNavView("shared");
                  setSharedFolder(null);
                  setSearchInput("");
                }}
              />
              <SidebarButton
                active={navView === "trash" && !debouncedSearch}
                icon={<Trash2 className="size-4" />}
                label="Trash"
                onClick={() => {
                  setNavView("trash");
                  setSearchInput("");
                }}
              />
            </nav>
          </div>

          <div className="space-y-3 border-t pt-4">
            {quota && (
              <div className="space-y-1.5">
                <div className="flex items-center justify-between text-xs">
                  <span className="font-medium text-foreground">Storage</span>
                  <span className="text-muted-foreground">{quotaPercent}%</span>
                </div>
                <div className="h-1.5 w-full overflow-hidden rounded-full bg-muted">
                  <div
                    className="h-full rounded-full bg-primary transition-all"
                    style={{ width: `${quotaPercent}%` }}
                  />
                </div>
                <p className="text-xs text-muted-foreground">
                  {formatBytes(quota.usedBytes)} of{" "}
                  {formatBytes(quota.limitBytes)} used
                </p>
              </div>
            )}

            {!user.hasPassword && (
              <Button
                asChild
                variant="outline"
                size="sm"
                className="w-full justify-start text-xs"
              >
                <Link href="/security">
                  <KeyRound className="size-3.5" />
                  Add a password
                </Link>
              </Button>
            )}
          </div>
        </aside>

        {/* Main Workspace */}
        <main
          className="relative flex min-h-0 flex-1 flex-col overflow-hidden"
          onDragOver={handleDragOver}
          onDragLeave={handleDragLeave}
          onDrop={handleDrop}
        >
          <div className="flex shrink-0 flex-col gap-4 px-4 pt-4 pb-1.5 lg:px-6 lg:pt-6">
            {/* Mobile Action Bar */}
            <div className="flex flex-wrap items-center gap-2 md:hidden">
              <Button
                type="button"
                size="sm"
                onClick={() => fileInputRef.current?.click()}
              >
                <Upload />
                Upload
              </Button>
              <Button
                type="button"
                size="sm"
                variant="outline"
                onClick={() => setNewFolderOpen(true)}
              >
                <FolderPlus />
                Folder
              </Button>
              <div className="ml-auto flex gap-1">
                <Button
                  type="button"
                  size="sm"
                  variant={navView === "drive" ? "secondary" : "ghost"}
                  onClick={() => {
                    setNavView("drive");
                    setCurrentFolderId("root");
                  }}
                >
                  Drive
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={navView === "recent" ? "secondary" : "ghost"}
                  onClick={() => setNavView("recent")}
                >
                  Recent
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={navView === "shared" ? "secondary" : "ghost"}
                  onClick={() => {
                    setNavView("shared");
                    setSharedFolder(null);
                  }}
                >
                  Shared
                </Button>
                <Button
                  type="button"
                  size="sm"
                  variant={navView === "trash" ? "secondary" : "ghost"}
                  onClick={() => setNavView("trash")}
                >
                  Trash
                </Button>
              </div>
            </div>

            {statusBanner && (
              <output className="flex items-center justify-between gap-2 rounded-lg border border-emerald-500/30 bg-emerald-500/10 px-3.5 py-2.5 text-sm text-emerald-700 dark:text-emerald-400">
                <span className="flex items-center gap-2">
                  <CheckCircle2 className="size-4 shrink-0" />
                  {statusBanner}
                </span>
                <button
                  type="button"
                  aria-label="Dismiss message"
                  onClick={() => setStatusBanner(null)}
                >
                  <X className="size-4" />
                </button>
              </output>
            )}

            {errorBanner && (
              <div
                role="alert"
                className="flex items-center justify-between gap-2 rounded-lg border border-destructive/30 bg-destructive/10 px-3.5 py-2.5 text-sm text-destructive"
              >
                <span className="flex items-center gap-2">
                  <AlertCircle className="size-4 shrink-0" />
                  {errorBanner}
                </span>
                <button
                  type="button"
                  aria-label="Dismiss error"
                  onClick={() => setErrorBanner(null)}
                >
                  <X className="size-4" />
                </button>
              </div>
            )}

            {/* Breadcrumbs & Context Toolbar */}
            <div className="flex min-h-9 flex-wrap items-center justify-between gap-2">
              <nav
                aria-label="Breadcrumb"
                className="flex flex-wrap items-center gap-1 text-sm"
              >
                {debouncedSearch ? (
                  <div className="flex items-center gap-2 font-medium">
                    <span>
                      Search results for &ldquo;{debouncedSearch}&rdquo;
                    </span>
                    <Badge variant="secondary">{items.length}</Badge>
                  </div>
                ) : (
                  breadcrumbs.map((crumb, idx) => {
                    const isLast = idx === breadcrumbs.length - 1;
                    return (
                      <span key={crumb.id} className="flex items-center gap-1">
                        {idx > 0 && (
                          <ChevronRight className="size-4 text-muted-foreground" />
                        )}
                        {isLast ? (
                          <span className="font-medium text-foreground">
                            {crumb.name}
                          </span>
                        ) : (
                          <button
                            type="button"
                            onDragOver={(e) => {
                              if (navView === "drive") {
                                handleFolderDragOver(
                                  e,
                                  crumb.id,
                                  `crumb:${crumb.id}`,
                                );
                              }
                            }}
                            onDragLeave={(e) =>
                              handleFolderDragLeave(e, `crumb:${crumb.id}`)
                            }
                            onDrop={(e) => {
                              if (navView === "drive") {
                                handleFolderDrop(e, crumb.id, crumb.name);
                              }
                            }}
                            onClick={() => {
                              if (navView === "shared") {
                                if (crumb.id === "shared-root") {
                                  setSharedFolder(null);
                                } else {
                                  setSharedFolder((prev) =>
                                    prev
                                      ? { ...prev, folderId: crumb.id }
                                      : null,
                                  );
                                }
                              } else {
                                setNavView("drive");
                                setCurrentFolderId(crumb.id);
                              }
                            }}
                            className={cn(
                              "rounded-md px-1.5 py-0.5 text-muted-foreground transition-colors hover:bg-muted hover:text-foreground",
                              dropTargetId === `crumb:${crumb.id}` &&
                                "bg-primary/15 text-primary ring-2 ring-primary",
                            )}
                          >
                            {crumb.name}
                          </button>
                        )}
                      </span>
                    );
                  })
                )}
              </nav>

              <div className="ml-auto flex flex-wrap items-center justify-end gap-2">
                {selectedIds.size > 0 && (
                  <div
                    data-keep-selection="true"
                    className="flex h-9 items-center gap-1.5 rounded-lg border bg-background px-2.5 text-xs"
                  >
                    <span className="font-medium">
                      {selectedIds.size} selected
                    </span>
                    {navView === "trash" ? (
                      <>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          onClick={() =>
                            void handleRestoreItems(Array.from(selectedIds))
                          }
                        >
                          <RotateCcw className="size-3.5" />
                          Restore
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="text-destructive hover:text-destructive"
                          onClick={() =>
                            promptPermanentDelete(Array.from(selectedIds))
                          }
                        >
                          <Trash2 className="size-3.5" />
                          Delete forever
                        </Button>
                      </>
                    ) : (
                      <>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          onClick={() =>
                            setMoveTargets(
                              items.filter((it) => selectedIds.has(it.id)),
                            )
                          }
                        >
                          <FolderInput className="size-3.5" />
                          Move to...
                        </Button>
                        <Button
                          type="button"
                          size="sm"
                          variant="ghost"
                          className="text-destructive hover:text-destructive"
                          onClick={() =>
                            void handleTrashItems(Array.from(selectedIds))
                          }
                        >
                          <Trash2 className="size-3.5" />
                          Move to trash
                        </Button>
                      </>
                    )}
                  </div>
                )}

                {navView === "trash" && items.length > 0 && (
                  <Button
                    type="button"
                    size="sm"
                    variant="outline"
                    onClick={promptEmptyTrash}
                  >
                    <Trash2 />
                    Empty Trash
                  </Button>
                )}

                {!(navView === "shared" && !debouncedSearch) &&
                  items.length > 0 && (
                    <div
                      data-keep-selection="true"
                      className="inline-flex h-9 shrink-0 items-center rounded-lg border bg-background p-0.5"
                    >
                      <div className="flex items-center px-2">
                        <Checkbox
                          checked={masterCheckboxState}
                          onCheckedChange={toggleSelectAll}
                          aria-label={
                            selectedIds.size > 0 ? "Deselect all" : "Select all"
                          }
                          className="after:-inset-1"
                        />
                      </div>
                      <DropdownMenu>
                        <DropdownMenuTrigger asChild>
                          <button
                            type="button"
                            data-keep-selection="true"
                            aria-label="Selection options"
                            className="flex h-7 w-6 items-center justify-center rounded-md text-muted-foreground transition-colors hover:bg-muted hover:text-foreground focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                          >
                            <ChevronDown className="size-3.5" />
                          </button>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent align="end" className="w-40">
                          <DropdownMenuItem
                            onSelect={() => selectByFilter("all")}
                          >
                            All
                            <span className="ml-auto text-xs text-muted-foreground">
                              {items.length}
                            </span>
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={selectedIds.size === 0}
                            onSelect={() => selectByFilter("none")}
                          >
                            None
                          </DropdownMenuItem>
                          <DropdownMenuSeparator />
                          <DropdownMenuItem
                            disabled={folderCount === 0}
                            onSelect={() => selectByFilter("folders")}
                          >
                            Folders
                            <span className="ml-auto text-xs text-muted-foreground">
                              {folderCount}
                            </span>
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            disabled={fileCount === 0}
                            onSelect={() => selectByFilter("files")}
                          >
                            Files
                            <span className="ml-auto text-xs text-muted-foreground">
                              {fileCount}
                            </span>
                          </DropdownMenuItem>
                        </DropdownMenuContent>
                      </DropdownMenu>
                    </div>
                  )}
              </div>
            </div>
          </div>

          {/* Drag & Drop Overlay */}
          {isDragging && (
            <div className="pointer-events-none absolute inset-4 z-10 flex flex-col items-center justify-center gap-2 rounded-xl border-2 border-dashed border-primary bg-primary/5 backdrop-blur-xs">
              <Upload className="size-8 text-primary" />
              <p className="text-sm font-medium text-primary">
                Drop files to upload to{" "}
                {breadcrumbs[breadcrumbs.length - 1]?.name || "My Drive"}
              </p>
            </div>
          )}

          {/* Scrollable Files Explorer */}
          <ContextMenu modal={false} onOpenChange={setContextMenuOpen}>
            <ContextMenuTrigger asChild>
              <div
                data-testid="drive-explorer-area"
                onContextMenuCapture={handleExplorerContextMenuCapture}
                className="flex min-h-0 flex-1 flex-col overflow-y-auto px-4 pt-2 pb-6 lg:px-6 lg:pb-8"
              >
                {/* Explorer Body */}
                {loading ? (
                  <div className="space-y-2 rounded-xl border bg-background p-4">
                    <Skeleton className="h-10 w-full" />
                    <Skeleton className="h-10 w-full" />
                    <Skeleton className="h-10 w-full" />
                  </div>
                ) : navView === "shared" && !debouncedSearch ? (
                  sharedItems.length === 0 ? (
                    <div className="flex flex-1 flex-col items-center justify-center gap-3 rounded-xl border border-dashed bg-background p-12 text-center">
                      <Users className="size-10 text-muted-foreground/60" />
                      <p className="font-medium">
                        No files shared with you yet
                      </p>
                      <p className="text-sm text-muted-foreground">
                        Files others share with {user.email} will appear here.
                      </p>
                    </div>
                  ) : (
                    <div className="shrink-0 overflow-hidden rounded-xl border bg-background">
                      <Table>
                        <TableHeader>
                          <TableRow>
                            <TableHead>Name</TableHead>
                            <TableHead className="hidden sm:table-cell">
                              Shared by
                            </TableHead>
                            <TableHead>Access</TableHead>
                            <TableHead className="hidden md:table-cell">
                              Size
                            </TableHead>
                            <TableHead className="w-12 text-right">
                              <span className="sr-only">Actions</span>
                            </TableHead>
                          </TableRow>
                        </TableHeader>
                        <TableBody>
                          {sharedItems.map((entry) => {
                            const sharedKey = `${entry.ownerSub}:${entry.item.id}`;
                            const isSharedContextActive =
                              contextMenuOpen &&
                              contextMenuTarget.kind === "shared" &&
                              `${contextMenuTarget.entry.ownerSub}:${contextMenuTarget.entry.item.id}` ===
                                sharedKey;
                            return (
                              <TableRow
                                key={`${entry.ownerSub}-${entry.item.id}`}
                                data-shared-context-key={sharedKey}
                                className={cn(
                                  isSharedContextActive &&
                                    "bg-primary/5 ring-1 ring-inset ring-primary/40",
                                )}
                              >
                                <TableCell>
                                  <button
                                    type="button"
                                    onClick={() =>
                                      handleOpenItem(entry.item, entry.ownerSub)
                                    }
                                    className="flex max-w-xs items-center gap-2.5 text-left font-medium hover:underline sm:max-w-md"
                                  >
                                    <ItemIcon
                                      item={entry.item}
                                      className="size-4 shrink-0"
                                    />
                                    <span className="truncate">
                                      {entry.item.name}
                                    </span>
                                  </button>
                                </TableCell>
                                <TableCell className="hidden text-muted-foreground sm:table-cell">
                                  {entry.ownerEmail || "CloudDrive user"}
                                </TableCell>
                                <TableCell>
                                  <Badge
                                    variant="secondary"
                                    className="capitalize"
                                  >
                                    {entry.role}
                                  </Badge>
                                </TableCell>
                                <TableCell className="hidden text-muted-foreground md:table-cell">
                                  {entry.item.type === "FOLDER"
                                    ? "—"
                                    : formatBytes(entry.item.size)}
                                </TableCell>
                                <TableCell className="text-right">
                                  <DropdownMenu>
                                    <DropdownMenuTrigger asChild>
                                      <Button
                                        type="button"
                                        variant="ghost"
                                        size="icon-sm"
                                        aria-label={`Actions for ${entry.item.name}`}
                                      >
                                        <MoreVertical className="size-4" />
                                      </Button>
                                    </DropdownMenuTrigger>
                                    <DropdownMenuContent
                                      align="end"
                                      className="w-40"
                                    >
                                      <DropdownMenuItem
                                        onSelect={() =>
                                          handleOpenItem(
                                            entry.item,
                                            entry.ownerSub,
                                          )
                                        }
                                      >
                                        {entry.item.type === "FOLDER" ? (
                                          <>
                                            <Folder />
                                            Open folder
                                          </>
                                        ) : (
                                          <>
                                            <Eye />
                                            Preview
                                          </>
                                        )}
                                      </DropdownMenuItem>
                                      {entry.item.type === "FILE" && (
                                        <DropdownMenuItem
                                          onSelect={() =>
                                            void handleDownload(
                                              entry.item,
                                              entry.ownerSub,
                                            )
                                          }
                                        >
                                          <Download />
                                          Download
                                        </DropdownMenuItem>
                                      )}
                                      {entry.role === "editor" && (
                                        <>
                                          <DropdownMenuSeparator />
                                          <DropdownMenuItem
                                            onSelect={() => {
                                              setRenameSharedOwner(
                                                entry.ownerSub,
                                              );
                                              setRenameTarget(entry.item);
                                            }}
                                          >
                                            <Pencil />
                                            Rename
                                          </DropdownMenuItem>
                                        </>
                                      )}
                                    </DropdownMenuContent>
                                  </DropdownMenu>
                                </TableCell>
                              </TableRow>
                            );
                          })}
                        </TableBody>
                      </Table>
                    </div>
                  )
                ) : items.length === 0 ? (
                  <div className="flex flex-1 flex-col items-center justify-center gap-3 rounded-xl border border-dashed bg-background p-12 text-center">
                    {navView === "trash" ? (
                      <>
                        <Trash2 className="size-10 text-muted-foreground/60" />
                        <p className="font-medium">Trash is empty</p>
                        <p className="text-sm text-muted-foreground">
                          Items moved to Trash will appear here.
                        </p>
                      </>
                    ) : debouncedSearch ? (
                      <>
                        <Search className="size-10 text-muted-foreground/60" />
                        <p className="font-medium">
                          No matching files or folders
                        </p>
                        <p className="text-sm text-muted-foreground">
                          Try a different search term.
                        </p>
                      </>
                    ) : (
                      <>
                        <Upload className="size-10 text-muted-foreground/60" />
                        <div className="space-y-1">
                          <p className="font-medium">
                            Drop files here to upload
                          </p>
                          <p className="text-sm text-muted-foreground">
                            Or create a folder to organize your CloudDrive.
                          </p>
                        </div>
                        <div className="mt-2 flex items-center gap-2">
                          <Button
                            type="button"
                            size="sm"
                            onClick={() => fileInputRef.current?.click()}
                          >
                            <Upload />
                            Upload files
                          </Button>
                          <Button
                            type="button"
                            size="sm"
                            variant="outline"
                            onClick={() => setNewFolderOpen(true)}
                          >
                            <FolderPlus />
                            New folder
                          </Button>
                        </div>
                      </>
                    )}
                  </div>
                ) : layout === "list" ? (
                  <div className="shrink-0 overflow-hidden rounded-xl border bg-background">
                    <Table>
                      <TableHeader>
                        <TableRow>
                          <TableHead className="w-10">
                            <Checkbox
                              checked={masterCheckboxState}
                              onCheckedChange={toggleSelectAll}
                              aria-label={
                                selectedIds.size > 0
                                  ? "Deselect all items"
                                  : "Select all items"
                              }
                            />
                          </TableHead>
                          <TableHead>Name</TableHead>
                          <TableHead className="hidden sm:table-cell">
                            Modified
                          </TableHead>
                          <TableHead className="hidden md:table-cell">
                            Size
                          </TableHead>
                          <TableHead className="w-12 text-right">
                            <span className="sr-only">Actions</span>
                          </TableHead>
                        </TableRow>
                      </TableHeader>
                      <TableBody>
                        {items.map((item) => {
                          const isFolder = item.type === "FOLDER";
                          const isItemDragging = draggedItemIds.includes(
                            item.id,
                          );
                          const isFolderDropTarget =
                            isFolder && dropTargetId === `folder:${item.id}`;
                          const isItemContextActive =
                            contextMenuOpen &&
                            ((contextMenuTarget.kind === "item" &&
                              contextMenuTarget.item.id === item.id) ||
                              (contextMenuTarget.kind === "multi" &&
                                selectedIds.has(item.id)));
                          return (
                            <TableRow
                              key={item.id}
                              data-context-item-id={item.id}
                              draggable={navView !== "trash"}
                              onClick={(e) => handleItemSurfaceClick(e, item)}
                              onDoubleClick={(e) =>
                                handleItemSurfaceDoubleClick(e, item)
                              }
                              onDragStart={(e) => handleItemDragStart(e, item)}
                              onDragEnd={handleItemDragEnd}
                              onDragOver={(e) => {
                                if (isFolder) {
                                  handleFolderDragOver(
                                    e,
                                    item.id,
                                    `folder:${item.id}`,
                                  );
                                }
                              }}
                              onDragLeave={(e) => {
                                if (isFolder) {
                                  handleFolderDragLeave(e, `folder:${item.id}`);
                                }
                              }}
                              onDrop={(e) => {
                                if (isFolder) {
                                  handleFolderDrop(e, item.id, item.name);
                                }
                              }}
                              data-state={
                                selectedIds.has(item.id)
                                  ? "selected"
                                  : undefined
                              }
                              className={cn(
                                "select-none",
                                navView !== "trash" &&
                                  "cursor-grab active:cursor-grabbing",
                                isItemDragging && "opacity-50",
                                isItemContextActive &&
                                  "bg-primary/5 ring-1 ring-inset ring-primary/40",
                                isFolderDropTarget &&
                                  "bg-primary/10 ring-2 ring-inset ring-primary",
                              )}
                            >
                              <TableCell>
                                <Checkbox
                                  checked={selectedIds.has(item.id)}
                                  onCheckedChange={() => toggleSelect(item.id)}
                                  aria-label={`Select ${item.name}`}
                                />
                              </TableCell>
                              <TableCell>
                                <button
                                  type="button"
                                  onClick={() => handleOpenItem(item)}
                                  className="flex max-w-xs items-center gap-2.5 text-left font-medium hover:underline sm:max-w-md"
                                >
                                  <ItemIcon
                                    item={item}
                                    className="size-4 shrink-0"
                                  />
                                  <span className="truncate">{item.name}</span>
                                </button>
                              </TableCell>
                              <TableCell className="hidden text-muted-foreground sm:table-cell">
                                {formatDate(item.updatedAt)}
                              </TableCell>
                              <TableCell className="hidden text-muted-foreground md:table-cell">
                                {item.type === "FOLDER"
                                  ? "—"
                                  : formatBytes(item.size)}
                              </TableCell>
                              <TableCell className="text-right">
                                <ItemActionsMenu
                                  item={item}
                                  isTrash={navView === "trash"}
                                  onPreview={() => setPreviewTarget(item)}
                                  onDownload={() => void handleDownload(item)}
                                  onShare={() => setShareTarget(item)}
                                  onVersions={() => setVersionTarget(item)}
                                  onRename={() => setRenameTarget(item)}
                                  onMove={() => setMoveTargets([item])}
                                  onTrash={() =>
                                    void handleTrashItems([item.id])
                                  }
                                  onRestore={() =>
                                    void handleRestoreItems([item.id])
                                  }
                                  onDeleteForever={() =>
                                    promptPermanentDelete([item.id], item.name)
                                  }
                                />
                              </TableCell>
                            </TableRow>
                          );
                        })}
                      </TableBody>
                    </Table>
                  </div>
                ) : (
                  <ul className="grid shrink-0 grid-cols-2 gap-3 sm:grid-cols-3 lg:grid-cols-4 xl:grid-cols-5">
                    {items.map((item) => {
                      const isFolder = item.type === "FOLDER";
                      const isItemDragging = draggedItemIds.includes(item.id);
                      const isFolderDropTarget =
                        isFolder && dropTargetId === `folder:${item.id}`;
                      const isItemContextActive =
                        contextMenuOpen &&
                        ((contextMenuTarget.kind === "item" &&
                          contextMenuTarget.item.id === item.id) ||
                          (contextMenuTarget.kind === "multi" &&
                            selectedIds.has(item.id)));
                      return (
                        // biome-ignore lint/a11y/useKeyWithClickEvents: keyboard users select via Checkbox and open via the preview button inside the card
                        <li
                          key={item.id}
                          data-context-item-id={item.id}
                          draggable={navView !== "trash"}
                          onClick={(e) => handleItemSurfaceClick(e, item)}
                          onDoubleClick={(e) =>
                            handleItemSurfaceDoubleClick(e, item)
                          }
                          onDragStart={(e) => handleItemDragStart(e, item)}
                          onDragEnd={handleItemDragEnd}
                          onDragOver={(e) => {
                            if (isFolder) {
                              handleFolderDragOver(
                                e,
                                item.id,
                                `folder:${item.id}`,
                              );
                            }
                          }}
                          onDragLeave={(e) => {
                            if (isFolder) {
                              handleFolderDragLeave(e, `folder:${item.id}`);
                            }
                          }}
                          onDrop={(e) => {
                            if (isFolder) {
                              handleFolderDrop(e, item.id, item.name);
                            }
                          }}
                          className={cn(
                            "group flex select-none flex-col justify-between gap-2.5 rounded-xl border bg-background p-3 transition-colors hover:border-primary/40",
                            navView !== "trash" &&
                              "cursor-grab active:cursor-grabbing",
                            selectedIds.has(item.id) &&
                              "border-primary bg-primary/5",
                            isItemContextActive &&
                              "border-primary/60 bg-primary/5 ring-1 ring-primary/40",
                            isItemDragging && "opacity-50",
                            isFolderDropTarget &&
                              "border-primary bg-primary/10 ring-2 ring-primary",
                          )}
                        >
                          <div className="flex items-start justify-between gap-2">
                            <Checkbox
                              checked={selectedIds.has(item.id)}
                              onCheckedChange={() => toggleSelect(item.id)}
                              aria-label={`Select ${item.name}`}
                            />
                            <ItemActionsMenu
                              item={item}
                              isTrash={navView === "trash"}
                              onPreview={() => setPreviewTarget(item)}
                              onDownload={() => void handleDownload(item)}
                              onShare={() => setShareTarget(item)}
                              onVersions={() => setVersionTarget(item)}
                              onRename={() => setRenameTarget(item)}
                              onMove={() => setMoveTargets([item])}
                              onTrash={() => void handleTrashItems([item.id])}
                              onRestore={() =>
                                void handleRestoreItems([item.id])
                              }
                              onDeleteForever={() =>
                                promptPermanentDelete([item.id], item.name)
                              }
                            />
                          </div>
                          <button
                            type="button"
                            onClick={() => handleOpenItem(item)}
                            aria-label={
                              isFolder
                                ? `Open ${item.name}`
                                : `Preview ${item.name}`
                            }
                            className="group/preview relative flex aspect-[4/3] w-full cursor-pointer items-center justify-center overflow-hidden rounded-lg bg-muted/50 transition-colors hover:bg-muted/80 focus-visible:ring-2 focus-visible:ring-ring focus-visible:outline-none"
                          >
                            {item.type === "FILE" &&
                            item.thumbnailUrl &&
                            !failedThumbIds.has(item.id) ? (
                              // biome-ignore lint/performance/noImgElement: short-lived presigned S3 thumbnail URL
                              <img
                                src={item.thumbnailUrl}
                                alt={item.name}
                                draggable={false}
                                loading="lazy"
                                onError={() =>
                                  setFailedThumbIds((prev) => {
                                    const next = new Set(prev);
                                    next.add(item.id);
                                    return next;
                                  })
                                }
                                className="h-full w-full object-cover transition-transform duration-200 group-hover/preview:scale-[1.03]"
                              />
                            ) : (
                              <>
                                <ItemIcon
                                  item={item}
                                  className="size-10 transition-transform duration-200 group-hover/preview:scale-105"
                                />
                                {item.thumbnailStatus === "PENDING" && (
                                  <span
                                    title="Generating thumbnail"
                                    className="absolute right-1.5 bottom-1.5 rounded-full bg-background/80 p-1 text-muted-foreground shadow-xs"
                                  >
                                    <Loader2 className="size-3 animate-spin" />
                                  </span>
                                )}
                              </>
                            )}
                          </button>
                          <div className="w-full space-y-0.5">
                            <p className="truncate text-sm font-medium">
                              {item.name}
                            </p>
                            <p className="text-xs text-muted-foreground">
                              {item.type === "FOLDER"
                                ? "Folder"
                                : formatBytes(item.size)}
                            </p>
                          </div>
                        </li>
                      );
                    })}
                  </ul>
                )}
              </div>
            </ContextMenuTrigger>

            <ContextMenuContent className="w-52">
              {contextMenuTarget.kind === "item" ? (
                navView === "trash" ? (
                  <>
                    <ContextMenuLabel>
                      {contextMenuTarget.item.name}
                    </ContextMenuLabel>
                    <ContextMenuItem
                      onSelect={() =>
                        void handleRestoreItems([contextMenuTarget.item.id])
                      }
                    >
                      <RotateCcw />
                      Restore
                    </ContextMenuItem>
                    <ContextMenuSeparator />
                    <ContextMenuItem
                      variant="destructive"
                      onSelect={() =>
                        promptPermanentDelete(
                          [contextMenuTarget.item.id],
                          contextMenuTarget.item.name,
                        )
                      }
                    >
                      <Trash2 />
                      Delete forever
                    </ContextMenuItem>
                  </>
                ) : (
                  <>
                    <ContextMenuLabel>
                      {contextMenuTarget.item.name}
                    </ContextMenuLabel>
                    {contextMenuTarget.item.type === "FOLDER" ? (
                      <ContextMenuItem
                        onSelect={() => handleOpenItem(contextMenuTarget.item)}
                      >
                        <FolderOpen />
                        Open folder
                      </ContextMenuItem>
                    ) : (
                      <>
                        <ContextMenuItem
                          onSelect={() =>
                            setPreviewTarget(contextMenuTarget.item)
                          }
                        >
                          <Eye />
                          Preview
                        </ContextMenuItem>
                        <ContextMenuItem
                          onSelect={() =>
                            void handleDownload(contextMenuTarget.item)
                          }
                        >
                          <Download />
                          Download
                        </ContextMenuItem>
                        <ContextMenuItem
                          onSelect={() =>
                            setVersionTarget(contextMenuTarget.item)
                          }
                        >
                          <History />
                          Version history
                        </ContextMenuItem>
                      </>
                    )}
                    <ContextMenuItem
                      onSelect={() => setShareTarget(contextMenuTarget.item)}
                    >
                      {contextMenuTarget.item.type === "FOLDER" ? (
                        <Users />
                      ) : (
                        <Link2 />
                      )}
                      Share
                    </ContextMenuItem>
                    <ContextMenuSeparator />
                    <ContextMenuItem
                      onSelect={() => setRenameTarget(contextMenuTarget.item)}
                    >
                      <Pencil />
                      Rename
                    </ContextMenuItem>
                    <ContextMenuItem
                      onSelect={() => setMoveTargets([contextMenuTarget.item])}
                    >
                      <FolderInput />
                      Move to...
                    </ContextMenuItem>
                    <ContextMenuSeparator />
                    <ContextMenuItem
                      variant="destructive"
                      onSelect={() =>
                        void handleTrashItems([contextMenuTarget.item.id])
                      }
                    >
                      <Trash2 />
                      Move to trash
                    </ContextMenuItem>
                  </>
                )
              ) : contextMenuTarget.kind === "multi" ? (
                navView === "trash" ? (
                  <>
                    <ContextMenuLabel>
                      {contextMenuTarget.items.length} items selected
                    </ContextMenuLabel>
                    <ContextMenuItem
                      onSelect={() =>
                        void handleRestoreItems(
                          contextMenuTarget.items.map((it) => it.id),
                        )
                      }
                    >
                      <RotateCcw />
                      Restore selected
                    </ContextMenuItem>
                    <ContextMenuSeparator />
                    <ContextMenuItem
                      variant="destructive"
                      onSelect={() =>
                        promptPermanentDelete(
                          contextMenuTarget.items.map((it) => it.id),
                        )
                      }
                    >
                      <Trash2 />
                      Delete forever
                    </ContextMenuItem>
                  </>
                ) : (
                  <>
                    <ContextMenuLabel>
                      {contextMenuTarget.items.length} items selected
                    </ContextMenuLabel>
                    <ContextMenuItem
                      onSelect={() => setMoveTargets(contextMenuTarget.items)}
                    >
                      <FolderInput />
                      Move to...
                    </ContextMenuItem>
                    <ContextMenuSeparator />
                    <ContextMenuItem
                      variant="destructive"
                      onSelect={() =>
                        void handleTrashItems(
                          contextMenuTarget.items.map((it) => it.id),
                        )
                      }
                    >
                      <Trash2 />
                      Move to trash
                    </ContextMenuItem>
                  </>
                )
              ) : contextMenuTarget.kind === "shared" ? (
                <>
                  <ContextMenuLabel>
                    {contextMenuTarget.entry.item.name}
                  </ContextMenuLabel>
                  <ContextMenuItem
                    onSelect={() =>
                      handleOpenItem(
                        contextMenuTarget.entry.item,
                        contextMenuTarget.entry.ownerSub,
                      )
                    }
                  >
                    {contextMenuTarget.entry.item.type === "FOLDER" ? (
                      <>
                        <FolderOpen />
                        Open folder
                      </>
                    ) : (
                      <>
                        <Eye />
                        Preview
                      </>
                    )}
                  </ContextMenuItem>
                  {contextMenuTarget.entry.item.type === "FILE" && (
                    <ContextMenuItem
                      onSelect={() =>
                        void handleDownload(
                          contextMenuTarget.entry.item,
                          contextMenuTarget.entry.ownerSub,
                        )
                      }
                    >
                      <Download />
                      Download
                    </ContextMenuItem>
                  )}
                  {contextMenuTarget.entry.role === "editor" && (
                    <>
                      <ContextMenuSeparator />
                      <ContextMenuItem
                        onSelect={() => {
                          setRenameSharedOwner(
                            contextMenuTarget.entry.ownerSub,
                          );
                          setRenameTarget(contextMenuTarget.entry.item);
                        }}
                      >
                        <Pencil />
                        Rename
                      </ContextMenuItem>
                    </>
                  )}
                </>
              ) : navView === "shared" && !debouncedSearch ? (
                <>
                  {sharedFolder && (
                    <>
                      <ContextMenuItem onSelect={() => setSharedFolder(null)}>
                        <Users />
                        Back to Shared with me
                      </ContextMenuItem>
                      <ContextMenuSeparator />
                    </>
                  )}
                  <ContextMenuItem onSelect={() => void refreshAll()}>
                    <RefreshCw />
                    Refresh
                  </ContextMenuItem>
                </>
              ) : navView === "trash" ? (
                <>
                  {items.length > 0 && (
                    <ContextMenuItem onSelect={toggleSelectAll}>
                      <CheckSquare />
                      {selectedIds.size === items.length
                        ? "Deselect all"
                        : "Select all"}
                    </ContextMenuItem>
                  )}
                  <ContextMenuItem
                    onSelect={() =>
                      setLayout(layout === "list" ? "grid" : "list")
                    }
                  >
                    {layout === "list" ? <LayoutGrid /> : <List />}
                    {layout === "list"
                      ? "Switch to grid view"
                      : "Switch to list view"}
                  </ContextMenuItem>
                  <ContextMenuItem onSelect={() => void refreshAll()}>
                    <RefreshCw />
                    Refresh
                  </ContextMenuItem>
                  {items.length > 0 && (
                    <>
                      <ContextMenuSeparator />
                      <ContextMenuItem
                        variant="destructive"
                        onSelect={promptEmptyTrash}
                      >
                        <Trash2 />
                        Empty Trash
                      </ContextMenuItem>
                    </>
                  )}
                </>
              ) : (
                <>
                  <ContextMenuItem onSelect={() => setNewFolderOpen(true)}>
                    <FolderPlus />
                    New folder
                  </ContextMenuItem>
                  <ContextMenuItem
                    onSelect={() => fileInputRef.current?.click()}
                  >
                    <Upload />
                    Upload files
                  </ContextMenuItem>
                  <ContextMenuSeparator />
                  {items.length > 0 && (
                    <ContextMenuItem onSelect={toggleSelectAll}>
                      <CheckSquare />
                      {selectedIds.size === items.length
                        ? "Deselect all"
                        : "Select all"}
                    </ContextMenuItem>
                  )}
                  <ContextMenuItem
                    onSelect={() =>
                      setLayout(layout === "list" ? "grid" : "list")
                    }
                  >
                    {layout === "list" ? <LayoutGrid /> : <List />}
                    {layout === "list"
                      ? "Switch to grid view"
                      : "Switch to list view"}
                  </ContextMenuItem>
                  <ContextMenuItem onSelect={() => void refreshAll()}>
                    <RefreshCw />
                    Refresh
                  </ContextMenuItem>
                </>
              )}
            </ContextMenuContent>
          </ContextMenu>
        </main>
      </div>

      {/* Floating Upload Progress Queue */}
      {uploads.length > 0 && (
        <div className="fixed right-4 bottom-4 z-30 w-80 overflow-hidden rounded-xl border bg-background shadow-lg">
          <div className="flex items-center justify-between border-b px-3.5 py-2 text-xs font-medium">
            <span>Uploads ({uploads.length})</span>
            <button
              type="button"
              aria-label="Clear upload list"
              onClick={() => setUploads([])}
              className="text-muted-foreground hover:text-foreground"
            >
              <X className="size-3.5" />
            </button>
          </div>
          <div className="max-h-56 divide-y overflow-y-auto">
            {uploads.map((task) => (
              <div
                key={task.localId}
                className="space-y-1 px-3.5 py-2.5 text-xs"
              >
                <div className="flex items-center justify-between gap-2">
                  <span className="truncate font-medium">{task.name}</span>
                  {task.status === "uploading" ? (
                    <span className="flex shrink-0 items-center gap-1.5 text-muted-foreground">
                      <Loader2 className="size-3 animate-spin" />
                      <span>{task.progress}%</span>
                      <button
                        type="button"
                        aria-label={`Cancel upload of ${task.name}`}
                        onClick={() => handleCancelUpload(task.localId)}
                        className="rounded p-0.5 text-muted-foreground hover:bg-muted hover:text-foreground"
                      >
                        <X className="size-3" />
                      </button>
                    </span>
                  ) : task.status === "done" ? (
                    <CheckCircle2 className="size-3.5 shrink-0 text-emerald-600" />
                  ) : task.status === "cancelled" ? (
                    <span className="shrink-0 text-muted-foreground">
                      Cancelled
                    </span>
                  ) : (
                    <AlertCircle className="size-3.5 shrink-0 text-destructive" />
                  )}
                </div>
                {task.status === "uploading" && (
                  <>
                    <div className="h-1 w-full overflow-hidden rounded-full bg-muted">
                      <div
                        className="h-full bg-primary transition-all"
                        style={{ width: `${task.progress}%` }}
                      />
                    </div>
                    {task.multipart && task.totalParts && (
                      <p className="text-[11px] text-muted-foreground">
                        Multipart · {task.completedParts ?? 0}/{task.totalParts}{" "}
                        parts
                      </p>
                    )}
                  </>
                )}
                {task.error && <p className="text-destructive">{task.error}</p>}
              </div>
            ))}
          </div>
        </div>
      )}

      {/* Dialogs */}
      <NewFolderDialog
        open={newFolderOpen}
        onOpenChange={setNewFolderOpen}
        onCreate={async (name) => {
          await createDriveFolder(
            navView === "drive" ? currentFolderId : "root",
            name,
          );
          setStatusBanner(`Created folder "${name}".`);
          await refreshAll();
        }}
      />

      <RenameDialog
        item={renameTarget}
        onOpenChange={(open) => {
          if (!open) {
            setRenameTarget(null);
            setRenameSharedOwner(null);
          }
        }}
        onRename={async (item, newName) => {
          if (renameSharedOwner) {
            await renameSharedFile(renameSharedOwner, item.id, newName);
          } else {
            await updateDriveItem(item.id, { name: newName });
          }
          setStatusBanner(`Renamed to "${newName}".`);
          await refreshAll();
        }}
      />

      <MoveDialog
        items={moveTargets}
        onOpenChange={(open) => {
          if (!open) setMoveTargets([]);
        }}
        onMove={handleMoveItems}
      />

      <FilePreviewDialog
        item={previewTarget}
        sharedOwnerSub={previewSharedOwner ?? undefined}
        onOpenChange={(open) => {
          if (!open) {
            setPreviewTarget(null);
            setPreviewSharedOwner(null);
          }
        }}
        onDownload={(item) =>
          void handleDownload(item, previewSharedOwner ?? undefined)
        }
      />

      <ShareDialog
        item={shareTarget}
        onOpenChange={(open) => {
          if (!open) setShareTarget(null);
        }}
      />

      <VersionHistoryDialog
        item={versionTarget}
        onOpenChange={(open) => {
          if (!open) setVersionTarget(null);
        }}
        onUpdated={refreshAll}
      />

      {deleteDialog && (
        <ConfirmDeleteDialog
          open={Boolean(deleteDialog)}
          title={deleteDialog.title}
          description={deleteDialog.description}
          confirmLabel={deleteDialog.confirmLabel}
          onOpenChange={(open) => {
            if (!open) setDeleteDialog(null);
          }}
          onConfirm={deleteDialog.onConfirm}
        />
      )}
    </div>
  );
}

function SidebarButton({
  active,
  icon,
  label,
  isDropTarget,
  onDragOver,
  onDragLeave,
  onDrop,
  onClick,
}: {
  active: boolean;
  icon: React.ReactNode;
  label: string;
  isDropTarget?: boolean;
  onDragOver?: (e: DragEvent) => void;
  onDragLeave?: (e: DragEvent) => void;
  onDrop?: (e: DragEvent) => void;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      onClick={onClick}
      onDragOver={onDragOver}
      onDragLeave={onDragLeave}
      onDrop={onDrop}
      className={cn(
        "flex w-full items-center gap-2.5 rounded-lg px-3 py-2 text-sm font-medium transition-colors",
        active
          ? "bg-primary/10 text-primary"
          : "text-muted-foreground hover:bg-muted hover:text-foreground",
        isDropTarget && "bg-primary/15 text-primary ring-2 ring-primary",
      )}
    >
      {icon}
      <span>{label}</span>
    </button>
  );
}

function ItemActionsMenu({
  item,
  isTrash,
  onPreview,
  onDownload,
  onShare,
  onVersions,
  onRename,
  onMove,
  onTrash,
  onRestore,
  onDeleteForever,
}: {
  item: DriveItem;
  isTrash: boolean;
  onPreview: () => void;
  onDownload: () => void;
  onShare: () => void;
  onVersions: () => void;
  onRename: () => void;
  onMove: () => void;
  onTrash: () => void;
  onRestore: () => void;
  onDeleteForever: () => void;
}) {
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <Button
          type="button"
          variant="ghost"
          size="icon-sm"
          data-keep-selection="true"
          aria-label={`Actions for ${item.name}`}
        >
          <MoreVertical className="size-4" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" className="w-44">
        {isTrash ? (
          <>
            <DropdownMenuItem onSelect={onRestore}>
              <RotateCcw />
              Restore
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={onDeleteForever}>
              <Trash2 />
              Delete forever
            </DropdownMenuItem>
          </>
        ) : (
          <>
            {item.type === "FILE" && (
              <>
                <DropdownMenuItem onSelect={onPreview}>
                  <Eye />
                  Preview
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={onDownload}>
                  <Download />
                  Download
                </DropdownMenuItem>
                <DropdownMenuItem onSelect={onVersions}>
                  <History />
                  Version history
                </DropdownMenuItem>
              </>
            )}
            <DropdownMenuItem onSelect={onShare}>
              {item.type === "FOLDER" ? <Users /> : <Link2 />}
              Share
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={onRename}>
              <Pencil />
              Rename
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={onMove}>
              <FolderInput />
              Move to...
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem variant="destructive" onSelect={onTrash}>
              <Trash2 />
              Move to trash
            </DropdownMenuItem>
          </>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
