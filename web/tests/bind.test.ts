// What BIND has to do after changes, and the banner that offers it.
import { createPinia, setActivePinia } from "pinia";
import { beforeEach, expect, test } from "vitest";
import { useBindStore } from "../src/stores/bind";
import { useAuthStore } from "../src/stores/auth";
import { click, open, Refusal, serve, settle, text } from "./helpers";

const banner = "Your changes are saved, but BIND does not use them yet.";

beforeEach(() => setActivePinia(createPinia()));

async function start(more: Record<string, unknown>) {
  const server = serve(more);
  await useAuthStore().check();
  return { ...server, bind: useBindStore() };
}

test("a reload covers everything, a reconfig does not", async () => {
  const { bind } = await start({
    "POST /bind/reconfig": undefined,
    "POST /bind/reload": undefined,
  });
  expect(bind.pending).toBeNull();
  bind.changed("reconfig");
  expect(bind.pending).toBe("reconfig");
  await bind.run("reconfig");
  expect(bind.pending).toBeNull();

  bind.changed("reload");
  bind.changed("reconfig");
  expect(bind.pending).toBe("reload");
  await bind.run("reconfig");
  expect(bind.pending).toBe("reload");
  await bind.run("reload");
  expect(bind.pending).toBeNull();
});

test("a change during a reload needs another one", async () => {
  let duringReload = () => {};
  const { bind } = await start({
    "POST /bind/reload": () => duringReload(),
  });
  duringReload = () => bind.changed("reload");
  bind.changed("reload");
  await bind.run("reload");
  expect(bind.pending).toBe("reload");
});

test("a change in another tab during a reload needs another one", async () => {
  let duringReload = () => {};
  const { bind } = await start({
    "POST /bind/reload": () => duringReload(),
  });
  bind.changed("reload");
  await settle();
  duringReload = () => {
    // The other tab already has "reload" as pending, so it does not save that.
    setActivePinia(createPinia());
    useBindStore().changed("reload");
  };
  await bind.run("reload");
  expect(bind.pending).toBe("reload");
});

test("what is pending survives a page load, and other tabs know it", async () => {
  const { bind } = await start({});
  bind.changed("reload");
  await settle();
  setActivePinia(createPinia());
  expect(useBindStore().pending).toBe("reload");
  // This is what the browser does when another tab has applied the changes.
  localStorage.setItem("bindhole.pending", "");
  window.dispatchEvent(new StorageEvent("storage"));
  expect(useBindStore().pending).toBeNull();
});

test("the banner", async () => {
  localStorage.setItem("bindhole.pending", "reconfig");
  const { answers, changes } = serve({
    "GET /zones": { zones: [] },
    "POST /bind/reconfig": new Refusal(502, "command_failed", "rndc: refused"),
  });
  await open("/zones");
  expect(text()).toContain(banner);
  await click("Apply changes");
  expect(text()).toContain("rndc: refused");
  expect(text()).toContain(banner);

  answers["POST /bind/reconfig"] = undefined;
  await click("Apply changes");
  expect(text()).not.toContain(banner);
  expect(text()).toContain("BIND uses your changes now.");
  expect(changes).toEqual([
    { request: "POST /bind/reconfig" },
    { request: "POST /bind/reconfig" },
  ]);
});
