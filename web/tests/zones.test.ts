// The dashboard and the list of zones.
import { expect, test, vi } from "vitest";
import {
  button,
  click,
  field,
  fill,
  info,
  open,
  rows,
  serve,
  settle,
  text,
  texts,
  zone,
} from "./helpers";

const zones = [
  { name: "2.0.192.in-addr.arpa", serial: 7, records: 2 },
  { name: "broken.test", error: "line 4: $INCLUDE is not supported." },
  { name: "example.com", serial: 2026010200, records: 3 },
];

test("the dashboard", async () => {
  serve({ "GET /zones": { zones } });
  vi.setSystemTime("2026-01-04T04:00:00Z");
  await open("/");
  expect(texts(".panel").slice(0, 4)).toEqual([
    "BIND Running BIND 9.20.30",
    expect.stringMatching(/^Uptime of BIND 2 days since /),
    "Zones 3 Show all zones",
    "Records 5 in all zones",
  ]);
  expect(text()).toContain("bindhole cannot edit broken.test.");
  expect(text()).toContain("2, and 100 that BIND has by itself");
});

test("the dashboard while BIND is down", async () => {
  const named = { reachable: false, error: "connection refused" };
  serve({ "GET /zones": { zones: [] }, "GET /info": { ...info, named } });
  await open("/");
  expect(text()).toContain("bindhole cannot reach BIND: connection refused");
  expect(texts(".panel").slice(0, 2)).toEqual([
    "BIND Not reachable",
    "Uptime of BIND –",
  ]);
});

test("the dashboard stays up to date, but not in the background", async () => {
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval"] });
  const getInfo = vi.fn(() => info);
  serve({ "GET /zones": { zones }, "GET /info": getInfo });
  await open("/");
  expect(getInfo).toHaveBeenCalledTimes(1);
  vi.advanceTimersByTime(60_000);
  expect(getInfo).toHaveBeenCalledTimes(3);
  const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
  vi.advanceTimersByTime(60_000);
  expect(getInfo).toHaveBeenCalledTimes(3);
  hidden.mockRestore();
  await click("Zones");
  const before = getInfo.mock.calls.length;
  vi.advanceTimersByTime(60_000);
  expect(getInfo).toHaveBeenCalledTimes(before);
  await settle();
});

test("the list of zones", async () => {
  serve({ "GET /zones": { zones } });
  await open("/zones");
  expect(rows()).toEqual([
    "2.0.192.in-addr.arpa 192.0.2.0/24 2 7",
    "broken.test line 4: $INCLUDE is not supported.",
    "example.com 3 2026010200",
  ]);
  expect(button("example.com").getAttribute("href")).toBe("/zones/example.com");
  expect(() => button("broken.test")).toThrow("there are 0");
  for (const [search, count] of [
    ["EXAMPLE", 1],
    ["192.0.2", 1],
    ["", 3],
  ] as const) {
    await fill({ "Search for a zone": search });
    expect(rows()).toHaveLength(count);
  }
  await fill({ "Search for a zone": "other" });
  expect(rows()).toEqual(["No zone has this in its name."]);
});

test("a new zone with its name server in it", async () => {
  const { changes } = serve({
    "GET /zones": { zones: [] },
    "POST /zones": zone,
    "GET /zones/example.com": zone,
    "GET /zones/example.com/records": { records: [] },
    "GET /zones/example.com/locks": { locks: [] },
  });
  const { currentRoute } = await open("/zones");
  expect(text()).toContain("There are no zones yet.");
  await click("New zone");
  await fill({ "Name of the zone": " Example.com. ", "Name server": "ns1" });
  await fill({ "Address of the name server": "2001:db8::1" });
  await click("Create");
  expect(changes).toEqual([
    {
      request: "POST /zones",
      body: {
        name: "example.com",
        records: [
          { name: "@", type: "NS", data: ["ns1"], ttl: null },
          { name: "ns1", type: "AAAA", data: ["2001:db8::1"], ttl: null },
        ],
      },
    },
  ]);
  expect(currentRoute.value.path).toBe("/zones/example.com");
  expect(text()).toContain("The zone example.com is ready.");
  expect(text()).toContain("BIND does not use them yet");
  // A reconfig would keep a deleted zone of the same name.
  expect(localStorage.getItem("bindhole.pending")).toBe("reload");
});

test("a new zone with its name server elsewhere", async () => {
  const { changes } = serve({
    "GET /zones": { zones: [] },
    "POST /zones": zone,
    "GET /zones/example.com": zone,
    "GET /zones/example.com/records": { records: [] },
    "GET /zones/example.com/locks": { locks: [] },
  });
  await open("/zones");
  await click("New zone");
  await fill({
    "Name of the zone": "example.com",
    "Name server": "ns1.notexample.com.",
    "Mail address of the admin (optional)": "first.last@example.net",
  });
  expect(text()).not.toContain("Address of the name server");
  await click("Create");
  expect(changes[0]!.body).toEqual({
    name: "example.com",
    records: [
      { name: "@", type: "NS", data: ["ns1.notexample.com."], ttl: null },
    ],
    soa: { rname: String.raw`first\.last.example.net.` },
  });
});

test("a new reverse zone", async () => {
  const path = "/zones/2.0.192.in-addr.arpa";
  const reverse = { ...zone, name: "2.0.192.in-addr.arpa" };
  const { changes } = serve({
    "GET /zones": { zones: [] },
    "POST /zones": reverse,
    [`GET ${path}`]: reverse,
    [`GET ${path}/records`]: { records: [] },
    [`GET ${path}/locks`]: { locks: [] },
  });
  await open("/zones");
  await click("New zone");
  field("Addresses (reverse zone)").click();
  await settle();
  await fill({
    "Name server": "ns1.example.com.",
    "Mail address of the admin": "hostmaster@example.com",
    Network: "192.0.2.0/25",
  });
  await click("Create");
  expect(changes).toEqual([]);
  expect(text()).toContain("There are only reverse zones for /8, /16 and /24.");
  await fill({ Network: "192.0.2.0/24" });
  expect(text()).toContain("Name of the zone: 2.0.192.in-addr.arpa");
  await click("Create");
  expect(changes[0]!.body).toEqual({
    name: "2.0.192.in-addr.arpa",
    records: [{ name: "@", type: "NS", data: ["ns1.example.com."], ttl: null }],
    soa: { rname: "hostmaster.example.com." },
  });
});
