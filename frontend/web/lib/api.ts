export interface AuthUser {
  sub: string;
  email: string;
  name?: string;
  picture?: string;
  emailVerified?: boolean;
  username?: string;
  hasPassword?: boolean;
  mfaEnabled?: boolean;
  providers?: string[];
}

export interface AuthResponse {
  authenticated: boolean;
  mfaRequired?: boolean;
  challengeName?: string;
  message?: string;
  user?: AuthUser;
}

export interface MfaSetupResponse {
  secretCode: string;
  otpauthUrl: string;
}

export interface RegisterResponse {
  authenticated: boolean;
  requiresConfirmation: boolean;
  email?: string;
  message?: string;
  user?: AuthUser;
}

export interface PasswordSetupStatus {
  authenticated: boolean;
  allowed: boolean;
  requiresOAuth?: boolean;
  hasPassword?: boolean;
  email?: string;
  provider?: string;
  expiresAt?: string;
}

export class ApiError extends Error {
  readonly status: number;
  readonly code: string;
  readonly provider?: string;
  readonly email?: string;

  constructor(
    status: number,
    code: string,
    message: string,
    extra?: { provider?: string; email?: string },
  ) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
    this.provider = extra?.provider;
    this.email = extra?.email;
  }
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

export function getOAuthSetPasswordUrl(): string {
  return `${getPublicApiUrl()}/auth/login?intent=set_password`;
}

export function getLogoutUrl(): string {
  return `${getPublicApiUrl()}/auth/logout`;
}

let refreshPromise: Promise<boolean> | null = null;

export async function refreshSession(): Promise<boolean> {
  if (!refreshPromise) {
    refreshPromise = fetch(`${getPublicApiUrl()}/auth/refresh`, {
      method: "POST",
      credentials: "include",
    })
      .then((res) => res.ok)
      .catch(() => false)
      .finally(() => {
        refreshPromise = null;
      });
  }
  return refreshPromise;
}

export async function fetchWithAuthRefresh(
  input: string,
  init?: RequestInit,
): Promise<Response> {
  const first = await fetch(input, init);
  if (first.status !== 401) {
    return first;
  }
  const refreshed = await refreshSession();
  if (!refreshed) {
    return first;
  }
  return fetch(input, init);
}

async function apiRequest<T>(
  path: string,
  init?: RequestInit,
  options?: { autoRefresh?: boolean },
): Promise<T> {
  const url = `${getPublicApiUrl()}${path}`;
  const reqInit: RequestInit = {
    ...init,
    credentials: "include",
    headers: {
      ...(init?.body ? { "Content-Type": "application/json" } : {}),
      ...init?.headers,
    },
  };

  const response = options?.autoRefresh
    ? await fetchWithAuthRefresh(url, reqInit)
    : await fetch(url, reqInit);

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
          : "Something went wrong. Please try again.",
      {
        provider: typeof data.provider === "string" ? data.provider : undefined,
        email: typeof data.email === "string" ? data.email : undefined,
      },
    );
  }

  return data as T;
}

export function loginWithPassword(
  email: string,
  password: string,
): Promise<AuthResponse> {
  return apiRequest<AuthResponse>("/auth/login/password", {
    method: "POST",
    body: JSON.stringify({ email, password }),
  });
}

export function registerWithPassword(input: {
  name?: string;
  email: string;
  password: string;
}): Promise<RegisterResponse> {
  return apiRequest<RegisterResponse>("/auth/register", {
    method: "POST",
    body: JSON.stringify(input),
  });
}

export function confirmSignUp(
  email: string,
  code: string,
): Promise<{ confirmed: boolean; message: string }> {
  return apiRequest<{ confirmed: boolean; message: string }>("/auth/confirm", {
    method: "POST",
    body: JSON.stringify({ email, code }),
  });
}

export function resendConfirmationCode(
  email: string,
): Promise<{ sent: boolean; message: string }> {
  return apiRequest<{ sent: boolean; message: string }>(
    "/auth/confirm/resend",
    {
      method: "POST",
      body: JSON.stringify({ email }),
    },
  );
}

export async function getPasswordSetupStatus(): Promise<PasswordSetupStatus> {
  const response = await fetch(
    `${getPublicApiUrl()}/auth/password/setup/status`,
    {
      credentials: "include",
      cache: "no-store",
    },
  );
  const data = (await response.json().catch(() => ({
    authenticated: false,
    allowed: false,
  }))) as PasswordSetupStatus;
  return data;
}

export function completePasswordSetup(
  password: string,
): Promise<AuthResponse & { passwordCreated: boolean }> {
  return apiRequest<AuthResponse & { passwordCreated: boolean }>(
    "/auth/password/setup",
    {
      method: "POST",
      body: JSON.stringify({ password }),
    },
  );
}

export function requestPasswordReset(
  email: string,
): Promise<{ sent: boolean; message: string }> {
  return apiRequest<{ sent: boolean; message: string }>(
    "/auth/password/forgot",
    {
      method: "POST",
      body: JSON.stringify({ email }),
    },
  );
}

export function confirmPasswordReset(input: {
  email: string;
  code: string;
  newPassword: string;
}): Promise<{ reset: boolean; message: string }> {
  return apiRequest<{ reset: boolean; message: string }>(
    "/auth/password/reset",
    {
      method: "POST",
      body: JSON.stringify(input),
    },
  );
}

export function changePassword(input: {
  currentPassword: string;
  newPassword: string;
}): Promise<{ changed: boolean; message: string }> {
  return apiRequest<{ changed: boolean; message: string }>(
    "/auth/password/change",
    {
      method: "POST",
      body: JSON.stringify(input),
    },
    { autoRefresh: true },
  );
}

export function verifyLoginMfa(code: string): Promise<AuthResponse> {
  return apiRequest<AuthResponse>("/auth/login/mfa", {
    method: "POST",
    body: JSON.stringify({ code }),
  });
}

export function startMfaSetup(): Promise<MfaSetupResponse> {
  return apiRequest<MfaSetupResponse>(
    "/auth/mfa/setup",
    {
      method: "POST",
      body: JSON.stringify({}),
    },
    { autoRefresh: true },
  );
}

export function verifyMfaSetup(
  code: string,
  deviceName?: string,
): Promise<{ mfaEnabled: boolean; message: string }> {
  return apiRequest<{ mfaEnabled: boolean; message: string }>(
    "/auth/mfa/verify",
    {
      method: "POST",
      body: JSON.stringify({ code, ...(deviceName ? { deviceName } : {}) }),
    },
    { autoRefresh: true },
  );
}

export function disableMfa(input?: {
  currentPassword?: string;
  code?: string;
}): Promise<{ mfaEnabled: boolean; message: string }> {
  return apiRequest<{ mfaEnabled: boolean; message: string }>(
    "/auth/mfa/disable",
    {
      method: "POST",
      body: JSON.stringify(input ?? {}),
    },
    { autoRefresh: true },
  );
}
