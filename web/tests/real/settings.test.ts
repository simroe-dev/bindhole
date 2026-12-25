// The options of BIND, the defaults for new zones and zone files, on the server.
import { assert, expect, test } from "vitest";
import { button, click, field, fill, pickFile, rows, settle } from "../helpers";
import { apply, deleteZone, openLoggedIn, shows, soon } from "./server";

test("options and defaults reach BIND and new zones", async () => {
  await openLoggedIn("/settings");
  await soon(() => field("Answer to a question for the version"));
  await fill({ "Answer to a question for the version": "text" });
  await fill({ Text: "bindhole e2e" });
  await click("Save options");
  await shows("The options are saved.");
  await apply();

  await fill({
    "Name servers": "ns1.defaults.test.",
    "Mail address of the admin of new zones": "admin@defaults.test",
  });
  await click("Save defaults");
  await shows("The defaults for new zones are saved.");
  await click("Zones");
  await soon(() => button("New zone"));
  await click("New zone");
  await shows("Empty for those from Settings: ns1.defaults.test.");
  await fill({ "Name of the zone": "new.defaults.test" });
  await click("Create");
  await soon(() => expect(rows()).toContain("@ NS ns1.defaults.test. default"));
  await apply();
  await deleteZone("new.defaults.test");

  await click("Settings");
  await soon(() => field("Name servers"));
  await fill({
    "Name servers": "",
    "Mail address of the admin of new zones": "",
  });
  await click("Save defaults");
  await fill({ "Answer to a question for the version": "none" });
  await click("Save options");
  await apply();
}, 120_000);

const zoneFile = `$TTL 300
@ SOA ns1 admin 1 3600 600 604800 300
@ NS ns1
ns1 A 192.0.2.1
www A 192.0.2.90
`;

test("a zone from a file, and its export", async () => {
  await openLoggedIn("/zones");
  await soon(() => button("New zone"));
  await click("New zone");
  field("From a zone file").click();
  await settle();
  await pickFile(new File([zoneFile], "import.test.zone"));
  await click("Create");
  await shows("The zone import.test is ready.");
  await soon(() => expect(rows()).toContain("www A 192.0.2.90 default"));

  await soon(() => button("Export")); // once the zone has been checked
  const link = button("Export").getAttribute("href");
  assert(link);
  const exported = await (await fetch(link)).text();
  expect(exported).toContain("192.0.2.90");
  await apply();
  await deleteZone("import.test");
}, 120_000);
