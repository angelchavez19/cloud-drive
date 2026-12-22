import { ApiError, fetchWithAuthRefresh, getPublicApiUrl } from "@/lib/api";

export type DriveView = "drive" | "recent" | "trash" | "search";

export interface DriveItem {
  id: string;
  parentId: string;
  type: "FOLDER" | "FILE";
  name: string;
  mimeType?: string;
  size: number;
  status: "PENDING" | "ACTIVE" | "TRASHED";
  thumbnailStatus?: "NONE" | "PENDING" | "READY" | "FAILED";
  thumbnailUrl?: string;
  createdAt: string;
  updatedAt: string;
  trashedAt?: string;
}

export interface Breadcrumb {
  id: string;
  name: string;
}

export interface DriveQuota {
  usedBytes: number;
  limitBytes: number;
  fileCount: number;
  maxUploadBytes: number;
  multipartThresholdBytes?: number;
  multipartPartSizeBytes?: number;
}

export interface ListItemsResponse {
  items: DriveItem[];
  breadcrumbs: Breadcrumb[];
  parentId: string;
  view: DriveView;
}

export interface UploadInitResponse {
  item: DriveItem;
  uploadUrl: string;
  method: string;
  headers: Record<string, string>;
  expiresIn: number;
}

export interface MultipartInitResponse {
  item: DriveItem;
  partSize: number;
  totalParts: number;
}

export interface MultipartPartUrl {
  partNumber: number;
  uploadUrl: string;
  expiresIn: number;
}

export interface CompletedPart {
  partNumber: number;
  etag: string;
}

export class UploadCancelledError extends Error {
  constructor() {
    super("Upload cancelled.");
    this.name = "UploadCancelledError";
  }
}

export interface DownloadUrlResponse {
  url: string;
  expiresIn: number;
  item: DriveItem;
}

export interface ShareLink {
  token: string;
  itemId: string;
  url: string;
  hasPassword?: boolean;
  createdAt: string;
  expiresAt?: string;
}

export interface PublicShareFile {
  token: string;
  name: string;
  mimeType?: string;
  size: number;
  hasPassword?: boolean;
  updatedAt: string;
  expiresAt?: string;
}

export interface CollaboratorGrant {
  ownerSub: string;
  ownerEmail: string;
  itemId: string;
  email: string;
  role: "viewer" | "editor";
  createdAt: string;
  updatedAt: string;
}

export interface ShareNotificationResult {
  requested: boolean;
  status: "not_requested" | "queued" | "sent" | "simulated" | "failed";
  provider?: string;
  shareUrl?: string;
  detail?: string;
}

export interface SharedWithMeItem {
  ownerSub: string;
  ownerEmail: string;
  role: "viewer" | "editor";
  sharedAt: string;
  item: DriveItem;
}

export interface SharedFolderListResponse {
  items: DriveItem[];
  breadcrumbs: Breadcrumb[];
  folder: DriveItem;
  ownerSub: string;
  ownerEmail: string;
  role: "viewer" | "editor";
}

export interface FileVersion {
  versionId: string;
  size: number;
  etag?: string;
  lastModified: string;
  isLatest: boolean;
}

export interface PublicDownloadResponse {
  url: string;
  expiresIn: number;
  file: PublicShareFile;
}

async function driveRequest<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetchWithAuthRefresh(`${getPublicApiUrl()}${path}`, {
    ...init,
    credentials: "include",
    cache: "no-store",
    headers: {
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...init?.headers,
    },
  });

  const data = (await response.json().catch(() => ({}))) as Record<
    string,
    unknown
  >;

  if (!response.ok) {
    throw new ApiError(
      response.status,
      typeof data.code === "string" ? data.code : "request_failed",
      typeof data.message === "string"
        ? data.message
        : typeof data.error === "string"
          ? data.error
          : "Request failed. Please try again.",
    );
  }

  return data as T;
}

export function listDriveItems(params: {
  view?: "drive" | "recent" | "trash";
  parentId?: string;
  q?: string;
}): Promise<ListItemsResponse> {
  const query = new URLSearchParams();
  if (params.view) query.set("view", params.view);
  if (params.parentId) query.set("parentId", params.parentId);
  if (params.q?.trim()) query.set("q", params.q.trim());
  const qs = query.toString();
  return driveRequest<ListItemsResponse>(`/api/items${qs ? `?${qs}` : ""}`);
}

export function listDriveFolders(): Promise<{ folders: DriveItem[] }> {
  return driveRequest<{ folders: DriveItem[] }>("/api/folders");
}

