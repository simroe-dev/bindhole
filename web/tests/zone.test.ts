// The page of one zone.
import { expect, test } from "vitest";
import type { DnsRecord } from "../src/api/types";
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
const pending = "BIND does not use them yet";

function serveZone(records: DnsRecord[], more: Record<string, unknown> = {}) {
  return serve({
    [`GET ${page}`]: zone,
    [`GET ${page}/records`]: () => ({ records }),
    [`GET ${page}/locks`]: { locks: [] },
    ...more,
  });
}

const few = () => [
  record("id1", "@", "NS", "ns1"),
  record("id2", "ns1", "A", "192.0.2.1"),
  { ...record("id3", "www", "A", "192.0.2.2"), ttl: 300 },
];

test("add a record", async () => {
  const records = few();
  const added = record("id4", "shop", "A", "192.0.2.3");
  const { changes } = serveZone(records, {
    [`POST ${page}/records`]: () => (records.push(added), added),
    "POST /bind/reload": undefined,
  });
  await open(page);
  expect(rows()).toEqual([
    "@ NS ns1 default",
    "ns1 A 192.0.2.1 default",
    "www A 192.0.2.2 300",
  ]);
  expect(text()).not.toContain(pending);

  await click("New record");
  await fill({ Name: "shop", "IPv4 address": " 192.0.2.3 " });
  expect(text()).toContain("In full: shop.example.com.");
  await click("Save");
  expect(changes).toEqual([
    {
      request: `POST ${page}/records`,
      body: { name: "shop", type: "A", data: ["192.0.2.3"], ttl: null },
    },
  ]);
  expect(texts("dialog")).toEqual([]);
  expect(rows()).toContain("shop A 192.0.2.3 default");
  expect(texts("tr.bg-raised")).toEqual([expect.stringContaining("shop")]);
  expect(text()).toContain(pending);

  await click("Apply changes");
  expect(changes[1]).toEqual({ request: "POST /bind/reload" });
  expect(text()).not.toContain(pending);
});

test("a mistake can be corrected", async () => {
  const message = 'Wrong address: "300.1.1.1" is not an IPv4 address.';
  const { answers, changes } = serveZone(few(), {
    [`POST ${page}/records`]: new Refusal(400, "invalid_record", message),
  });
  await open(page);
  await click("New record");
  await fill({ Name: "shop", "IPv4 address": "300.1.1.1" });
  await click("Save");
  expect(texts("dialog [role=alert]")).toEqual([message]);
  expect(field("Name").value).toBe("shop");
  expect(text()).not.toContain(pending);

  answers[`POST ${page}/records`] = record("id4", "shop", "A", "192.0.2.3");
  await fill({ "IPv4 address": "192.0.2.3" });
  await click("Save");
  expect(texts("dialog")).toEqual([]);
  expect(changes).toHaveLength(2);
});

test("change a record", async () => {
  const { changes } = serveZone(few(), {
    [`PUT ${page}/records/id3`]: record("id5", "www", "A", "192.0.2.4"),
  });
  await open(page);
  await click("Change www A");
  expect(field("Name").value).toBe("www");
  expect(field("IPv4 address").value).toBe("192.0.2.2");
  expect(field("TTL in seconds").value).toBe("300");
  expect(text()).toContain("5 minutes.");
  await fill({ "IPv4 address": "192.0.2.4", "TTL in seconds": "" });
  expect(text()).toContain("If this is empty: 1 hour.");
  await click("Save");
  expect(changes).toEqual([
    {
      request: `PUT ${page}/records/id3`,
      body: { name: "www", type: "A", data: ["192.0.2.4"], ttl: null },
    },
  ]);
});

