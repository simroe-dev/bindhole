import { beforeEach, expect, test, vi } from "vitest";
import { api, zoneApi } from "../src/api";
import {
  ApiError,
  onSessionLost,
  request,
  setCsrfToken,
} from "../src/api/client";

const sessionLost = vi.fn();
beforeEach(() => {
  sessionLost.mockClear();
  onSessionLost(sessionLost);
  setCsrfToken("the token");
});

type Fetch = (url: string, init: RequestInit) => Promise<Response>;

/** Answers one request after the other, and returns what was sent. */
function answer(...responses: (Response | Error)[]) {
  const fetch = vi.fn<Fetch>(() => {
    const next = responses.shift() ?? new Error("one request too many");
    return next instanceof Error ? Promise.reject(next) : Promise.resolve(next);
  });
  vi.stubGlobal("fetch", fetch);
  return () =>
    fetch.mock.calls.map(([url, { method, body, headers }]) => ({
      request: `${method} ${url}`,
      body,
      token: new Headers(headers).get("X-CSRF-Token"),
    }));
}

const refusal = (status: number, key: string, message = key) =>
  Response.json({ error: { key, message } }, { status });

test("reading", async () => {
  const sent = answer(Response.json({ zones: [] }));
  expect(await api.listZones()).toEqual([]);
  expect(sent()).toEqual([
    { request: "GET /api/zones", body: null, token: null },
  ]);
});

test("changing", async () => {
  const sent = answer(
    Response.json({ id: "2" }),
    new Response(null, { status: 204 }),
  );
  const record = { name: "www", type: "A", data: ["192.0.2.1"], ttl: null };
  expect(await zoneApi.addRecord("example.com", record)).toEqual({ id: "2" });
  expect(
    await zoneApi.deleteRecord("0/25.2.0.192.in-addr.arpa", "a/b"),
  ).toBeUndefined();
  expect(sent()).toEqual([
    {
      request: "POST /api/zones/example.com/records",
      body: JSON.stringify(record),
      token: "the token",
    },
    {
      request: "DELETE /api/zones/0%2F25.2.0.192.in-addr.arpa/records/a%2Fb",
      body: null,
      token: "the token",
    },
  ]);
});

test("errors have the message of bindholed", async () => {
  answer(refusal(400, "invalid_record", "Wrong address."));
  const error = await request("GET", "/zones").catch((e: unknown) => e);
  expect(error).toBeInstanceOf(ApiError);
  expect(error).toMatchObject({
    status: 400,
    key: "invalid_record",
    message: "Wrong address.",
  });
  expect(sessionLost).not.toHaveBeenCalled();
});

test.each([
  ["no network", new TypeError("Failed to fetch"), 0],
  [
    "a proxy in front",
    new Response("<h1>Bad Gateway</h1>", { status: 502 }),
    502,
  ],
  ["another server", new Response("<h1>Hello</h1>"), 200],
  [
    "an error that is not one of bindholed",
    Response.json({ error: "no way" }, { status: 502 }),
    502,
  ],
])("no answer from bindholed: %s", async (_, response, status) => {
  answer(response);
  await expect(request("GET", "/zones")).rejects.toMatchObject({
    status,
    key: "no_answer",
    message: expect.stringContaining(
      "There is no answer from bindhole",
    ) as string,
  });
});

test("a request that gets no answer in time", async () => {
  const limit = new AbortController();
  const timeout = vi.spyOn(AbortSignal, "timeout");
  timeout.mockReturnValue(limit.signal);
  vi.stubGlobal(
    "fetch",
    (_url: string, { signal }: RequestInit) =>
      new Promise((_resolve, reject) => {
        signal?.addEventListener("abort", () => reject(new Error("aborted")));
      }),
  );
  const reading = api.listZones();
  limit.abort();
  await expect(reading).rejects.toMatchObject({ status: 0, key: "no_answer" });
  expect(timeout).toHaveBeenCalledWith(200_000);
});

test("a login in another tab", async () => {
  const sent = answer(
    refusal(403, "csrf"),
    Response.json({ session: { valid: true, csrf: "the new token" } }),
    new Response(null, { status: 204 }),
  );
  await api.control("reload");
  expect(sent()).toMatchObject([
    { request: "POST /api/bind/reload", token: "the token" },
    { request: "GET /api/auth/session" },
    { request: "POST /api/bind/reload", token: "the new token" },
  ]);
  expect(sessionLost).not.toHaveBeenCalled();
});

test("a refused token is fetched only once", async () => {
  answer(
    refusal(403, "csrf"),
    Response.json({ session: { valid: true, csrf: "the new token" } }),
    refusal(403, "csrf", "Wrong token."),
  );
  await expect(api.control("reload")).rejects.toThrow("Wrong token.");
});

test("the session has ended", async () => {
  answer(refusal(401, "unauthorized", "Log in first."));
  await expect(api.listZones()).rejects.toThrow("Log in first.");
  expect(sessionLost).toHaveBeenCalledOnce();
});

test("a logout in another tab", async () => {
  answer(
    refusal(403, "csrf"),
    Response.json({ session: { valid: false } }),
    refusal(401, "unauthorized"),
  );
  await expect(api.control("reload")).rejects.toThrow();
  expect(sessionLost).toHaveBeenCalledOnce();
});