export function createDriveFolder(
  parentId: string,
  name: string,
): Promise<{ item: DriveItem }> {
  return driveRequest<{ item: DriveItem }>("/api/folders", {
    method: "POST",
    body: JSON.stringify({ parentId, name }),
  });
}

export function updateDriveItem(
  id: string,
  patch: { name?: string; parentId?: string },
): Promise<{ item: DriveItem }> {
  return driveRequest<{ item: DriveItem }>(
    `/api/items/${encodeURIComponent(id)}`,
    {
      method: "PATCH",
      body: JSON.stringify(patch),
    },
  );
}

export function trashDriveItem(id: string): Promise<{ trashed: boolean }> {
  return driveRequest<{ trashed: boolean }>(
    `/api/items/${encodeURIComponent(id)}`,
    { method: "DELETE" },
  );
}

export function restoreDriveItem(
  id: string,
): Promise<{ restored: boolean; item: DriveItem }> {
  return driveRequest<{ restored: boolean; item: DriveItem }>(
    `/api/items/${encodeURIComponent(id)}/restore`,
    { method: "POST" },
  );
}

export function deleteDriveItemPermanently(
  id: string,
): Promise<{ deleted: boolean }> {
  return driveRequest<{ deleted: boolean }>(
    `/api/items/${encodeURIComponent(id)}/permanent`,
    { method: "DELETE" },
  );
}

export function emptyDriveTrash(): Promise<{ deletedCount: number }> {
  return driveRequest<{ deletedCount: number }>("/api/trash", {
    method: "DELETE",
  });
}

export function initFileUpload(input: {
  parentId: string;
  name: string;
  mimeType: string;
  size: number;
}): Promise<UploadInitResponse> {
  return driveRequest<UploadInitResponse>("/api/files/upload-url", {
    method: "POST",
    body: JSON.stringify(input),
  });
}

export function completeFileUpload(id: string): Promise<{ item: DriveItem }> {
  return driveRequest<{ item: DriveItem }>(
    `/api/files/${encodeURIComponent(id)}/complete`,
    { method: "POST" },
  );
}

export function initMultipartUpload(input: {
  parentId: string;
  name: string;
  mimeType: string;
  size: number;
}): Promise<MultipartInitResponse> {
  return driveRequest<MultipartInitResponse>("/api/files/multipart/init", {
    method: "POST",
    body: JSON.stringify(input),
  });
}

export function getMultipartPartUrls(
  id: string,
  parts: Array<{ partNumber: number; size: number }>,
): Promise<{ parts: MultipartPartUrl[] }> {
  return driveRequest<{ parts: MultipartPartUrl[] }>(
    `/api/files/${encodeURIComponent(id)}/multipart/part-urls`,
    {
      method: "POST",
      body: JSON.stringify({ parts }),
    },
  );
}

export function completeMultipartUpload(
  id: string,
  parts: CompletedPart[],
): Promise<{ item: DriveItem }> {
  return driveRequest<{ item: DriveItem }>(
    `/api/files/${encodeURIComponent(id)}/multipart/complete`,
    {
      method: "POST",
      body: JSON.stringify({ parts }),
    },
  );
}

export function abortMultipartUpload(
  id: string,
): Promise<{ aborted: boolean }> {
  return driveRequest<{ aborted: boolean }>(
    `/api/files/${encodeURIComponent(id)}/multipart/abort`,
    { method: "POST" },
  );
}

export function getFileDownloadUrl(
  id: string,
  disposition: "attachment" | "inline" = "attachment",
): Promise<DownloadUrlResponse> {
  return driveRequest<DownloadUrlResponse>(
    `/api/files/${encodeURIComponent(id)}/download-url?disposition=${disposition}`,
  );
}

export function getDriveQuota(): Promise<DriveQuota> {
  return driveRequest<DriveQuota>("/api/storage/quota");
}

export function createShareLink(
  itemId: string,
  expiresInHours: number,
  password?: string,
): Promise<{ share: ShareLink }> {
  return driveRequest<{ share: ShareLink }>(
    `/api/items/${encodeURIComponent(itemId)}/share`,
    {
      method: "POST",
      body: JSON.stringify({
        expiresInHours,
        ...(password ? { password } : {}),
      }),
    },
  );
}

export function listItemShares(
  itemId: string,
): Promise<{ shares: ShareLink[] }> {
  return driveRequest<{ shares: ShareLink[] }>(
    `/api/items/${encodeURIComponent(itemId)}/shares`,
  );
}

