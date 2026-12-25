// What the tests against a real bindholed share, see `make e2e`.
import { assert, expect, vi } from "vitest";
import { button, click, fill, open, text } from "../helpers";

/** A value that make e2e puts into the environment. */
function setting(name: string): string {
  const value: unknown = import.meta.env[name];
  assert(typeof value === "string", `${name} is not set: run make e2e`);
  return value;
}

export const password = setting("BINDHOLE_PASSWORD");
export const viewerPassword = setting("BINDHOLE_VIEWER_PASSWORD");

/** Waits for what BIND and the checks of a change take their time for. */
export async function soon(check: () => unknown): Promise<void> {
  await vi.waitFor(check, { timeout: 15_000 });
}

/** Waits until the page shows the part. */
export async function shows(part: string): Promise<void> {
  await soon(() => expect(text()).toContain(part));
}

/** Opens the UI at a path, after the login if it asks for one. */
export async function openLoggedIn(
  path: string,
  secret = password,
): Promise<void> {
  await open(path);
  await soon(() => expect(text()).toMatch(/Log in|Log out/));
  if (text().includes("Log out")) return;
  await fill({ Password: secret });
  await click("Log in");
  await shows("Log out");
}

/** Has BIND use the changes, as the banner offers. */
export async function apply(): Promise<void> {
  await soon(() => button("Apply changes"));
  await click("Apply changes");
  await shows("BIND uses all changes now.");
  await soon(() => expect(text()).not.toContain("does not use yet"));
}

/** Adds a zone with the name server ns1, from the list of zones. */
export async function createZone(name: string): Promise<void> {
  await soon(() => button("New zone"));
  await click("New zone");
  await fill({ "Name of the zone": name, "Name server": "ns1" });
  await fill({ "Address of the name server": "192.0.2.1" });
  await click("Create");
  await shows(`The zone ${name} is ready.`);
  await soon(() => button("New record"));
}

/** Adds a record on the page of a zone, with the fields of the dialog. */
export async function addRecord(values: Record<string, string>): Promise<void> {
  await soon(() => button("New record"));
  await click("New record");
  await fill(values);
  await click("Save");
  await soon(() => expect(document.querySelector("dialog[open]")).toBeNull());
}

/** Deletes the zone whose page is open, and has BIND drop it. */
export async function deleteZone(name: string): Promise<void> {
  await soon(() => button("Delete zone"));
  await click("Delete zone");
  await click("Delete");
  await shows(`The zone ${name} is deleted.`);
  await apply();
}
