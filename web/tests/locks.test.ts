// Locks on records, and zones from and to files.
import { assert, expect, test } from "vitest";
import type { DnsRecord, RecordLock } from "../src/api/types";
import {
  button,
  click,
  field,
  fill,
  open,
  record,
  Refusal,
  rows,
  serve,
  settle,
  text,
  texts,
  zone,
} from "./helpers";

const page = "/zones/example.com";

type Served = ReturnType<typeof serve>;

/** A zone whose www record the tests lock and unlock. */
function serveZone(
  locks: RecordLock[] = [],
  more: Record<string, unknown> = {},
): Served & { www: DnsRecord } {
  const www: DnsRecord = {
    ...record("id3", "www", "A", "192.0.2.2"),
    ttl: 300,
    lock: locks.find((lock) => lock.name === "www"),
  };
  const records = [
    record("id1", "@", "NS", "ns1"),
    record("id2", "ns1", "A", "192.0.2.1"),
    www,
  ];
  const served = serve({
    [`GET ${page}`]: zone,
    [`GET ${page}/records`]: () => ({ records }),
    [`GET ${page}/locks`]: () => ({ locks }),
    ...more,
  });
  return { ...served, www };
}

test("lock records", async () => {
  const locks: RecordLock[] = [];
  const lock = { name: "www", type: "A", comment: "web" };
  const { answers, changes, www } = serveZone(locks);
  answers[`POST ${page}/locks`] = () => {
    locks.push(lock);
    www.lock = lock;
    return lock;
  };
  await open(page);
  await click("Lock www A");
  expect(text()).toContain("Lock the A records of www?");
  await fill({ "Why (optional)": " web " });
  await click("Lock");
  expect(changes).toEqual([{ request: `POST ${page}/locks`, body: lock }]);
  expect(texts("dialog")).toEqual([]);
  expect(rows()).toContain("www Locked: web A 192.0.2.2 300");
  expect(() => button("Change www A")).toThrow();
  expect(() => field("Select www A 192.0.2.2")).toThrow();
  // Nothing in the zone changed, so BIND has nothing to reload.
  expect(text()).not.toContain("BIND does not use them yet");
});

test("unlock records", async () => {
  const locks = [{ name: "www", type: "A", comment: "web" }];
  const remove = `DELETE ${page}/locks?name=www&type=A`;
  const { answers, changes, www } = serveZone(locks);
  answers[remove] = () => {
    delete www.lock;
    locks.length = 0;
  };
  await open(page);
  await click("Unlock www A");
  expect(text()).toContain("Why they are locked: web");
  await click("Unlock");
  expect(changes).toEqual([{ request: remove }]);
  expect(() => button("Change www A")).not.toThrow();
});

test("a locked record is not selected with the others", async () => {
  serveZone([{ name: "www", type: "A" }]);
  await open(page);
  field("Select all records on this page").click();
  await settle();
  expect(text()).toContain("2 records selected");
});

test("a locked name without records", async () => {
  const locks = [{ name: "new", type: "CNAME" }];
  const remove = `DELETE ${page}/locks?name=new&type=CNAME`;
  const { changes } = serveZone(locks, {
    [remove]: () => {
      locks.length = 0;
    },
  });
  await open(page);
  expect(text()).toContain("new CNAME is locked and has no records");
  await click("Unlock new CNAME");
  await click("Unlock");
  expect(changes).toEqual([{ request: remove }]);
  expect(text()).not.toContain("has no records");
});

test("a lock that someone else was faster with", async () => {
  const message = "The A records of www are locked already.";
  const { www } = serveZone([], {
    [`POST ${page}/locks`]: new Refusal(409, "lock_exists", message),
  });
  await open(page);
  await click("Lock www A");
  www.lock = { name: "www", type: "A" };
  await click("Lock");
  expect(texts("dialog [role=alert]")).toEqual([message]);
  await click("Cancel");
  expect(() => button("Unlock www A")).not.toThrow();
});

test("export", async () => {
  serveZone();
  await open(page);
  const href = button("Export").getAttribute("href");
  expect(href).toBe(`/api${page}/file`);
});

/** Puts a file into the field of the dialog for a new zone. */
async function pickFile(file: File): Promise<void> {
  const input = field("Zone file");
  assert(input instanceof HTMLInputElement);
  const data = new DataTransfer();
  data.items.add(file);
  input.files = data.files;
  input.dispatchEvent(new Event("change"));
  await settle();
}

/** Opens the dialog for a new zone and chooses a file in it. */
async function chooseFile(file: File): Promise<void> {
  await open("/zones");
  await click("New zone");
  field("From a zone file").click();
  await settle();
  await pickFile(file);
}

/** A UI without zones, in which the tests create example.org. */
function serveNewZone(): Served {
  const created = { ...zone, name: "example.org" };
  return serve({
    "GET /zones": { zones: [] },
    "POST /zones": created,
    "GET /zones/example.org": created,
    "GET /zones/example.org/records": { records: [] },
    "GET /zones/example.org/locks": { locks: [] },
  });
}

test("a new zone from a file", async () => {
  const { changes } = serveNewZone();
  await chooseFile(new File(["$TTL 300\n"], "example.org.zone"));
  expect(field("Name of the zone").value).toBe("example.org");
  await click("Create");
  const body = { name: "example.org", file: "$TTL 300\n" };
  expect(changes).toEqual([{ request: "POST /zones", body }]);
});

test("a file that bindhole cannot take", async () => {
  const { changes } = serveNewZone();
  const bytes = new Uint8Array([0xff, 0xfe, 0x41]);
  await chooseFile(new File([bytes], "bad.zone"));
  await click("Create");
  expect(texts("dialog [role=alert]")).toEqual(["The file is not UTF-8 text."]);

  await pickFile(new File(["x".repeat((1 << 20) + 1)], "big.zone"));
  await click("Create");
  expect(texts("dialog [role=alert]")).toEqual([
    "The file is larger than 1 MiB.",
  ]);
  expect(changes).toEqual([]);
});
