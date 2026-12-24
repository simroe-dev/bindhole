// Changes that a guardrail refuses, and the defaults for new zones.
import { expect, test } from "vitest";

import {
  button,
  click,
  field,
  fill,
  open,
  record,
  Refusal,
  serve,
  settle,
  text,
  texts,
  zone,
  zoneDefaults,
} from "./helpers";

const page = "/zones/example.com";
const refusal = new Refusal(
  409,
  "guardrail",
  "These CNAME records would point at nothing: alias CNAME www. Confirm the change to make it anyway.",
);

function serveZone() {
  const records = [record("id1", "www", "A", "192.0.2.1")];
  return serve({
    [`GET ${page}`]: zone,
    [`GET ${page}/records`]: { records },
    [`GET ${page}/locks`]: { locks: [] },
    [`DELETE ${page}/records/id1`]: refusal,
    [`DELETE ${page}/records/id1?ignore_guardrails=true`]: undefined,
    [`PUT ${page}/records/id1`]: refusal,
    [`PUT ${page}/records/id1?ignore_guardrails=true`]: refusal,
  });
}

test("a change that a guardrail refuses can be confirmed", async () => {
  const { changes } = serveZone();
  await open(page);
  await click("Delete www A");
  await click("Delete");
  expect(text()).toContain("would point at nothing: alias CNAME www.");
  await click("Do it anyway");
  expect(changes.map((c) => c.request)).toEqual([
    `DELETE ${page}/records/id1`,
    `DELETE ${page}/records/id1?ignore_guardrails=true`,
  ]);
  expect(texts("dialog")).toEqual([]);
});

test("an edit takes the confirmation back", async () => {
  const { changes } = serveZone();
  await open(page);
  await click("Change www A");
  await click("Save");
  expect(button("Do it anyway")).toBeDefined();
  await fill({ "IPv4 address": "192.0.2.2" });
  await click("Save");
  expect(changes.map((c) => c.request)).toEqual([
    `PUT ${page}/records/id1`,
    `PUT ${page}/records/id1`,
  ]);
});

test("a record that breaks a guardrail says so", async () => {
  const problem = "Points at nothing: the zone has no records for web.";
  serve({
    [`GET ${page}`]: zone,
    [`GET ${page}/records`]: {
      records: [
        record("id1", "www", "A", "192.0.2.1"),
        { ...record("id2", "alias", "CNAME", "web"), problem },
      ],
    },
    [`GET ${page}/locks`]: { locks: [] },
  });
  await open(page);
  const icon = button(`Problem with alias CNAME: ${problem}`);
  expect(icon.title).toBe(problem);
  expect(texts("[aria-label^='Problem with']")).toHaveLength(1);
  expect(text()).not.toContain(problem);
  icon.click();
  await settle();
  expect(text()).toContain(problem);
});

test("a new zone gets the name servers of the defaults", async () => {
  const { changes } = serve({
    "GET /zones": { zones: [] },
    "GET /zone-defaults": {
      ...zoneDefaults,
      name_servers: ["ns1.example.org.", "ns2.example.org."],
      rname: "admin.example.org.",
    },
    "POST /zones": zone,
    [`GET ${page}`]: zone,
    [`GET ${page}/records`]: { records: [] },
    [`GET ${page}/locks`]: { locks: [] },
  });
  await open("/zones");
  await click("New zone");
  expect(text()).toContain("ns1.example.org., ns2.example.org.");
  expect(field("Mail address of the admin (optional)")).toBeDefined();
  await fill({ "Name of the zone": "example.com" });
  await click("Create");
  expect(changes).toEqual([
    { request: "POST /zones", body: { name: "example.com", records: [] } },
  ]);
});

test("a default name server in the new zone needs its address", async () => {
  const { changes } = serve({
    "GET /zones": { zones: [] },
    "GET /zone-defaults": {
      ...zoneDefaults,
      name_servers: ["ns1.example.com."],
    },
    "POST /zones": zone,
    [`GET ${page}`]: zone,
    [`GET ${page}/records`]: { records: [] },
    [`GET ${page}/locks`]: { locks: [] },
  });
  await open("/zones");
  await click("New zone");
  await fill({ "Name of the zone": "example.com" });
  await fill({ "Address of the name server": "192.0.2.53" });
  await click("Create");
  expect(changes[0]!.body).toEqual({
    name: "example.com",
    records: [
      {
        name: "ns1.example.com.",
        type: "A",
        data: ["192.0.2.53"],
        ttl: null,
      },
    ],
  });
});

test("the defaults for new zones are saved", async () => {
  const { changes } = serve({
    "GET /config/named": {
      file: "/etc/bind/named.conf",
      options: {},
      read_only: {},
      warnings: [],
      closed_by_default: [],
    },
    "PUT /zone-defaults": { ...zoneDefaults, default_ttl: 600 },
  });
  await open("/settings");
  await fill({
    "Name servers": " ns1.example.com. \n\n",
    "Mail address of the admin of new zones": "hostmaster@example.com",
    "Default TTL": "600",
  });
  await click("Save defaults");
  expect(changes).toEqual([
    {
      request: "PUT /zone-defaults",
      body: {
        ...zoneDefaults,
        name_servers: ["ns1.example.com."],
        rname: "hostmaster.example.com.",
        default_ttl: 600,
      },
    },
  ]);
  expect(text()).toContain("The defaults for new zones are saved.");
});
