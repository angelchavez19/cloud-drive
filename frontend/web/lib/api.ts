export interface AuthUser {
  sub: string;
  email: string;
  name?: string;
  picture?: string;
  emailVerified?: boolean;
}

const DEFAULT_API_URL = "http://localhost:8080";

function stripTrailingSlash(url: string): string {
  return url.replace(/\/+$/, "");
}

export function getPublicApiUrl(): string {
  return stripTrailingSlash(
    process.env.NEXT_PUBLIC_API_URL?.trim() || DEFAULT_API_URL,
  );
}

export function getInternalApiUrl(): string {
  return stripTrailingSlash(
    process.env.API_INTERNAL_URL?.trim() ||
      process.env.NEXT_PUBLIC_API_URL?.trim() ||
      DEFAULT_API_URL,
  );
}

export function getGoogleLoginUrl(): string {
  return `${getPublicApiUrl()}/auth/login`;
}

export function getLogoutUrl(): string {
  return `${getPublicApiUrl()}/auth/logout`;
}
