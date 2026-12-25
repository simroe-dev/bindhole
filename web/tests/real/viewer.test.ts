// A viewer of the real server sees the pages, without what changes them.
import { expect, test } from "vitest";
import { button, click, field } from "../helpers";
import { openLoggedIn, shows, soon, viewerPassword } from "./server";

test("a viewer cannot change zones or settings", async () => {
  await openLoggedIn("/zones", viewerPassword);
  await shows("Zones");
  expect(() => button("New zone")).toThrow();

  await click("Settings");
  await soon(() => field("Answer queries from"));
  expect(() => button("Save options")).toThrow();
  expect(() => button("Change password")).toThrow();
}, 60_000);
