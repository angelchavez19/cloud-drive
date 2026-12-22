export type DriveLayoutPref = "list" | "grid";
export type DriveNavViewPref = "drive" | "recent" | "shared" | "trash";

export const PREF_KEYS = {
  layout: "cd_pref_layout",
  navView: "cd_pref_nav",
  shareExpiry: "cd_pref_share_expiry",
  theme: "cd_theme",
} as const;

const ONE_YEAR_SECONDS = 60 * 60 * 24 * 365;

export function parseLayoutPref(raw?: string | null): DriveLayoutPref {
  return raw === "grid" ? "grid" : "list";
}

export function parseNavViewPref(raw?: string | null): DriveNavViewPref {
  if (raw === "recent" || raw === "shared" || raw === "trash") {
    return raw;
  }
  return "drive";
}

export function parseShareExpiryPref(raw?: string | null): number {
  const num = Number(raw);
  if (num === 0 || num === 24 || num === 168 || num === 720) {
    return num;
  }
  return 168;
}

/**
 * Persists a UI view preference in both a first-party cookie (for flicker-free
 * SSR hydration on reload) and localStorage.
 */
export function saveViewPreference(key: string, value: string): void {
  if (typeof document !== "undefined") {
    const secure =
      typeof window !== "undefined" && window.location.protocol === "https:"
        ? "; Secure"
        : "";
    // biome-ignore lint/suspicious/noDocumentCookie: intentional first-party non-sensitive UI view preference cookie for SSR hydration
    document.cookie = `${encodeURIComponent(key)}=${encodeURIComponent(value)}; Path=/; Max-Age=${ONE_YEAR_SECONDS}; SameSite=Lax${secure}`;
  }
  if (typeof window !== "undefined") {
    try {
      window.localStorage.setItem(key, value);
    } catch {
      // Ignore storage quota / private-mode restrictions
    }
  }
}

export function readClientPreference(key: string): string | null {
  if (typeof window !== "undefined") {
    try {
      const fromStorage = window.localStorage.getItem(key);
      if (fromStorage !== null) return fromStorage;
    } catch {
      // Ignore storage restrictions
    }
  }
  if (typeof document !== "undefined") {
    const prefix = `${encodeURIComponent(key)}=`;
    for (const part of document.cookie.split(";")) {
      const trimmed = part.trim();
      if (trimmed.startsWith(prefix)) {
        return decodeURIComponent(trimmed.slice(prefix.length));
      }
    }
  }
  return null;
}
