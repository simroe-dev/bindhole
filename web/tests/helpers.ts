// Runs the whole UI against a fake bindholed; finds things by what users see.
import { createPinia } from "pinia";
import { afterEach, assert, expect, vi } from "vitest";
import { createApp, type App } from "vue";
import { createMemoryHistory } from "vue-router";
import AppRoot from "../src/App.vue";
import type { DnsRecord, Info, Zone, ZoneDefaults } from "../src/api/types";
import { createAppRouter } from "../src/router";

/** An answer with an error. */
export class Refusal {
  constructor(
    readonly status: number,
    readonly key: string,
    readonly message: string,
  ) {}
}

/** What was sent: the request as in docs/api.md without /api, and the JSON. */
export interface Call {
  request: string;
  body?: unknown;
}

const csrf = "the CSRF token";
export const session = { session: { valid: true, csrf } };
export const info: Info = {
  version: "1.2.3",
  named: {
    reachable: true,
    version: "BIND 9.20.30",
    config_file: "/etc/bind/named.conf",
    boot_time: "2026-01-02T03:04:05Z",
    last_configured: "2026-01-02T03:04:05Z",
    zones: 102,
    automatic_zones: 100,
    last_reload: "done",
    query_logging: false,
  },
  pending: "",
};

/** The defaults for new zones until someone sets them. */
export const zoneDefaults: ZoneDefaults = {
  name_servers: [],
  rname: "",
  default_ttl: 3600,
  refresh: 14400,
  retry: 3600,
  expire: 1209600,
  minimum: 3600,
};

let unexpected: string[] = [];

/**
 * Replaces fetch. An answer is JSON, a Refusal, undefined for "204 No Content",
 * or a function of the sent body that returns one. Returns the answers, which
 * tests may change, and the requests that change something.
 */
export function serve(more: Record<string, unknown> = {}) {
  let pending: Info["pending"] = "";
  const answers: Record<string, unknown> = {
    "GET /auth/session": session,
    "GET /info": () => ({ ...info, pending }),
    "GET /deleted-zones": { zones: [] },
    "GET /statistics": { enabled: false, history: [] },
    "GET /zone-defaults": zoneDefaults,
    ...more,
  };
  const changes: Call[] = [];
  vi.stubGlobal("fetch", async (url: string, init: RequestInit) => {
    const request = `${init.method} ${url.replace(/^\/api/, "")}`;
    const body: unknown =
      typeof init.body === "string" ? JSON.parse(init.body) : undefined;
    if (init.method !== "GET") {
      changes.push(body === undefined ? { request } : { request, body });
      const token = new Headers(init.headers).get("X-CSRF-Token");
      if (token !== csrf && request !== "POST /auth")
        unexpected.push(`${request} without the CSRF token`);
    }
    if (!(request in answers)) unexpected.push(request);
    let answer = answers[request];
    if (typeof answer === "function")
      answer = await (answer as (body: unknown) => unknown)(body);
    if (!(answer instanceof Refusal)) pending = pendingAfter(request, pending);
    if (answer === undefined) return new Response(null, { status: 204 });
    if (!(answer instanceof Refusal)) return Response.json(answer);
    const { status, key, message } = answer;
    return Response.json({ error: { key, message } }, { status });
  });
  return { answers, changes };
}

/** What bindholed says that BIND has to do, see contract.test.ts. */
export function pendingAfter(
  request: string,
  before: Info["pending"],
): Info["pending"] {
  if (/^POST \/bind\/(reload|restart)$/.test(request)) return "";
  // The statistics switch runs a reconfig itself, which covers no reload.
  if (/^(POST \/bind\/reconfig|PUT \/statistics)$/.test(request))
    return before === "reload" ? "reload" : "";
  const keeps = /^GET|\/auth|\/locks|\/cluster\/|\/zone-defaults$|\/querylog$/;
  if (keeps.test(request)) return before;
  const reconfig = /^(PUT \/config|DELETE \/zones\/[^/]*$)/.test(request);
  return reconfig && before !== "reload" ? "reconfig" : "reload";
}

