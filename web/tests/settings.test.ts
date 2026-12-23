import { expect, test } from "vitest";
import type { NamedConfig } from "../src/api/types";
import {
  button,
  click,
  field,
  fill,
  info,
  open,
  Refusal,
  serve,
  settle,
  text,
  texts,
} from "./helpers";

const config: NamedConfig = {
  file: "/etc/bind/named.conf.options",
  options: {
    "listen-on": { port: 5353, addresses: ["127.0.0.1"] },
    "listen-on-v6": null,
    "allow-query": ["localhost", "!192.0.2.1", "192.0.2.0/24"],
    recursion: false,
    version: "none of your business",
  },
  read_only: { "allow-transfer": "{ key secondary; }" },
  warnings: ["allow-query is also in a view."],
  closed_by_default: [],
};

const port = (n: number) =>
  document.querySelectorAll<HTMLInputElement>("input[type=number]")[n]!;

test("the options of BIND", async () => {
  serve({ "GET /config/named": config });
  await open("/settings");
  expect(field("Take queries on these IPv4 addresses").value).toBe("127.0.0.1");
  expect(port(0).value).toBe("5353");
  expect(field("Take queries on these IPv6 addresses").value).toBe("");
  expect(port(1).value).toBe("");
  expect(field("Answer queries from").value).toBe(
    "localhost\n!192.0.2.1\n192.0.2.0/24",
  );
  expect(field("Look up names of other zones for clients").value).toBe("false");
  expect(field("Answer to a question for the version").value).toBe("text");
  expect(field("Text").value).toBe("none of your business");
  expect(text()).toContain("allow-query is also in a view.");
  expect(text()).toContain("{ key secondary; }");
  expect(() => field("Give copies of whole zones to")).toThrow("there are 0");
});

test("only changed options are saved", async () => {
  const { answers, changes } = serve({
    "GET /config/named": config,
    "PUT /config/named": new Refusal(400, "invalid_option", "Wrong version."),
  });
  await open("/settings");
  expect(button("Save options").getAttribute("aria-disabled")).toBe("true");
  await click("Save options");
  expect(changes).toEqual([]);

  await fill({
    "Answer queries from": "\n 192.0.2.0/24 \n\nlocalhost",
    "Answer to a question for the version": "none",
    "Take queries on these IPv4 addresses": "",
  });
  port(0).value = "";
  port(0).dispatchEvent(new Event("input"));
  await settle();
  await click("Save options");
  expect(texts("form [role=alert]")).toEqual(["Wrong version."]);
  expect(field("Answer to a question for the version").value).toBe("none");

  const options = {
    ...config.options,
    "listen-on": null,
    "allow-query": ["192.0.2.0/24", "localhost"],
    version: null,
  };
  answers["PUT /config/named"] = { ...config, options };
  await fill({ "Answer to a question for the version": "unset" });
  await click("Save options");
  expect(changes).toEqual([
    {
      request: "PUT /config/named",
      body: {
        options: {
          "listen-on": null,
          "allow-query": ["192.0.2.0/24", "localhost"],
          version: "none",
        },
      },
    },
    {
      request: "PUT /config/named",
      body: {
        options: {
          "listen-on": null,
          "allow-query": ["192.0.2.0/24", "localhost"],
          version: null,
        },
      },
    },
  ]);
  expect(text()).toContain("The options are saved.");
  expect(text()).toContain("BIND does not use them yet");
  expect(field("Answer queries from").value).toBe("192.0.2.0/24\nlocalhost");
  expect(button("Save options").getAttribute("aria-disabled")).toBe("true");
});

test("a port without an address is for all of them", async () => {
  const { changes } = serve({
    "GET /config/named": { ...config, options: {} },
    "PUT /config/named": config,
  });
  await open("/settings");
  port(1).value = "5353";
  port(1).dispatchEvent(new Event("input"));
  await settle();
  await click("Save options");
  expect(changes[0]!.body).toEqual({
    options: { "listen-on-v6": { port: 5353, addresses: ["any"] } },
  });
});

test("an empty list in the file does not look like the default", async () => {
  const options = {
    "listen-on": { port: null, addresses: [] },
    "allow-query": [],
    "allow-transfer": null,
  };
  const { changes } = serve({
    "GET /config/named": { ...config, options, read_only: {} },
  });
  await open("/settings");
  expect(field("Take queries on these IPv4 addresses").value).toBe("none");
  expect(field("Answer queries from").value).toBe("none");
  expect(field("Give copies of whole zones to").value).toBe("");
  await click("Save options");
  expect(changes).toEqual([]);
});

