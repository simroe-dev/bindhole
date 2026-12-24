// The earlier versions of a zone, and how to get them back.
import { expect, test } from "vitest";
import type { ZoneHistory, ZoneVersion } from "../src/api/types";
import { click, open, record, serve, text, texts, zone } from "./helpers";

const path = "/zones/example.com";

function version(serial: number, more: Partial<ZoneVersion> = {}): ZoneVersion {
  return {
    id: `v${serial}`,
    replaced: "2026-01-02T03:04:05Z",
    serial,
    added: [],
    removed: [],
    settings: false,
    deletion: false,
    ...more,
  };
}

/** Serves a zone with this history, and the restore of each of its versions. */
function serveHistory(history: ZoneHistory) {
  const answers: Record<string, unknown> = {
    [`GET ${path}`]: zone,
    [`GET ${path}/records`]: { records: [] },
    [`GET ${path}/locks`]: { locks: [] },
    [`GET ${path}/history`]: history,
  };
  for (const { id } of history.versions) {
    answers[`POST ${path}/history/${id}/restore`] = zone;
  }
  return serve(answers);
}

test("restore a version from the zone page", async () => {
  const change = version(1002, {
    added: [{ ...record("1", "www", "A", "192.0.2.2"), ttl: 300 }],
    removed: [record("2", "old", "A", "192.0.2.9")],
    settings: true,
  });
  const { changes } = serveHistory({
    deleted: false,
    versions: [change],
    more: false,
  });
  await open(path);
  await click("History");
  expect(texts("h1")).toEqual(["History of example.com"]);
  expect(texts("li.name")).toEqual([
    "Added www A 192.0.2.2 (TTL 300)",
    "Removed old A 192.0.2.9",
  ]);
  expect(text()).toContain("The settings of the zone changed.");
  expect(text()).toContain("Before this change the zone had serial 1002.");

  await click("Restore the version with serial 1002");
  expect(text()).toContain("What it is now stays in the history.");
  await click("Restore");
  expect(changes).toEqual([{ request: `POST ${path}/history/v1002/restore` }]);
  expect(texts("h1")).toEqual(["example.com"]);
  expect(text()).toContain("The zone example.com is restored.");
  expect(text()).toContain("BIND does not use yet");
});

test("restore a deleted zone from the list of zones", async () => {
  const removed = [record("1", "www", "A", "192.0.2.2")];
  const { answers, changes } = serveHistory({
    deleted: true,
    versions: [version(1003, { removed, deletion: true })],
    more: false,
  });
  answers["GET /zones"] = { zones: [] };
  answers["GET /deleted-zones"] = { zones: ["example.com"] };
  await open("/zones");
  expect(texts("h2")).toEqual(["Deleted zones"]);
  await click("example.com");
  expect(text()).toContain("This zone is deleted.");
  expect(texts("h2")).toEqual([expect.stringMatching(/^Deleted /)]);
  expect(texts("li.name")).toEqual(["Removed www A 192.0.2.2"]);

  await click("Restore the version with serial 1003");
  expect(text()).not.toContain("What it is now stays in the history.");
  await click("Restore");
  expect(changes).toEqual([{ request: `POST ${path}/history/v1003/restore` }]);
  expect(texts("h1")).toEqual(["example.com"]);
});

test("a long change is cut short, and one without records says so", async () => {
  const added = Array.from({ length: 12 }, (_, i) =>
    record(String(i), `host${i}`, "A", "192.0.2.1"),
  );
  serveHistory({
    deleted: false,
    versions: [version(1002, { added }), version(1001)],
    more: false,
  });
  await open(`${path}/history`);
  expect(texts("li.name")).toHaveLength(10);
  expect(text()).toContain("and 2 more");
  expect(text()).toContain("No record changed.");
});

test("older changes come on demand", async () => {
  const { answers } = serveHistory({
    deleted: false,
    versions: [version(1002)],
    more: true,
  });
  answers[`GET ${path}/history?before=v1002`] = {
    deleted: false,
    versions: [version(1001)],
    more: false,
  };
  await open(`${path}/history`);
  await click("Show older changes");
  expect(texts("h2")).toHaveLength(2);
  expect(text()).not.toContain("Show older changes");
});

test("a zone without an earlier version", async () => {
  serveHistory({ deleted: false, versions: [], more: false });
  await open(`${path}/history`);
  expect(text()).toContain("bindhole has no earlier version of this zone.");
});

test("a zone that bindhole cannot read any more", async () => {
  const broken = "bindhole cannot edit it: line 9: $GENERATE is not supported.";
  const { answers, changes } = serveHistory({
    deleted: false,
    broken,
    versions: [version(1004, { unreadable: true })],
    more: false,
  });
  answers["GET /zones"] = { zones: [{ name: "example.com", error: broken }] };
  await open("/zones");
  await click("Restore an earlier version");
  expect(text()).toContain(broken);
  expect(text()).toContain("bindhole cannot read what this change led to.");
  await click("Restore the version with serial 1004");
  await click("Restore");
  expect(changes).toEqual([{ request: `POST ${path}/history/v1004/restore` }]);
});
