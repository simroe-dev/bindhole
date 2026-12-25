import { UserError } from "../lib/task";

/** Why a request failed. */
export class ApiError extends UserError {
  constructor(
    readonly status: number, // of HTTP, or 0 if there was no answer
    readonly key: string, // of bindholed, see docs/api.md
    message: string,
  ) {
    super(message);
  }
}

type Method = "GET" | "POST" | "PUT" | "DELETE";

// Longer than the slowest answer of bindholed, see WriteTimeout in web.go.
const requestTimeoutMs = 200_000;

interface Refusal {
  error: { key: string; message: string };
}

let csrfToken = "";
let sessionLost = () => {};

/** Sets the token that bindholed wants in every request other than GET. */
export function setCsrfToken(token: string): void {
  csrfToken = token;
}

/** Sets what happens when bindholed no longer accepts the session. */
export function onSessionLost(handler: () => void): void {
  sessionLost = handler;
}

/** "background" is for what the page asks by itself: it keeps no session up. */
export type Cause = "user" | "background";

interface RequestOptions {
  body?: unknown; // sent as JSON
  cause?: Cause;
}

/** Sends a request to bindholed and returns the JSON that it answers. */
export async function request<T>(
  method: Method,
  path: string,
  options: RequestOptions = {},
): Promise<T> {
  try {
    return await sendRefreshingToken<T>(method, path, options);
  } catch (error) {
    if (isRefusalFor(error, "unauthorized")) sessionLost();
    throw error;
  }
}

/** Sends once more, with the new token, if bindholed refuses the old one. */
async function sendRefreshingToken<T>(
  method: Method,
  path: string,
  options: RequestOptions,
): Promise<T> {
  try {
    return await send<T>(method, path, options);
  } catch (error) {
    if (!isRefusalFor(error, "csrf")) throw error;
    // Another tab logged in: the browser shares its cookie, not its token.
    setCsrfToken((await getSession()).csrf ?? "");
    return send<T>(method, path, options);
  }
}

function isRefusalFor(error: unknown, key: string): boolean {
  return error instanceof ApiError && error.key === key;
}

export interface Session {
  valid: boolean;
  role?: "admin" | "viewer"; // a viewer can only look
  csrf?: string;
  validity?: number; // seconds left without any request
}

export async function getSession(): Promise<Session> {
  return (await send<{ session: Session }>("GET", "/auth/session")).session;
}

async function send<T>(
  method: Method,
  path: string,
  { body, cause = "user" }: RequestOptions = {},
): Promise<T> {
  const headers: Record<string, string> = { Accept: "application/json" };
  if (method !== "GET") headers["X-CSRF-Token"] = csrfToken;
  if (cause === "background") headers["X-Background"] = "1";
  if (body !== undefined) headers["Content-Type"] = "application/json";

  let response: Response;
  let text: string;
  try {
    response = await fetch(`/api${path}`, {
      method,
      headers,
      body: body === undefined ? null : JSON.stringify(body),
      signal: AbortSignal.timeout(requestTimeoutMs),
    });
    text = await response.text();
  } catch {
    throw new ApiError(0, "no_answer", "There is no answer from bindhole.");
  }
  // Exemption: bindholed answers 204 only where T is void.
  if (response.status === 204) return undefined as T;
  const answer = parse(text);
  // Exemption: api/types.ts describes what bindholed answers.
  if (response.ok && answer !== undefined) return answer as T;
  if (isRefusal(answer)) {
    const { key, message } = answer.error;
    throw new ApiError(response.status, key, message);
  }
  // This comes from a proxy in between, or from Vite during development.
  throw new ApiError(
    response.status,
    "no_answer",
    `There is no answer from bindhole, only the status ${response.status} from a server in front of it.`,
  );
}

function isRefusal(answer: unknown): answer is Refusal {
  if (typeof answer !== "object" || answer === null || !("error" in answer)) {
    return false;
  }
  const { error } = answer;
  return (
    typeof error === "object" &&
    error !== null &&
    "key" in error &&
    typeof error.key === "string" &&
    "message" in error &&
    typeof error.message === "string"
  );
}

function parse(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return undefined;
  }
}
