// What BIND has to do after changes, and the banner that offers it.
import { expect, test } from "vitest";
import { click, info, open, Refusal, serve, session, text } from "./helpers";

const banner = "There are saved changes that BIND does not use yet.";

test("the banner shows what bindholed says, whoever made the change", async () => {
  const { answers, changes } = serve({
    "GET /info": { ...info, pending: "reconfig" },
    "GET /zones": { zones: [] },
    "POST /bind/reconfig": new Refusal(502, "command_failed", "rndc: refused"),
  });
  await open("/zones");
  expect(text()).toContain(banner);
  await click("Apply changes");
  expect(text()).toContain("rndc: refused");
  expect(text()).toContain(banner);

  answers["POST /bind/reconfig"] = () => {
    answers["GET /info"] = info;
  };
  await click("Apply changes");
  expect(text()).not.toContain(banner);
  expect(text()).toContain("BIND uses all changes now.");
  expect(changes).toEqual([
    { request: "POST /bind/reconfig" },
    { request: "POST /bind/reconfig" },
  ]);
});

test("a change that comes during a reload needs another one", async () => {
  const { answers } = serve({
    "GET /info": { ...info, pending: "reload" },
    "GET /zones": { zones: [] },
    "POST /bind/reload": undefined, // and /info goes on to say "reload"
  });
  await open("/zones");
  await click("Apply changes");
  expect(text()).toContain(banner);
  answers["GET /info"] = info;
  await click("Apply changes");
  expect(text()).not.toContain(banner);
});

test("a viewer sees the banner, but no button for it", async () => {
  serve({
    "GET /auth/session": { session: { ...session.session, role: "viewer" } },
    "GET /info": { ...info, pending: "reload" },
    "GET /zones": { zones: [] },
  });
  await open("/zones");
  expect(text()).toContain("This login can only look.");
  expect(text()).toContain(banner);
  expect(text()).not.toContain("Apply changes");
});
