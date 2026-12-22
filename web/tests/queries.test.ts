// The counts of queries, and the query log.
import { expect, test, vi } from "vitest";
import type { QueryLog, Statistics } from "../src/api/types";
import {
  click,
  fill,
  open,
  record,
  Refusal,
  rows,
  serve,
  text,
  texts,
  zone,
} from "./helpers";

// Three points within the hour before the current one.
const history = [
  { time: "2026-01-02T02:15:00Z", queries: 3 },
  { time: "2026-01-02T02:45:00Z", queries: 7 },
  { time: "2026-01-02T03:00:00Z", queries: 11 },
];
const now = "2026-01-02T03:04:05Z";

const off: Statistics = { enabled: false, history: [] };
const counted: Statistics = {
  enabled: true,
  since: "2026-01-01T00:00:00Z",
  queries: 1234,
  types: { AAAA: 334, A: 900 },
  responses: { NOERROR: 800, NXDOMAIN: 200 },
  zones: {
    "other.test": { queries: 500, nxdomain: 40, types: { AAAA: 500 } },
    "example.com": { queries: 700, nxdomain: 100, types: { A: 700 } },
  },
  history,
};
const zones = {
  zones: [
    { name: "example.com", serial: 1, records: 3 },
    { name: "uncounted.test", serial: 1, records: 1 },
  ],
};
const log: QueryLog = {
  enabled: false,
  queries: [
    {
      time: "2026-01-02T03:03:05Z",
      client: "192.0.2.1",
      name: "www.example.com",
      type: "A",
      flags: "+E(0)K",
    },
  ],
};

test("the dashboard offers to count the queries", async () => {
  const { answers, changes } = serve({
    "GET /zones": zones,
    "GET /statistics": off,
    "PUT /statistics": undefined,
  });
  await open("/");
  expect(text()).toContain("BIND does not count queries yet.");
  answers["GET /statistics"] = counted;
  await click("Count queries");
  expect(changes).toEqual([
    { request: "PUT /statistics", body: { enabled: true } },
  ]);
  expect(text()).not.toContain("BIND does not count queries yet.");
  expect(text()).toContain("Stop counting");
});

test("the counts on the dashboard", async () => {
  vi.setSystemTime(now);
  serve({ "GET /zones": zones, "GET /statistics": counted });
  await open("/");
  expect(text()).toContain("Queries answered 1234 since BIND started");
  expect(text()).toContain("In the last 24 hours 21");
  expect(text()).toContain("Names not found 20% 200 answers said NXDOMAIN");
  // The busiest zone and the largest numbers come first.
  expect(rows().slice(-6)).toEqual([
    "example.com 700 100",
    "other.test 500 40",
    "A 900",
    "AAAA 334",
    "NOERROR 800",
    "NXDOMAIN 200",
  ]);
  expect(texts("details tbody tr")).toEqual([expect.stringMatching(/ 21$/)]);
});

test("why the queries are not counted", async () => {
  const message = "named does not answer on port 58053";
  serve({
    "GET /zones": zones,
    "GET /statistics": { enabled: true, error: message, history: [] },
    "PUT /statistics": new Refusal(502, "command_failed", "no such luck"),
  });
  await open("/");
  expect(text()).toContain(message);
  expect(text()).toContain("No history yet");
  await click("Stop counting");
  expect(text()).toContain("no such luck");
});

test("the counts in the list of zones", async () => {
  serve({ "GET /zones": zones, "GET /statistics": counted });
  await open("/zones");
  expect(rows()).toEqual(["example.com 3 1 700", "uncounted.test 1 1 –"]);
});

test("the count on the page of a zone", async () => {
  serve({
    "GET /zones/example.com": zone,
    "GET /zones/example.com/records": {
      records: [record("1", "www", "A", "192.0.2.1")],
    },
    "GET /zones/example.com/locks": { locks: [] },
    "GET /statistics": counted,
  });
  await open("/zones/example.com");
  expect(text()).toContain(
    "700 queries since BIND started, 100 of them for names that do not exist",
  );
});

test("the query log, and turning it on", async () => {
  const { answers, changes } = serve({
    "GET /zones": zones,
    "GET /querylog": log,
    "PUT /querylog": undefined,
  });
  await open("/queries");
  expect(text()).toContain("The query log is off");
  expect(rows()).toEqual([
    expect.stringMatching(/www\.example\.com A 192\.0\.2\.1 \+E\(0\)K$/),
  ]);
  answers["GET /querylog"] = { enabled: true, queries: [] };
  await click("Turn on the log");
  expect(changes).toEqual([
    { request: "PUT /querylog", body: { enabled: true } },
  ]);
  expect(text()).toContain("The query log is on");
  expect(text()).toContain("The journal has no queries of the last 24 hours.");
});

test("the queries of one zone", async () => {
  vi.setSystemTime(now);
  serve({
    "GET /zones": zones,
    "GET /querylog": log,
    "GET /querylog?zone=example.com": { enabled: true, queries: [] },
    "GET /statistics?zone=example.com": { ...counted, history },
  });
  const router = await open("/queries");
  expect(texts("details tbody tr")).toEqual([]);
  await fill({ Zone: "example.com" });
  expect(router.currentRoute.value.query).toEqual({ zone: "example.com" });
  expect(text()).toContain("The query log is on");
  expect(texts("details tbody tr")).toEqual([expect.stringMatching(/ 21$/)]);
});

test("a log that cannot be read", async () => {
  serve({
    "GET /zones": zones,
    "GET /querylog": { enabled: false, error: "no journal", queries: [] },
    "PUT /querylog": new Refusal(502, "command_failed", "rndc failed"),
  });
  await open("/queries");
  expect(text()).toContain("no journal");
  await click("Turn on the log");
  expect(text()).toContain("rndc failed");
});
