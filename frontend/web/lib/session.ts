import { cookies } from "next/headers";
import { type AuthUser, getInternalApiUrl } from "./api";

interface MeResponse {
  authenticated: boolean;
  user?: AuthUser;
}

export async function getSessionUser(): Promise<AuthUser | null> {
  const cookieStore = await cookies();
  const cookieHeader = cookieStore
    .getAll()
    .map(({ name, value }) => `${name}=${value}`)
    .join("; ");

  if (!cookieHeader) {
    return null;
  }

  try {
    const response = await fetch(`${getInternalApiUrl()}/auth/me`, {
      headers: {
        cookie: cookieHeader,
      },
      cache: "no-store",
    });

    if (!response.ok) {
      return null;
    }

    const data = (await response.json()) as MeResponse;
    return data.authenticated && data.user ? data.user : null;
  } catch {
    return null;
  }
}