export function revokeShareLink(token: string): Promise<{ revoked: boolean }> {
  return driveRequest<{ revoked: boolean }>(
    `/api/shares/${encodeURIComponent(token)}`,
    { method: "DELETE" },
  );
}

export function listItemCollaborators(
  itemId: string,
): Promise<{ collaborators: CollaboratorGrant[] }> {
  return driveRequest<{ collaborators: CollaboratorGrant[] }>(
    `/api/items/${encodeURIComponent(itemId)}/collaborators`,
  );
}

export function grantCollaborator(
  itemId: string,
  email: string,
  role: "viewer" | "editor",
  options?: { notify?: boolean; message?: string },
): Promise<{
  collaborator: CollaboratorGrant;
  notification?: ShareNotificationResult;
}> {
  return driveRequest<{
    collaborator: CollaboratorGrant;
    notification?: ShareNotificationResult;
  }>(`/api/items/${encodeURIComponent(itemId)}/collaborators`, {
    method: "POST",
    body: JSON.stringify({
      email,
      role,
      ...(options?.notify ? { notify: true } : {}),
      ...(options?.message ? { message: options.message } : {}),
    }),
  });
}

export function revokeCollaborator(
  itemId: string,
  email: string,
): Promise<{ revoked: boolean }> {
  return driveRequest<{ revoked: boolean }>(
    `/api/items/${encodeURIComponent(itemId)}/collaborators/${encodeURIComponent(email)}`,
    { method: "DELETE" },
  );
}

export function listSharedWithMe(): Promise<{ items: SharedWithMeItem[] }> {
  return driveRequest<{ items: SharedWithMeItem[] }>("/api/shared-with-me");
}

export function listSharedFolderItems(
  ownerSub: string,
  folderId: string,
): Promise<SharedFolderListResponse> {
  return driveRequest<SharedFolderListResponse>(
    `/api/shared/${encodeURIComponent(ownerSub)}/${encodeURIComponent(folderId)}/items`,
  );
}

export function listFileVersions(
  itemId: string,
): Promise<{ versions: FileVersion[] }> {
  return driveRequest<{ versions: FileVersion[] }>(
    `/api/files/${encodeURIComponent(itemId)}/versions`,
  );
}

export function initFileVersionUpload(
  itemId: string,
  input: { mimeType: string; size: number },
): Promise<UploadInitResponse> {
  return driveRequest<UploadInitResponse>(
    `/api/files/${encodeURIComponent(itemId)}/versions/upload-url`,
    {
      method: "POST",
      body: JSON.stringify(input),
    },
  );
}

export function completeFileVersionUpload(
  itemId: string,
  mimeType?: string,
): Promise<{ item: DriveItem }> {
  return driveRequest<{ item: DriveItem }>(
    `/api/files/${encodeURIComponent(itemId)}/versions/complete`,
    {
      method: "POST",
      body: JSON.stringify(mimeType ? { mimeType } : {}),
    },
  );
}

export function getFileVersionDownloadUrl(
  itemId: string,
  versionId: string,
  disposition: "attachment" | "inline" = "attachment",
): Promise<DownloadUrlResponse> {
  return driveRequest<DownloadUrlResponse>(
    `/api/files/${encodeURIComponent(itemId)}/versions/${encodeURIComponent(versionId)}/download-url?disposition=${disposition}`,
  );
}

export function restoreFileVersion(
  itemId: string,
  versionId: string,
): Promise<{ restored: boolean; item: DriveItem }> {
  return driveRequest<{ restored: boolean; item: DriveItem }>(
    `/api/files/${encodeURIComponent(itemId)}/versions/${encodeURIComponent(versionId)}/restore`,
    { method: "POST" },
  );
}

export function getSharedFileDownloadUrl(
  ownerSub: string,
  itemId: string,
  disposition: "attachment" | "inline" = "attachment",
): Promise<DownloadUrlResponse> {
  return driveRequest<DownloadUrlResponse>(
    `/api/shared/${encodeURIComponent(ownerSub)}/${encodeURIComponent(itemId)}/download-url?disposition=${disposition}`,
  );
}

export function renameSharedFile(
  ownerSub: string,
  itemId: string,
  name: string,
): Promise<{ item: DriveItem }> {
  return driveRequest<{ item: DriveItem }>(
    `/api/shared/${encodeURIComponent(ownerSub)}/${encodeURIComponent(itemId)}`,
    {
      method: "PATCH",
      body: JSON.stringify({ name }),
    },
  );
}

