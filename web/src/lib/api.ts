import type { Snapshot, Status } from "./types";

// The CSRF token comes back once, at sign-in. It is kept in localStorage so other tabs and
// reloads can send commands; it is useless without the HttpOnly session cookie (security.md §4).
const CSRF_KEY = "shub-csrf";

export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
  ) {
    super(message);
  }
}

async function call<T>(method: string, path: string, body?: unknown): Promise<T> {
  const headers: Record<string, string> = {};
  if (body !== undefined) headers["Content-Type"] = "application/json";
  const csrf = localStorage.getItem(CSRF_KEY);
  if (method !== "GET" && csrf) headers["X-CSRF-Token"] = csrf;
  const r = await fetch(`/api/v1${path}`, {
    method,
    headers,
    body: body === undefined ? undefined : JSON.stringify(body),
  });
  const data = r.status === 204 ? null : await r.json().catch(() => null);
  if (!r.ok) throw new ApiError(r.status, data?.error ?? r.statusText);
  return data as T;
}

export const getState = () => call<Snapshot>("GET", "/state");

export const getStatus = () => call<Status>("GET", "/status");

export const get = <T>(path: string) => call<T>("GET", path);
export const post = <T>(path: string, body: unknown) => call<T>("POST", path, body);
export const del = (path: string) => call<null>("DELETE", path);

export const command = (name: string, args?: Record<string, unknown>) =>
  call<unknown>("POST", "/commands", args ? { command: name, args } : { command: name });

// secret is a pairing code or a shub_ token.
export async function signIn(secret: string, name: string): Promise<void> {
  const body: Record<string, string> = secret.startsWith("shub_")
    ? { token: secret }
    : { code: secret };
  if (name) body.name = name;
  const r = await call<{ csrf_token: string }>("POST", "/session", body);
  localStorage.setItem(CSRF_KEY, r.csrf_token);
}

export async function signOut(): Promise<void> {
  try {
    await call<null>("DELETE", "/session");
  } finally {
    localStorage.removeItem(CSRF_KEY);
  }
}

// What a person should read for a failed request; no server detail beyond the status.
export function explain(e: unknown): string {
  if (!(e instanceof ApiError)) return "The hub isn't reachable.";
  switch (e.status) {
    case 401:
      return "Your sign-in has ended. Pair this browser again.";
    case 403:
      return e.message.includes("CSRF")
        ? "This browser's sign-in is incomplete. Sign out and pair again."
        : "Your access key can't do that.";
    case 422:
      return "The volume can't go that high from here.";
    case 429:
      return "Too many requests. Wait a moment and try again.";
    case 503:
    case 504:
      return "Soloist isn't responding.";
    default:
      return `That didn't work (${e.status}).`;
  }
}
