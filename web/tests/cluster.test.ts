import { expect, test, vi } from "vitest";
import type { Cluster } from "../src/api/types";
import {
  button,
  click,
  field,
  info,
  open,
  Refusal,
  serve,
  session,
  text,
} from "./helpers";

const alone: Cluster = {
  cluster: false,
  members: [],
  waiting: [],
  problems: {},
  conflicts: [],
};

const cluster: Cluster = {
  cluster: true,
  members: [
    { id: "A1", name: "ns1", url: "https://ns1:8443", self: true },
    {
      id: "B2",
      name: "ns2",
      url: "https://ns2:8443",
      problem: "the clocks of the two servers differ by 10m0s",
    },
  ],
  waiting: ["example.com"],
  problems: { "old.test": "bindhole cannot write its HINFO record of @." },
  conflicts: [
    {
      id: "c1",
      kind: "records",
      zone: "example.com",
      name: "www",
      type: "A",
      lost: { data: [["192.0.2.12"]], ttl: null },
      served: { data: [["192.0.2.33"]], ttl: null },
      server: "ns2",
      time: "2026-01-02T03:04:05Z",
      usable: true,
    },
    {
      id: "c3",
      kind: "replaced",
      zone: "old.example",
      lost: { "www A": { data: [["192.0.2.99"]], ttl: 60 } },
      served: { "www A": { data: [], ttl: null } },
      server: "ns2",
      time: "2026-01-02T03:04:05Z",
      usable: false,
    },
    {
      id: "c2",
      kind: "password",
      option: "viewer",
      lost: "*",
      served: "*",
      server: "ns2",
      time: "2026-01-02T03:04:05Z",
      usable: false,
    },
  ],
};

test("a server on its own can invite others", async () => {
  const join = "bindhole-join:abc";
  const { changes } = serve({
    "GET /cluster": alone,
    "POST /cluster/invite": { join, expires: "2026-01-02T04:04:05Z" },
  });
  await open("/settings/servers");
  expect(text()).toContain("This server works on its own.");
  await click("Add a server");
  expect(field("Join string").value).toBe(join);
  expect(changes).toEqual([{ request: "POST /cluster/invite", body: {} }]);
});

test("without TLS, the page says why nobody can join", async () => {
  serve({
    "GET /cluster": alone,
    "POST /cluster/invite": new Refusal(
      409,
      "cluster_needs_tls",
      "A cluster needs TLS.",
    ),
  });
  await open("/settings/servers");
  await click("Add a server");
  expect(text()).toContain("A cluster needs TLS.");
});

test("the servers, what is not in sync, and removing one", async () => {
  const { changes } = serve({
    "GET /cluster": cluster,
    "DELETE /cluster/members/B2": undefined,
  });
  await open("/settings/servers");
  const page = text();
  expect(page).toContain("ns1 https://ns1:8443 This server");
  expect(page).toContain("differ by 10m0s");
  expect(page).toContain("old.test: bindhole cannot write its HINFO");
  await click("Remove ns2");
  await click("Remove");
  expect(changes).toEqual([{ request: "DELETE /cluster/members/B2" }]);
});

test("a lost change can be used, after a guardrail anyway", async () => {
  const { answers, changes } = serve({
    "GET /cluster": cluster,
    "POST /cluster/conflicts/c1/use": new Refusal(
      409,
      "guardrail",
      "Clients still ask for www.",
    ),
    "DELETE /cluster/conflicts/c2": undefined,
  });
  answers["POST /cluster/conflicts/c1/use?ignore_guardrails=true"] = undefined;
  await open("/settings/servers");
  expect(text()).toContain("Not served: 192.0.2.12 (from ns2,");
  expect(text()).toContain("Served: 192.0.2.33");
  expect(text()).toContain(
    "Not served: www A 192.0.2.99 with the TTL 60 (from ns2,",
  );
  expect(text()).toContain("Served: www A no records");
  expect(text()).toContain("The viewer password of this web UI");
  expect(() =>
    button("Use this one instead: The viewer password of this web UI"),
  ).toThrow("there are 0");

  await click("Use this one instead: www A in example.com");
  await click("Use it");
  expect(text()).toContain("Clients still ask for www.");
  await click("Do it anyway");
  await click("Dismiss: The viewer password of this web UI");
  expect(changes.map((c) => c.request)).toEqual([
    "POST /cluster/conflicts/c1/use",
    "POST /cluster/conflicts/c1/use?ignore_guardrails=true",
    "DELETE /cluster/conflicts/c2",
  ]);
});

test("a viewer only looks", async () => {
  serve({
    "GET /cluster": cluster,
    "GET /auth/session": {
      session: { ...session.session, role: "viewer" },
    },
  });
  await open("/settings/servers");
  for (const name of [
    "Add a server",
    "Remove ns2",
    "Dismiss: www A in example.com",
  ]) {
    expect(() => button(name)).toThrow("there are 0");
  }
});

test("changes that wait for this server are applied by a reload", async () => {
  const waiting = { ...info, waiting: ["example.com", "option allow-query"] };
  const { answers, changes } = serve({
    "GET /info": waiting,
    "GET /zones": { zones: [] },
    "POST /bind/reload": undefined,
  });
  await open("/zones");
  expect(text()).toContain("example.com, the option allow-query.");
  const zone = { name: "arrived.test", records: 1, serial: 2, file: "f" };
  answers["GET /info"] = info;
  answers["GET /zones"] = { zones: [zone] };
  await click("Apply changes");
  expect(changes).toEqual([{ request: "POST /bind/reload" }]);
  expect(text()).toContain("arrived.test"); // the page loaded anew
});

test("a reload waits until the changes of other servers are in", async () => {
  let applied = false;
  const { answers } = serve({
    "GET /info": () => (applied ? info : { ...info, waiting: ["example.com"] }),
    "GET /zones": { zones: [] },
    "POST /bind/reload": undefined,
  });
  await open("/zones");
  const zone = { name: "arrived.test", records: 1, serial: 2, file: "f" };
  answers["GET /zones"] = { zones: [zone] };
  await click("Apply changes");
  // The server has answered, but not applied them yet.
  expect(text()).not.toContain("arrived.test");
  expect(text()).not.toContain("BIND uses all changes now.");
  applied = true;
  await vi.waitFor(() => expect(text()).toContain("arrived.test"), {
    timeout: 3000,
  });
  expect(text()).toContain("BIND uses all changes now.");
});

test("changes that stay waiting keep their banner", async () => {
  serve({
    "GET /info": { ...info, waiting: ["example.com"] },
    "GET /zones": { zones: [] },
    "POST /bind/reload": undefined,
  });
  await open("/zones");
  vi.useFakeTimers();
  button("Apply changes").click();
  await vi.advanceTimersByTimeAsync(60_000);
  expect(text()).toContain("wait until this one applies its own");
  expect(text()).not.toContain("BIND uses all changes now.");
  const apply = button("Apply changes");
  expect(apply.getAttribute("aria-disabled")).toBe("false");
});