export async function getPublicShare(
  token: string,
): Promise<{ file: PublicShareFile }> {
  const response = await fetch(
    `${getPublicApiUrl()}/api/public/shares/${encodeURIComponent(token)}`,
    { cache: "no-store" },
  );
  const data = (await response.json().catch(() => ({}))) as Record<
    string,
    unknown
  >;
  if (!response.ok) {
    throw new ApiError(
      response.status,
      typeof data.code === "string" ? data.code : "not_found",
      typeof data.message === "string"
        ? data.message
        : "This shared link is invalid or has expired.",
    );
  }
  return data as unknown as { file: PublicShareFile };
}

export async function getPublicShareDownloadUrl(
  token: string,
  disposition: "attachment" | "inline" = "attachment",
  password?: string,
): Promise<PublicDownloadResponse> {
  const endpoint = `${getPublicApiUrl()}/api/public/shares/${encodeURIComponent(token)}/download-url`;
  const response = password
    ? await fetch(endpoint, {
        method: "POST",
        headers: { "Content-Type": "application/json" },
        body: JSON.stringify({ password, disposition }),
        cache: "no-store",
      })
    : await fetch(`${endpoint}?disposition=${disposition}`, {
        cache: "no-store",
      });
  const data = (await response.json().catch(() => ({}))) as Record<
    string,
    unknown
  >;
  if (!response.ok) {
    throw new ApiError(
      response.status,
      typeof data.code === "string" ? data.code : "not_found",
      typeof data.message === "string"
        ? data.message
        : "Could not generate download link.",
    );
  }
  return data as unknown as PublicDownloadResponse;
}

export function uploadToPresignedUrl(
  uploadUrl: string,
  body: Blob,
  headers: Record<string, string>,
  onProgress?: (loadedBytes: number, totalBytes: number) => void,
  signal?: AbortSignal,
): Promise<{ etag: string }> {
  return new Promise((resolve, reject) => {
    if (signal?.aborted) {
      reject(new UploadCancelledError());
      return;
    }

    const xhr = new XMLHttpRequest();
    xhr.open("PUT", uploadUrl, true);
    for (const [key, value] of Object.entries(headers)) {
      if (value) {
        xhr.setRequestHeader(key, value);
      }
    }

    const handleAbort = () => {
      xhr.abort();
    };
    signal?.addEventListener("abort", handleAbort, { once: true });

    const cleanup = () => {
      signal?.removeEventListener("abort", handleAbort);
    };

    xhr.upload.onprogress = (event) => {
      if (onProgress) {
        const total =
          event.lengthComputable && event.total > 0 ? event.total : body.size;
        onProgress(Math.min(event.loaded, total), total);
      }
    };

    xhr.onload = () => {
      cleanup();
      if (xhr.status >= 200 && xhr.status < 300) {
        onProgress?.(body.size, body.size);
        const etag = (xhr.getResponseHeader("ETag") || "").trim();
        resolve({ etag });
      } else {
        reject(new Error(`Storage upload failed (HTTP ${xhr.status}).`));
      }
    };

    xhr.onerror = () => {
      cleanup();
      reject(
        new Error(
          "Network error while uploading to S3. Check CORS and storage connectivity.",
        ),
      );
    };

    xhr.onabort = () => {
      cleanup();
      reject(new UploadCancelledError());
    };

    xhr.send(body);
  });
}

export interface MultipartProgress {
  percent: number;
  completedParts: number;
  totalParts: number;
}

