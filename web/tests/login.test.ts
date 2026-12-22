import { expect, test } from "vitest";
import { startPage } from "../src/router";
import { click, fill, open, Refusal, serve, session, text } from "./helpers";

const loggedOut = { session: { valid: false } };
const zones = { zones: [{ name: "example.com", serial: 1, records: 3 }] };

test("log in, and go on to the page that was asked for", async () => {
  const { answers, changes } = serve({
    "GET /auth/session": loggedOut,
    "GET /zones": zones,
    "POST /auth": new Refusal(401, "wrong_password", "The password is wrong."),
  });
  const { currentRoute } = await open("/zones?x=1");
  expect(currentRoute.value.path).toBe("/login");
  expect(currentRoute.value.query).toEqual({ next: "/zones?x=1" });
  expect(document.title).toBe("Log in – bindhole");

  await fill({ Password: "guess" });
  await click("Log in");
  expect(text()).toContain("The password is wrong.");

  answers["POST /auth"] = session;
  await fill({ Password: "correct horse" });
  await click("Log in");
  expect(currentRoute.value.fullPath).toBe("/zones?x=1");
  expect(document.title).toBe("Zones – bindhole");
  expect(text()).toContain("example.com");
  expect(changes.map((c) => c.body)).toEqual([
    { password: "guess" },
    { password: "correct horse" },
  ]);
});

test("the login page is not for those who are logged in", async () => {
  serve({ "GET /zones": zones });
  const { currentRoute } = await open("/login?next=/zones");
  expect(currentRoute.value.fullPath).toBe("/zones");
});

test("the login page says when there is no answer", async () => {
  const fail = () => Promise.reject(new TypeError("Failed to fetch"));
  serve({ "GET /auth/session": fail, "POST /auth": fail });
  await open("/");
  await fill({ Password: "correct horse" });
  await click("Log in");
  expect(text()).toContain("There is no answer from bindhole.");
});

test("a link to the login page leads only to pages of this UI", () => {
  expect(startPage("/zones")).toBe("/zones");
  for (const next of [undefined, null, "", "zones", "https://example.org/"])
    expect(startPage(next)).toBe("/");
});
