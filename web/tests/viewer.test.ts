// A viewer sees everything but the controls that change something.
import { expect, test } from "vitest";
import {
  button,
  field,
  open,
  record,
  serve,
  session,
  text,
  zone,
} from "./helpers";

const viewer = { session: { ...session.session, role: "viewer" } };

const gone = (name: string) =>
  expect(() => button(name), `${name} is still shown`).toThrow();

test("a viewer has no buttons that change a zone", async () => {
  serve({
    "GET /auth/session": viewer,
    "GET /zones/example.com": zone,
    "GET /zones/example.com/records": {
      records: [record("id1", "www", "A", "192.0.2.1")],
    },
    "GET /zones/example.com/locks": { locks: [] },
  });
  await open("/zones/example.com");
  expect(text()).toContain("192.0.2.1"); // the record is still shown
  button("Test a record"); // a read-only action stays
  button("Export");
  for (const name of [
    "New record",
    "Delete zone",
    "Change www A",
    "Delete www A",
    "Lock www A",
  ]) {
    gone(name);
  }
});

test("a viewer has no New zone button", async () => {
  serve({
    "GET /auth/session": viewer,
    "GET /zones": { zones: [{ name: "example.com", serial: 1, records: 1 }] },
  });
  await open("/zones");
  expect(text()).toContain("example.com");
  gone("New zone");
});

test("a viewer sees the settings but cannot change them", async () => {
  serve({
    "GET /auth/session": viewer,
    "GET /config/named": {
      file: "/etc/bind/named.conf",
      options: { recursion: false },
      read_only: {},
      warnings: [],
      closed_by_default: [],
    },
  });
  await open("/settings");
  expect(field("Look up names of other zones for clients").value).toBe("false");
  for (const name of [
    "Save options",
    "Reload",
    "Reconfigure",
    "Restart",
    "Change password",
    "Save defaults",
  ]) {
    gone(name);
  }
});