let app: App | undefined;

/** Opens the UI at a path like /zones. */
export async function open(path: string) {
  document.body.innerHTML = `<div id="app"></div>`;
  const history = createMemoryHistory();
  history.replace(path);
  const router = createAppRouter(history);
  app = createApp(AppRoot).use(createPinia()).use(router);
  app.mount("#app");
  await settle();
  return router;
}

afterEach(() => {
  app?.unmount();
  app = undefined;
  vi.useRealTimers();
  localStorage.clear();
  const list = unexpected;
  unexpected = [];
  expect(list, "requests that the test does not know").toEqual([]);
});

/** Waits until the page has done all that it can do without another event. */
export async function settle(): Promise<void> {
  for (let i = 0; i < 3; i++) await new Promise((done) => setTimeout(done));
}

/** Unlike textContent, keeps the texts of the parts of an element apart. */
function textOf(element: Element): string {
  const parts: string[] = [];
  const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  while (walker.nextNode()) parts.push(walker.currentNode.nodeValue ?? "");
  return parts.join(" ").replaceAll(/\s+/g, " ").trim();
}

/** The text of the page, or of the elements that fit a selector. */
export const text = () => textOf(document.body);
export const texts = (selector: string) =>
  [...document.querySelectorAll(selector)].map(textOf);

/** The rows of the table, without header, checkboxes and buttons. */
export const rows = () =>
  [...document.querySelectorAll("tbody tr")].map((row) =>
    [...row.querySelectorAll("td")]
      .filter((cell) => !cell.querySelector("button, input"))
      .map(textOf)
      .filter(Boolean) // such as the place for a checkbox, without one
      .join(" "),
  );

function only<T>(found: T[], what: string): T {
  if (found.length === 1) return found[0]!;
  throw new Error(`there are ${found.length} of: ${what}\n${text()}`);
}

/** The place where the user can do something: an open dialog, or the page. */
const scope = () => document.querySelector("dialog[open]") ?? document.body;

export const button = (name: string) =>
  only(
    [...scope().querySelectorAll<HTMLElement>("button, a")].filter(
      (b) => (b.getAttribute("aria-label") ?? textOf(b)) === name,
    ),
    `button ${name}`,
  );

type Field = HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement;

export const field = (name: string) =>
  only(
    [...scope().querySelectorAll<Field>("input, select, textarea")].filter(
      (f) =>
        f.hasAttribute("aria-label")
          ? f.getAttribute("aria-label") === name
          : [...(f.labels ?? [])].some((l) => textOf(l) === name),
    ),
    `field ${name}`,
  );

export async function click(name: string): Promise<void> {
  button(name).click();
  await settle();
}

/** Fills in fields of a form, like {"IPv4 address": "192.0.2.1"}. */
export async function fill(values: Record<string, string>): Promise<void> {
  for (const [name, value] of Object.entries(values)) {
    const element = field(name);
    element.value = value;
    element.dispatchEvent(new Event("input", { bubbles: true }));
    element.dispatchEvent(new Event("change", { bubbles: true }));
    await settle();
  }
}

// --- things that several tests need ---

/** Puts a file into the field of the dialog for a new zone. */
export async function pickFile(file: File): Promise<void> {
  const input = field("Zone file");
  assert(input instanceof HTMLInputElement);
  const data = new DataTransfer();
  data.items.add(file);
  input.files = data.files;
  input.dispatchEvent(new Event("change"));
  await settle();
}

export function record(
  id: string,
  name: string,
  type: string,
  ...data: string[]
): DnsRecord {
  return { id, name, type, data, ttl: null };
}

export const zone: Zone = {
  name: "example.com",
  file: "/etc/bind/zones/example.com.zone",
  default_ttl: 3600,
  soa: {
    mname: "ns1.example.com.",
    rname: "first\\.last.example.com.",
    serial: 2026010200,
    refresh: 14400,
    retry: 3600,
    expire: 1209600,
    minimum: 3600,
  },
  records: 3,
  warnings: [],
};