export async function uploadFileMultipart(options: {
  parentId: string;
  file: File;
  signal?: AbortSignal;
  concurrency?: number;
  onProgress?: (progress: MultipartProgress) => void;
}): Promise<DriveItem> {
  const { parentId, file, signal, concurrency = 3, onProgress } = options;
  const mimeType = file.type || "application/octet-stream";

  const init = await initMultipartUpload({
    parentId,
    name: file.name,
    mimeType,
    size: file.size,
  });

  const { item, partSize, totalParts } = init;
  const completedParts: CompletedPart[] = [];
  const loadedByPart = new Map<number, number>();
  let completedCount = 0;

  const emitProgress = () => {
    if (!onProgress) return;
    let totalLoaded = 0;
    for (const bytes of loadedByPart.values()) {
      totalLoaded += bytes;
    }
    const percent =
      file.size > 0
        ? Math.min(99, Math.round((totalLoaded / file.size) * 100))
        : 100;
    onProgress({
      percent,
      completedParts: completedCount,
      totalParts,
    });
  };

  try {
    const batchSize = 10;
    for (
      let batchStart = 1;
      batchStart <= totalParts;
      batchStart += batchSize
    ) {
      if (signal?.aborted) {
        throw new UploadCancelledError();
      }

      const batchEnd = Math.min(totalParts, batchStart + batchSize - 1);
      const partRequests: Array<{ partNumber: number; size: number }> = [];
      for (let partNumber = batchStart; partNumber <= batchEnd; partNumber++) {
        const start = (partNumber - 1) * partSize;
        const end = Math.min(file.size, start + partSize);
        partRequests.push({ partNumber, size: end - start });
      }

      const { parts: presignedBatch } = await getMultipartPartUrls(
        item.id,
        partRequests,
      );

      let cursor = 0;
      const workerCount = Math.min(concurrency, presignedBatch.length);
      const workers = Array.from({ length: workerCount }, async () => {
        while (true) {
          const idx = cursor;
          cursor += 1;
          if (idx >= presignedBatch.length) return;

          const partInfo = presignedBatch[idx];
          const start = (partInfo.partNumber - 1) * partSize;
          const end = Math.min(file.size, start + partSize);
          const chunk = file.slice(start, end);

          let etag = "";
          let lastError: unknown;
          for (let attempt = 0; attempt < 3; attempt++) {
            if (signal?.aborted) {
              throw new UploadCancelledError();
            }
            try {
              const res = await uploadToPresignedUrl(
                partInfo.uploadUrl,
                chunk,
                {},
                (loaded) => {
                  loadedByPart.set(partInfo.partNumber, loaded);
                  emitProgress();
                },
                signal,
              );
              etag = res.etag;
              break;
            } catch (err) {
              if (err instanceof UploadCancelledError || signal?.aborted) {
                throw new UploadCancelledError();
              }
              lastError = err;
              if (attempt < 2) {
                await new Promise((r) => setTimeout(r, 500 * (attempt + 1)));
              }
            }
          }

          if (!etag) {
            throw (
              lastError ??
              new Error(
                `Missing ETag header for part ${partInfo.partNumber}. Ensure S3 CORS exposes the ETag header.`,
              )
            );
          }

          loadedByPart.set(partInfo.partNumber, chunk.size);
          completedCount += 1;
          completedParts.push({
            partNumber: partInfo.partNumber,
            etag,
          });
          emitProgress();
        }
      });

      await Promise.all(workers);
    }

    if (signal?.aborted) {
      throw new UploadCancelledError();
    }

    const { item: finalized } = await completeMultipartUpload(
      item.id,
      completedParts,
    );
    onProgress?.({
      percent: 100,
      completedParts: totalParts,
      totalParts,
    });
    return finalized;
  } catch (err) {
    // Always clean up S3 multipart upload & DynamoDB PENDING record on failure or cancel.
    await abortMultipartUpload(item.id).catch(() => {});
    throw err;
  }
}

export function formatBytes(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes <= 0) return "0 B";
  const units = ["B", "KB", "MB", "GB", "TB"];
  let value = bytes;
  let unitIndex = 0;
  while (value >= 1024 && unitIndex < units.length - 1) {
    value /= 1024;
    unitIndex += 1;
  }
  const precision = value >= 100 || unitIndex === 0 ? 0 : 1;
  return `${value.toFixed(precision)} ${units[unitIndex]}`;
}

export function formatDate(iso?: string): string {
  if (!iso) return "—";
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return "—";
  return new Intl.DateTimeFormat("en-US", {
    month: "short",
    day: "numeric",
    year: "numeric",
  }).format(date);
}

export type PreviewKind = "image" | "pdf" | "video" | "audio" | "text" | "none";

export function getPreviewKind(
  mimeType?: string,
  fileName?: string,
): PreviewKind {
  const mt = (mimeType || "").toLowerCase();
  if (mt.startsWith("image/")) return "image";
  if (mt === "application/pdf") return "pdf";
  if (mt.startsWith("video/")) return "video";
  if (mt.startsWith("audio/")) return "audio";
  if (
    mt.startsWith("text/") ||
    mt === "application/json" ||
    mt === "application/xml" ||
    mt === "application/javascript"
  ) {
    return "text";
  }
  const lower = (fileName || "").toLowerCase();
  if (
    lower.endsWith(".md") ||
    lower.endsWith(".txt") ||
    lower.endsWith(".json") ||
    lower.endsWith(".csv") ||
    lower.endsWith(".log")
  ) {
    return "text";
  }
  return "none";
}