test("delete a record, but only after a second click", async () => {
  const { changes } = serveZone(few(), {
    [`DELETE ${page}/records/id2`]: undefined,
  });
  await open(page);
  await click("Delete ns1 A");
  expect(texts("dialog p")).toEqual(["ns1 A 192.0.2.1"]);
  await click("Cancel");
  expect(texts("dialog")).toEqual([]);
  expect(changes).toEqual([]);
  await click("Delete ns1 A");
  await click("Delete");
  expect(texts("dialog")).toEqual([]);
  expect(changes).toEqual([{ request: `DELETE ${page}/records/id2` }]);
});

test("a record that someone else has changed", async () => {
  const records = few();
  serveZone(records, {
    [`DELETE ${page}/records/id2`]: () => {
      records[1] = record("id6", "ns1", "A", "192.0.2.9");
      return new Refusal(404, "record_not_found", "There is no such record.");
    },
  });
  await open(page);
  await click("Delete ns1 A");
  await click("Delete");
  expect(texts("dialog [role=alert]")).toEqual(["There is no such record."]);
  expect(rows()).toContain("ns1 A 192.0.2.9 default");
});

test("the fields depend on the type", async () => {
  const { changes } = serveZone(few(), {
    [`POST ${page}/records`]: record("id4", "@", "MX", "10", "mail"),
  });
  await open(page);
  await click("New record");
  await fill({ Type: "MX" });
  expect(field("Preference").value).toBe("10");
  await fill({ Name: "@", "Mail server": "mail" });
  await click("Save");
  expect(changes[0]!.body).toEqual({
    name: "@",
    type: "MX",
    data: ["10", "mail"],
    ttl: null,
  });

  await click("Change www A");
  await fill({ Type: "CNAME" });
  expect(field("Target").value).toBe("");
  await fill({ Type: "A" });
  expect(field("IPv4 address").value).toBe("192.0.2.2");
});

test("a TXT record keeps every space", async () => {
  const { changes } = serveZone(few(), {
    [`POST ${page}/records`]: record("id4", "@", "TXT", "a", "b"),
  });
  await open(page);
  await click("New record");
  await fill({ Type: "TXT", Name: "@", Text: " one " });
  expect(text()).not.toContain("The quotes will be a part of the text.");
  await click("Add another text");
  await fill({ "Text 2": '"two"' });
  expect(text()).toContain("The quotes will be a part of the text.");
  await click("Add another text");
  await click("Remove the last text");
  await click("Save");
  expect(changes[0]!.body).toMatchObject({ data: [" one ", '"two"'] });
});

test("parameters of an HTTPS record are typed into one field", async () => {
  const data = ["1", ".", "alpn=h2,h3", "port=443"];
  const { changes } = serveZone(few(), {
    [`POST ${page}/records`]: record("id4", "@", "HTTPS", ...data),
  });
  await open(page);
  await click("New record");
  await fill({ Type: "HTTPS", Name: "@" });
  await fill({ Parameters: "  alpn=h2,h3   port=443 " });
  await click("Save");
  expect(changes[0]!.body).toEqual({
    name: "@",
    type: "HTTPS",
    data,
    ttl: null,
  });
});

test("change a record with parameters", async () => {
  const data = ["1", "dns", "alpn=dot", "port=853"];
  const { changes } = serveZone(
    [...few(), record("id4", "_dns", "SVCB", ...data)],
    { [`PUT ${page}/records/id4`]: record("id5", "_dns", "SVCB", "1", "dns") },
  );
  await open(page);
  await click("Change _dns SVCB");
  expect(field("Target").value).toBe("dns");
  expect(field("Parameters").value).toBe("alpn=dot port=853");
  await fill({ Parameters: "" });
  await click("Save");
  expect(changes).toEqual([
    {
      request: `PUT ${page}/records/id4`,
      body: { name: "_dns", type: "SVCB", data: ["1", "dns"], ttl: null },
    },
  ]);
});