test("control BIND", async () => {
  const { answers, changes } = serve({
    "GET /config/named": config,
    "POST /bind/reload": new Refusal(502, "command_failed", "rndc: refused"),
    "POST /bind/reconfig": undefined,
    "POST /bind/restart": undefined,
  });
  await open("/settings");
  await click("Reload");
  expect(texts("[role=alert]")).toEqual(["rndc: refused"]);
  await click("Reconfigure");
  expect(texts("[role=alert]")).toEqual([]);
  expect(text()).toContain("BIND has read its configuration again.");

  await click("Restart");
  expect(changes).toHaveLength(2);
  const named = { reachable: false, error: "connection refused" };
  answers["GET /info"] = { ...info, named };
  await click("Restart"); // in the dialog
  expect(changes.map((c) => c.request)).toEqual([
    "POST /bind/reload",
    "POST /bind/reconfig",
    "POST /bind/restart",
  ]);
  expect(text()).toContain("BIND has restarted.");
  expect(text()).toContain("BIND is not reachable");
});

test("change the password", async () => {
  const { answers, changes } = serve({
    "GET /config/named": config,
    "PUT /auth/password": new Refusal(403, "wrong_password", "It is wrong."),
  });
  const { currentRoute } = await open("/settings");
  await fill({
    "Current password": "correct horse",
    "New password": "battery staple",
    "New password again": "battery stable",
  });
  await click("Change password");
  expect(text()).toContain("The two new passwords are not the same.");
  expect(changes).toEqual([]);

  await fill({ "New password again": "battery staple" });
  await click("Change password");
  expect(text()).toContain("It is wrong.");

  answers["PUT /auth/password"] = undefined;
  await click("Change password");
  expect(changes[1]).toEqual({
    request: "PUT /auth/password",
    body: {
      current_password: "correct horse",
      password: "battery staple",
    },
  });
  expect(currentRoute.value.path).toBe("/login");
  expect(text()).toContain("The password is changed.");
});

test("the colours", async () => {
  serve({ "GET /config/named": config });
  await open("/settings");
  const { dataset } = document.documentElement;
  expect(dataset.theme).toBe("dark");
  await click("Light colours");
  expect(dataset.theme).toBe("light");
  expect(localStorage.getItem("bindhole.theme")).toBe("light");
  await click("Dark colours");
  expect(dataset.theme).toBe("dark");
});

// bindhole limits recursion by itself where BIND would do it for everyone.
test("whom BIND looks up other names for", async () => {
  const before = { "allow-query": ["localhost"], recursion: true };
  const saved = {
    "allow-query": ["any"],
    recursion: true,
    "allow-recursion": ["localnets", "localhost"],
  };
  const { changes } = serve({
    "GET /config/named": { ...config, options: before },
    "PUT /config/named": { ...config, options: saved },
  });
  await open("/settings");
  const name = "Look up names of other zones only for";
  expect(field(name).value).toBe("");

  await fill({ "Answer queries from": "any" });
  await click("Save options");
  expect(changes[0]!.body).toEqual({ options: { "allow-query": ["any"] } });
  expect(field(name).value).toBe("localnets\nlocalhost");

  await fill({ [name]: "10.0.0.0/8" });
  await click("Save options");
  expect(changes[1]!.body).toEqual({
    options: { "allow-recursion": ["10.0.0.0/8"] },
  });
});

test("the rate limit", async () => {
  const limit = { responses_per_second: 5, log_only: false };
  const limited = { ...config, options: { "rate-limit": limit } };
  const { changes } = serve({
    "GET /config/named": limited,
    "PUT /config/named": limited,
  });
  await open("/settings");
  const name = "Same answers per second to one network";
  expect(field(name).value).toBe("5");

  await fill({ [name]: "20" });
  field("Only log what it would drop, and drop nothing").click();
  await settle();
  await click("Save options");
  await fill({ [name]: "" });
  await click("Save options");

  expect(changes.map((c) => c.body)).toEqual([
    { options: { "rate-limit": { responses_per_second: 20, log_only: true } } },
    { options: { "rate-limit": null } },
  ]);
});

test("what bindhole closes has no choice of BIND's default", async () => {
  const { changes } = serve({
    "GET /config/named": {
      ...config,
      options: { "allow-transfer": ["none"], version: "none", hostname: null },
      read_only: {},
      closed_by_default: ["allow-transfer", "version", "hostname"],
    },
    "PUT /config/named": config,
  });
  await open("/settings");
  expect(text()).toContain("Default: nobody.");
  const choices = (label: string) =>
    [...field(label).querySelectorAll("option")].map((o) => o.value);
  expect(choices("Answer to a question for the version")).toEqual([
    "none",
    "text",
  ]);
  // Unset in named.conf still answers as BIND does, so the form says so.
  expect(choices("Answer to a question for the host name")).toEqual([
    "unset",
    "none",
    "text",
  ]);
  await fill({ "Answer to id.server and NSID": "hostname" });
  await click("Save options");
  expect(changes[0]!.body).toEqual({ options: { "server-id": "hostname" } });
});
