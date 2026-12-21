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

export interface DownloadUrlResponse {
  url: string;
  expiresIn: number;
  item: DriveItem;
}

export interface ShareLink {
  token: string;
  itemId: string;
  url: string;
  createdAt: string;
  expiresAt?: string;
}

export interface PublicShareFile {
  token: string;
  name: string;
  mimeType?: string;
  size: number;
  updatedAt: string;
  expiresAt?: string;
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
): Promise<{ share: ShareLink }> {
  return driveRequest<{ share: ShareLink }>(
    `/api/items/${encodeURIComponent(itemId)}/share`,
    {
      method: "POST",
      body: JSON.stringify({ expiresInHours }),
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
): Promise<PublicDownloadResponse> {
  const response = await fetch(
    `${getPublicApiUrl()}/api/public/shares/${encodeURIComponent(token)}/download-url?disposition=${disposition}`,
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
        : "Could not generate download link.",
    );
  }
  return data as unknown as PublicDownloadResponse;
}

export function uploadToPresignedUrl(
  uploadUrl: string,
  file: File,
  headers: Record<string, string>,
  onProgress?: (percent: number) => void,
): Promise<void> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", uploadUrl, true);
    for (const [key, value] of Object.entries(headers)) {
      if (value) {
        xhr.setRequestHeader(key, value);
      }
    }

    xhr.upload.onprogress = (event) => {
      if (event.lengthComputable && event.total > 0 && onProgress) {
        onProgress(
          Math.min(100, Math.round((event.loaded / event.total) * 100)),
        );
      }
    };

    xhr.onload = () => {
      if (xhr.status >= 200 && xhr.status < 300) {
        onProgress?.(100);
        resolve();
      } else {
        reject(new Error(`Storage upload failed (HTTP ${xhr.status}).`));
      }
    };

    xhr.onerror = () => {
      reject(
        new Error(
          "Network error while uploading to S3. Check CORS and storage connectivity.",
        ),
      );
    };

    xhr.send(file);
  });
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