test("the strings of a NAPTR record can be empty", async () => {
  const data = ["100", "10", "", "", "", "_sip._udp"];
  const { changes } = serveZone(few(), {
    [`POST ${page}/records`]: record("id4", "@", "NAPTR", ...data),
  });
  await open(page);
  await click("New record");
  await fill({ Type: "NAPTR", Name: "@", Replacement: "_sip._udp" });
  expect(field("Flags").required).toBe(false);
  expect(field("Order").required).toBe(true);
  await click("Save");
  expect(changes[0]!.body).toEqual({
    name: "@",
    type: "NAPTR",
    data,
    ttl: null,
  });
});

test("all records with the same name and type have one TTL", async () => {
  serveZone([
    ...few(),
    { ...record("id4", "www", "A", "192.0.2.3"), ttl: 300 },
  ]);
  await open(page);
  await click("New record");
  await fill({ Name: "WWW" });
  expect(text()).toContain("If this is empty: 5 minutes. All A records");
  await fill({ Name: "other" });
  expect(text()).toContain("If this is empty: 1 hour.");
  expect(text()).not.toContain("All A records");
});

test("texts from a zone file are never HTML", async () => {
  const script = "<script>alert(1)</script>";
  serveZone([
    record("id1", "<b>x", "TXT", script),
    { ...record("id2", "host", "HINFO", '"PC"', '"none"'), read_only: true },
  ]);
  await open(page);
  expect(rows()).toEqual([
    `<b>x TXT "${script}" default`,
    'host HINFO "PC" "none" default read-only',
  ]);
  expect(document.querySelectorAll("td b, td script")).toHaveLength(0);
  expect(() => button("Change host HINFO")).toThrow("there are 0");
  await click("Delete <b>x TXT");
  expect(texts("dialog p")).toEqual([`<b>x TXT "${script}"`]);
});

test("search and pages", async () => {
  const records = Array.from({ length: 250 }, (_, i) =>
    record(`id${i}`, `host${i}`, i % 50 ? "A" : "AAAA", `data${i}`),
  );
  const added = record("new", "new", "A", "192.0.2.3");
  serveZone(records, {
    [`POST ${page}/records`]: () => (records.splice(220, 0, added), added),
  });
  await open(page);
  expect(rows()).toHaveLength(100);
  expect(text()).toContain("1 to 100 of 250");
  await click("Next");
  await click("Next");
  expect(rows()).toHaveLength(50);
  expect(text()).toContain("201 to 250 of 250");
  expect((button("Next") as HTMLButtonElement).disabled).toBe(true);

  await fill({ "Search in names and data": " DATA20" });
  expect(rows()).toHaveLength(11);
  await fill({ "Type of record": "AAAA" });
  expect(rows()).toEqual(["host200 AAAA data200 default"]);
  await fill({ "Search in names and data": "nothing" });
  expect(rows()).toEqual(["No record fits."]);

  // Whoever adds a record wants to see it.
  await click("New record");
  await fill({ Name: "new", "IPv4 address": "192.0.2.3" });
  await click("Save");
  expect(text()).toContain("201 to 251 of 251");
  expect(texts("tr.bg-raised")).toEqual([expect.stringContaining("new A")]);
  expect(field("Search in names and data").value).toBe("");
});

test("delete the only record of the last page", async () => {
  const records = Array.from({ length: 101 }, (_, i) =>
    record(`id${i}`, `host${i}`, "A", "192.0.2.1"),
  );
  serveZone(records, {
    [`DELETE ${page}/records/id100`]: () => void records.pop(),
  });
  await open(page);
  await click("Next");
  expect(rows()).toHaveLength(1);
  await click("Delete host100 A");
  await click("Delete");
  expect(rows()).toHaveLength(100);
});

