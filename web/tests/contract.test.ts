import { expect, test } from "vitest";
import { recordTypes } from "../src/lib/records";
import { pendingChanges } from "./api-answers";
import { pendingAfter } from "./helpers";
import { engineRecordTypes } from "./record-types";

test("the fake API says what bindholed says that BIND has to do", () => {
  const got = pendingChanges.map((change) => ({
    ...change,
    after: pendingAfter(change.request, change.before),
  }));

  expect(got).toEqual(pendingChanges);
});

test("the UI edits the record types of bindholed", () => {
  const fields = Object.fromEntries(
    Object.entries(recordTypes).map(([type, list]) => [type, list.length]),
  );
  const engine = Object.fromEntries(
    Object.entries(engineRecordTypes).map(([type, t]) => [type, t.fields]),
  );

  expect(fields).toEqual(engine);
  for (const [type, list] of Object.entries(recordTypes)) {
    if (list.at(-1)?.list) expect(engineRecordTypes[type]?.repeats).toBe(true);
  }
});
