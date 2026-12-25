// The real UI against a real bindholed and BIND, which `make e2e` starts. The
// other tests only know what tests/helpers.ts says about the API, and the tests
// in this folder find out if that is true.
import { expect, test } from "vitest";
import {
  button,
  click,
  field,
  fill,
  open,
  rows,
  text,
  texts,
} from "../helpers";
import { apply, password, shows, soon } from "./server";

test("from the login to a record that BIND serves, and back", async () => {
  await open("/zones");
  await soon(() => field("Password"));
  await fill({ Password: password });
  await click("Log in");
  await shows("BIND is running");

  await click("New zone");
  await fill({ "Name of the zone": "ui.test", "Name server": "ns1" });
  await fill({ "Address of the name server": "192.0.2.1" });
  await click("Create");
  await shows("The zone ui.test is ready.");

  await soon(() => button("New record"));
  await click("New record");
  await fill({ Name: "www", "IPv4 address": "192.0.2.80" });
  await click("Save");
  await soon(() => expect(rows()).toContain("www A 192.0.2.80 default"));
  await apply();

  await click("Test a record");
  await fill({ Name: "www", Type: "A" });
  await click("Test");
  await soon(() =>
    expect(texts("dialog li")).toEqual(["www.ui.test. 3600 A 192.0.2.80"]),
  );
  await click("Close");

  await click("Delete www A");
  await click("Delete");
  await soon(() => expect(rows()).toHaveLength(2));
  // The table changes a moment before the dialog closes, which hides the page.
  await soon(() => button("History"));
  await click("History");
  await shows("Removed www A 192.0.2.80");
  expect(text()).toContain("Added www A 192.0.2.80");

  await click("Zones");
  await soon(() => button("ui.test"));
  await click("ui.test");
  await soon(() => button("Delete zone"));
  await click("Delete zone");
  await click("Delete");
  await shows("The zone ui.test is deleted.");
  await apply();
}, 120_000);