test("addresses in a reverse zone", async () => {
  const path = "/zones/2.0.192.in-addr.arpa";
  const { changes } = serve({
    [`GET ${path}`]: { ...zone, name: "2.0.192.in-addr.arpa" },
    [`GET ${path}/records`]: {
      records: [record("id1", "25", "PTR", "mail.example.com.")],
    },
    [`POST ${path}/records`]: record("id2", "80", "PTR", "www.example.com."),
    [`GET ${path}/locks`]: { locks: [] },
  });
  await open(path);
  expect(texts("h1 + p")).toEqual(["192.0.2.0/24"]);
  expect(rows()).toEqual(["25 192.0.2.25 PTR mail.example.com. default"]);
  await click("New record");
  expect(field("Type").value).toBe("PTR");
  await fill({
    "Address or name": "192.0.2.80",
    "Host name": "www.example.com.",
  });
  expect(text()).toContain("In full: 80.2.0.192.in-addr.arpa.");
  await click("Save");
  expect(changes[0]!.body).toMatchObject({
    name: "80",
    data: ["www.example.com."],
  });
});

test("only changed settings of a zone are sent", async () => {
  const { changes } = serveZone(few(), { [`PUT ${page}`]: zone });
  await open(page);
  expect(text()).toContain("first.last@example.com");
  await click("Change");
  await fill({ Refresh: "7200" });
  expect(text()).toContain("2 hours. Secondary servers look for changes");
  await click("Save");
  await click("Change");
  await fill({
    "Mail address of the admin": "new.admin@example.com",
    "Default TTL": "600",
  });
  await click("Save");
  expect(changes.map((c) => c.body)).toEqual([
    { soa: { refresh: 7200 } },
    {
      soa: { rname: String.raw`new\.admin.example.com.` },
      default_ttl: 600,
    },
  ]);
});

test("delete a zone", async () => {
  const { changes } = serveZone(few(), {
    [`DELETE ${page}`]: undefined,
    "GET /zones": { zones: [] },
  });
  const { currentRoute } = await open(page);
  await click("Delete zone");
  expect(text()).toContain("This also deletes its 3 records.");
  await click("Delete");
  expect(changes).toEqual([{ request: `DELETE ${page}` }]);
  expect(currentRoute.value.path).toBe("/zones");
  expect(text()).toContain("The zone example.com is deleted.");
  expect(text()).toContain(pending);
});

test("a zone that bindhole cannot edit", async () => {
  const refusal = new Refusal(422, "unsupported", "$INCLUDE is not supported.");
  const { answers } = serve({
    [`GET ${page}`]: refusal,
    [`GET ${page}/records`]: refusal,
    [`GET ${page}/locks`]: refusal,
  });
  await open(page);
  expect(texts("[role=alert]")).toEqual([
    "$INCLUDE is not supported. Try again",
  ]);
  expect(() => button("New record")).toThrow("there are 0");
  expect(() => button("Delete zone")).toThrow("there are 0");
  answers[`GET ${page}`] = zone;
  answers[`GET ${page}/records`] = { records: few() };
  answers[`GET ${page}/locks`] = { locks: [] };
  await click("Try again");
  expect(texts("[role=alert]")).toEqual([]);
  expect(rows()).toHaveLength(3);
});

test("a dialog waits for the answer", async () => {
  let answer = () => {};
  const { changes } = serveZone(few(), {
    [`DELETE ${page}/records/id2`]: () =>
      new Promise<void>((done) => (answer = done)),
  });
  await open(page);
  await click("Delete ns1 A");
  await click("Delete");
  await click("Delete…");
  await click("Cancel");
  const dialog = document.querySelector("dialog")!;
  dialog.close(); // what Escape does
  await settle();
  expect(dialog.open).toBe(true);
  answer();
  await settle();
  expect(texts("dialog")).toEqual([]);
  expect(changes).toHaveLength(1);
});

const batch = `POST ${page}/records:batch`;

async function tick(name: string): Promise<void> {
  field(name).click();
  await settle();
}

