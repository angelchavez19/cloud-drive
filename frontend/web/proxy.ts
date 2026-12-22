import { type NextRequest, NextResponse } from "next/server";
import { getInternalApiUrl } from "@/lib/api";

const ID_TOKEN_COOKIE = "cd_id_token";
const REFRESH_TOKEN_COOKIE = "cd_refresh_token";
const REFRESH_SKEW_SECONDS = 60;

function isTokenFresh(rawJwt: string | undefined): boolean {
  if (!rawJwt) return false;
  const parts = rawJwt.split(".");
  if (parts.length !== 3) return false;

  try {
    const base64 = parts[1].replace(/-/g, "+").replace(/_/g, "/");
    const padded = base64.padEnd(Math.ceil(base64.length / 4) * 4, "=");
    const payload = JSON.parse(atob(padded)) as { exp?: number };
    if (typeof payload.exp !== "number") return false;
    const nowSec = Math.floor(Date.now() / 1000);
    return payload.exp > nowSec + REFRESH_SKEW_SECONDS;
  } catch {
    return false;
  }
}

function parseSetCookiePair(setCookie: string): [string, string] | null {
  const firstSegment = setCookie.split(";", 1)[0];
  const eqIdx = firstSegment.indexOf("=");
  if (eqIdx <= 0) return null;
  const name = firstSegment.slice(0, eqIdx).trim();
  const value = firstSegment.slice(eqIdx + 1).trim();
  return name ? [name, value] : null;
}

/**
 * Transparently refreshes expired Cognito ID tokens before Server Components
 * render protected routes so reloading /drive after 1 hour keeps the user
 * signed in whenever cd_refresh_token is still valid.
 */
export async function proxy(request: NextRequest) {
  const idToken = request.cookies.get(ID_TOKEN_COOKIE)?.value;
  if (isTokenFresh(idToken)) {
    return NextResponse.next();
  }

  const refreshToken = request.cookies.get(REFRESH_TOKEN_COOKIE)?.value;
  if (!refreshToken) {
    return NextResponse.next();
  }

  const incomingCookieHeader = request.headers.get("cookie") || "";
  try {
    const refreshResp = await fetch(`${getInternalApiUrl()}/auth/refresh`, {
      method: "POST",
      headers: {
        cookie: incomingCookieHeader,
      },
      cache: "no-store",
    });

    if (!refreshResp.ok) {
      return NextResponse.next();
    }

    const setCookies = refreshResp.headers.getSetCookie();
    if (setCookies.length === 0) {
      return NextResponse.next();
    }

    // Merge rotated cookies into the forwarded request header so Server Components
    // read the fresh cd_id_token during this very SSR render.
    const merged = new Map<string, string>();
    for (const c of request.cookies.getAll()) {
      merged.set(c.name, c.value);
    }
    for (const raw of setCookies) {
      const pair = parseSetCookiePair(raw);
      if (pair) {
        if (pair[1] === "") {
          merged.delete(pair[0]);
        } else {
          merged.set(pair[0], pair[1]);
        }
      }
    }

    const forwardedHeaders = new Headers(request.headers);
    forwardedHeaders.set(
      "cookie",
      Array.from(merged.entries())
        .map(([k, v]) => `${k}=${v}`)
        .join("; "),
    );

    const response = NextResponse.next({
      request: {
        headers: forwardedHeaders,
      },
    });
    for (const raw of setCookies) {
      response.headers.append("set-cookie", raw);
    }
    return response;
  } catch {
    return NextResponse.next();
  }
}

export const config = {
  matcher: ["/drive/:path*", "/security/:path*", "/set-password/:path*"],
};
