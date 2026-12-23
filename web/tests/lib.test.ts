import { expect, test, vi } from "vitest";
import { summary } from "../src/lib/answer";
import { formatData, recordData } from "../src/lib/records";
import { useLoad, useTask, UserError } from "../src/lib/task";
import { duration } from "../src/lib/time";
import { record } from "./helpers";

test("data of records on one line", () => {
  const format = (type: string, ...data: string[]) =>
    formatData(record("1", "www", type, ...data));
  expect(format("A", "192.0.2.1")).toBe("192.0.2.1");
  expect(format("MX", "10", "mail")).toBe("10 mail");
  expect(format("TXT", "v=spf1 -all", "")).toBe('"v=spf1 -all" ""');
  expect(format("TXT", 'a "b" \\')).toBe(String.raw`"a \"b\" \\"`);
  expect(format("CAA", "0", "issue", "a.org")).toBe('0 issue "a.org"');
  expect(format("NAPTR", "1", "2", "U", "", "!a!b!", ".")).toBe(
    '1 2 "U" "" "!a!b!" .',
  );
  expect(format("HTTPS", "1", ".", "alpn=h2", "port=1")).toBe(
    "1 . alpn=h2 port=1",
  );
  // What bindhole cannot edit comes as it is in the zone file.
  const latin = record("1", "www", "TXT", String.raw`"lat\233in"`);
  expect(formatData({ ...latin, read_only: true })).toBe(latin.data[0]);
});

test("blanks at the ends count only in quoted texts", () => {
  const data = recordData("CAA", ["0 ", " iodef", "mailto:a@example.com "]);
  expect(data).toEqual(["0", "iodef", "mailto:a@example.com "]);
});

test("durations", () => {
  expect(duration(0)).toBe("0 seconds");
  expect(duration(59.9)).toBe("59 seconds");
  expect(duration(5400)).toBe("1 hour 30 minutes");
  expect(duration(5400, 1)).toBe("1 hour");
  expect(duration(1209600)).toBe("14 days");
  expect(duration(90061)).toBe("1 day 1 hour 1 minute 1 second");
});

/** A request that is answered when the test wants it. */
function pause<T>() {
  const requests: {
    resolve: (value: T) => void;
    reject: (reason: Error) => void;
  }[] = [];
  const start = vi.fn(
    () =>
      new Promise<T>((resolve, reject) => requests.push({ resolve, reject })),
  );
  return { requests, start };
}

test("a task does not start twice", async () => {
  const { requests, start } = pause<void>();
  const { busy, run } = useTask(start);
  expect(busy.value).toBe(false);
  const first = run();
  await run();
  expect(busy.value).toBe(true);
  requests[0]!.resolve();
  await first;
  expect(busy.value).toBe(false);
  expect(start).toHaveBeenCalledOnce();
});

test("a task shows its error until the next try", async () => {
  const { requests, start } = pause<void>();
  const { busy, error, run } = useTask(start);
  const first = run();
  requests[0]!.reject(new UserError("The disk is full."));
  await first;
  expect(busy.value).toBe(false);
  expect(error.value).toBe("The disk is full.");
  const second = run();
  expect(error.value).toBe("");
  requests[1]!.resolve();
  await second;
});

test("bugs are in the console, too", async () => {
  const log = vi.spyOn(console, "error").mockReturnValue();
  const { error, run } = useTask(() => Promise.reject(new TypeError("Oops")));
  await run();
  expect(error.value).toBe("Oops");
  expect(log).toHaveBeenCalledOnce();
});

test("only the newest of several answers counts", async () => {
  const { requests, start } = pause<string>();
  const { data, error, load } = useLoad(start);
  const all = [load(), load(), load()];
  requests[2]!.resolve("new");
  requests[1]!.resolve("old");
  requests[0]!.reject(new UserError("older"));
  await Promise.all(all);
  expect(data.value).toBe("new");
  expect(error.value).toBe("");
});

test("data stay when they cannot be loaded again", async () => {
  const { requests, start } = pause<string>();
  const { data, error, load } = useLoad(start);
  for (const i of [0, 1, 2]) {
    const loaded = load();
    if (i === 1) requests[i]!.reject(new UserError("There is no answer."));
    else requests[i]!.resolve(`answer ${i}`);
    await loaded;
    expect(data.value).toBe(i === 2 ? "answer 2" : "answer 0");
    expect(error.value).toBe(i === 1 ? "There is no answer." : "");
  }
});

test("what an answer of named means", () => {
  const empty = {
    server: "127.0.0.1:53",
    status: "NOERROR",
    authoritative: true,
    records: [],
    authority: [],
  };
  const of = (change: Partial<typeof empty>) =>
    summary({ ...empty, ...change });
  expect(of({})).toBe("The name exists, but it has no record of this type.");
  expect(of({ authoritative: false })).toContain("Another name server");
  expect(of({ status: "NXDOMAIN" })).toBe("The name does not exist.");
  expect(of({ status: "REFUSED" })).toContain("refuses");
  expect(of({ status: "SERVFAIL" })).toBe("named answers SERVFAIL.");
});
