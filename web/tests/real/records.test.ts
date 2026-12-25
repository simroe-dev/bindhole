// Locks, guardrails, history and changes of several records, on the server.
import { assert, expect, test } from "vitest";
import { button, click, field, fill, rows, settle } from "../helpers";
import {
  addRecord,
  apply,
  createZone,
  deleteZone,
  openLoggedIn,
  shows,
  soon,
} from "./server";

test("locked records stay, and a risky change needs a yes", async () => {
  await openLoggedIn("/zones");
  await createZone("locks.test");
  await addRecord({ Name: "www", "IPv4 address": "192.0.2.80" });
  await addRecord({ Type: "CNAME", Name: "shop", Target: "www" });
  await apply();

  await click("Lock www A");
  await fill({ "Why (optional)": "the web server" });
  await click("Lock");
  await shows("Locked: the web server");
  expect(() => button("Change www A")).toThrow();
  await click("Unlock www A");
  await click("Unlock");

  // The alias would point at nothing then, so the server asks first.
  await soon(() => button("Delete www A"));
  await click("Delete www A");
  await click("Delete");
  await shows("Confirm the change to make it anyway.");
  await click("Do it anyway");
  await soon(() => expect(rows()).not.toContain("www A 192.0.2.80 default"));
  await deleteZone("locks.test");
}, 120_000);

/** Restores what the zone was before the newest change in its history. */
async function restoreLatest(): Promise<void> {
  const newest = () =>
    document.querySelector<HTMLElement>(
      '[aria-label^="Restore the version with serial"]',
    );
  await soon(() => expect(newest()).not.toBeNull());
  const found = newest();
  assert(found);
  found.click();
  await settle();
  await click("Restore");
}

test("history brings a record back, and several go at once", async () => {
  await openLoggedIn("/zones");
  await createZone("history.test");
  await addRecord({ Name: "www", "IPv4 address": "192.0.2.80" });
  await click("Change www A");
  await fill({ "IPv4 address": "192.0.2.81" });
  await click("Save");
  await soon(() => expect(rows()).toContain("www A 192.0.2.81 default"));

  await soon(() => button("History"));
  await click("History");
  await shows("Removed www A 192.0.2.80");
  await restoreLatest();
  await shows("The zone history.test is restored.");
  await soon(() => expect(rows()).toContain("www A 192.0.2.80 default"));

  await addRecord({ Name: "mail", "IPv4 address": "192.0.2.25" });
  field("Select www A 192.0.2.80").click();
  field("Select mail A 192.0.2.25").click();
  await settle();
  await click("Delete selected");
  await click("Delete");
  await soon(() => expect(rows()).toHaveLength(2)); // the name server's
  await apply();
  await deleteZone("history.test");
}, 120_000);