test("delete several records at once", async () => {
  const records = few();
  const { changes } = serveZone(records, {
    [batch]: () => (records.splice(1), { records: [] }),
  });
  await open(page);
  expect(text()).not.toContain("selected");
  await tick("Select ns1 A 192.0.2.1");
  await tick("Select www A 192.0.2.2");
  expect(text()).toContain("2 records selected");

  await click("Delete selected");
  expect(texts("dialog li")).toEqual(["ns1 A 192.0.2.1", "www A 192.0.2.2"]);
  await click("Delete");
  expect(changes).toEqual([
    {
      request: batch,
      body: {
        changes: [
          { action: "delete", id: "id2" },
          { action: "delete", id: "id3" },
        ],
      },
    },
  ]);
  expect(texts("dialog")).toEqual([]);
  expect(rows()).toEqual(["@ NS ns1 default"]);
  expect(text()).not.toContain("selected");
  expect(text()).toContain(pending);
});

test("change the TTL of all records on the page", async () => {
  const text60 = { ...record("id4", "old", "HINFO", "x"), read_only: true };
  const { changes } = serveZone([...few(), text60], {
    [batch]: { records: [] },
  });
  await open(page);
  await tick("Select all records on this page");
  expect(text()).toContain("3 records selected"); // not the read-only one
  await click("Change TTL");
  expect(field("TTL in seconds").value).toBe(""); // they differ
  await fill({ "TTL in seconds": "60" });
  await click("Save");

  const replace = (id: string, name: string, type: string, value: string) => ({
    action: "replace",
    id,
    record: { name, type, data: [value], ttl: 60 },
  });
  expect(changes).toEqual([
    {
      request: batch,
      body: {
        changes: [
          replace("id1", "@", "NS", "ns1"),
          replace("id2", "ns1", "A", "192.0.2.1"),
          replace("id3", "www", "A", "192.0.2.2"),
        ],
      },
    },
  ]);
  expect(texts("dialog")).toEqual([]);
});

test("the TTL dialog starts with the shared TTL", async () => {
  const { changes } = serveZone(few(), { [batch]: { records: [] } });
  await open(page);
  await tick("Select www A 192.0.2.2");
  expect(text()).toContain("1 record selected");
  await click("Change TTL");
  expect(field("TTL in seconds").value).toBe("300");
  await fill({ "TTL in seconds": "" });
  await click("Save");
  const record = { name: "www", type: "A", data: ["192.0.2.2"], ttl: null };
  expect(changes).toEqual([
    {
      request: batch,
      body: { changes: [{ action: "replace", id: "id3", record }] },
    },
  ]);
});

test("a refused batch keeps the selection, a filter drops it", async () => {
  const message = "Change 1: named would not load the zone.";
  serveZone(few(), { [batch]: new Refusal(422, "zone_rejected", message) });
  await open(page);
  await tick("Select www A 192.0.2.2");
  await click("Delete selected");
  await click("Delete");
  expect(texts("dialog [role=alert]")).toEqual([message]);
  await click("Cancel");
  expect(text()).toContain("1 record selected");
  expect(text()).not.toContain(pending);

  await fill({ "Search in names and data": "ns1" });
  expect(text()).not.toContain("selected");
});

test("test a record", async () => {
  const path = `GET ${page}/answer?name=www&type=A`;
  const www = { name: "www.example.com.", ttl: 300, type: "A" };
  const { answers } = serveZone(few(), {
    [path]: {
      server: "127.0.0.1:53",
      status: "NOERROR",
      authoritative: true,
      records: [{ ...www, data: "192.0.2.2" }],
      authority: [],
    },
  });
  await open(page);
  await click("Test a record");
  await fill({ Name: " www ", Type: "A" });
  await click("Test");
  expect(texts("dialog li")).toEqual(["www.example.com. 300 A 192.0.2.2"]);
  expect(text()).toContain("named answers:");

  answers[path] = new Refusal(502, "no_answer", "named does not answer.");
  await click("Test");
  expect(texts("dialog [role=alert]")).toEqual(["named does not answer."]);
  expect(texts("dialog li")).toEqual([]);
  await click("Close");
  expect(document.querySelector("dialog")).toBeNull();
});
