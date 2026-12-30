// Shared fetch layer for the API client.
// The group files in this directory use it to call the backend.

export class ApiError extends Error {
  readonly status: number;
  /** Set only for errors the client must react to, such as `confirmation_required`. */
  readonly code?: string;

  constructor(status: number, message: string, code?: string) {
    super(message);
    this.name = "ApiError";
    this.status = status;
    this.code = code;
  }
}

export interface ApiFetchOptions extends RequestInit {
  cookie?: string;
}

export interface ApiRequestOptions {
  cookie?: string;
  signal?: AbortSignal;
}

function getApiBaseUrl(): string {
  if (typeof window !== "undefined") {
    return "";
  }
  const nodeProcess = (
    globalThis as { process?: { env?: Record<string, string | undefined> } }
  ).process;
  const raw = nodeProcess?.env?.GITLY_API_URL || "http://127.0.0.1:8080";
  return raw.replace(/\/+$/, "");
}

function normalizeApiPath(path: string): string {
  if (path.startsWith("http://") || path.startsWith("https://")) {
    return path;
  }
  if (path.startsWith("/api/v1/") || path === "/api/v1") {
    return path;
  }
  if (path.startsWith("/")) {
    return `/api/v1${path}`;
  }
  return `/api/v1/${path}`;
}

export function buildQuery(
  params: Record<string, string | number | boolean | undefined | null>,
): string {
  const sp = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== null && value !== "") {
      sp.set(key, String(value));
    }
  }
  const qs = sp.toString();
  return qs ? `?${qs}` : "";
}

export function encodeSeg(value: string): string {
  return encodeURIComponent(value);
}

export async function apiFetch<T>(
  path: string,
  opts: ApiFetchOptions = {},
): Promise<T> {
  const {
    cookie,
    headers: initHeaders,
    method: rawMethod,
    body,
    ...rest
  } = opts;
  const method = (rawMethod || "GET").toUpperCase();
  const isServer = typeof window === "undefined";

  const normalized = normalizeApiPath(path);
  const url =
    normalized.startsWith("http://") || normalized.startsWith("https://")
      ? normalized
      : `${getApiBaseUrl()}${normalized}`;

  const headers = new Headers(initHeaders);
  if (!headers.has("Accept")) {
    headers.set("Accept", "application/json");
  }

  const isFormData =
    typeof FormData !== "undefined" && body instanceof FormData;
  if (
    body !== undefined &&
    body !== null &&
    !isFormData &&
    !headers.has("Content-Type")
  ) {
    headers.set("Content-Type", "application/json");
  }

  if (isServer) {
    if (cookie) {
      headers.set("Cookie", cookie);
    }
  } else {
    if (method !== "GET" && method !== "HEAD") {
      headers.set("X-Gitly-CSRF", "1");
    }
  }

  const response = await fetch(url, {
    ...rest,
    method,
    body,
    headers,
    ...(isServer ? {} : { credentials: "include" as RequestCredentials }),
  });

  if (response.status === 204) {
    return undefined as T;
  }

  const contentType = response.headers.get("content-type") || "";
  let payload: unknown = null;
  if (contentType.includes("application/json")) {
    try {
      payload = await response.json();
    } catch {
      payload = null;
    }
  } else {
    try {
      payload = await response.text();
    } catch {
      payload = null;
    }
  }

  if (!response.ok) {
    const errorMessage =
      payload &&
      typeof payload === "object" &&
      "error" in payload &&
      typeof (payload as { error: unknown }).error === "string"
        ? (payload as { error: string }).error
        : typeof payload === "string" && payload.trim().length > 0
          ? payload.trim()
          : response.statusText || `Request failed (${response.status})`;
    const errorCode =
      payload &&
      typeof payload === "object" &&
      "code" in payload &&
      typeof (payload as { code: unknown }).code === "string"
        ? (payload as { code: string }).code
        : undefined;
    throw new ApiError(response.status, errorMessage, errorCode);
  }

  return payload as T;
}

export function jsonRequest(
  method: string,
  body?: unknown,
  opts?: ApiRequestOptions,
): ApiFetchOptions {
  return {
    method,
    body: body === undefined ? undefined : JSON.stringify(body),
    cookie: opts?.cookie,
    signal: opts?.signal,
  };
}
