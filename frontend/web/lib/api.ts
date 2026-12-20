export interface AuthUser {
  sub: string;
  email: string;
  name?: string;
  picture?: string;
  emailVerified?: boolean;
  username?: string;
  hasPassword?: boolean;
  providers?: string[];
}

export interface AuthResponse {
  authenticated: boolean;
  user?: AuthUser;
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

async function apiRequest<T>(path: string, init?: RequestInit): Promise<T> {
  const response = await fetch(`${getPublicApiUrl()}${path}`, {
    ...init,
    credentials: "include",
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
