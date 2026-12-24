import type { Conflict } from "../api/types";
import { formatData } from "./records";

// What docs/api.md says that lost and served values of records and locks are.
interface Records {
  data: string[][];
  ttl: number | null;
}

interface LockState {
  locked: boolean;
  comment?: string;
}

function isObject(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function isRecords(value: unknown): value is Records {
  if (!isObject(value) || !Array.isArray(value["data"])) return false;
  return value["data"].every(Array.isArray);
}

function isLock(value: unknown): value is LockState {
  return isObject(value) && typeof value["locked"] === "boolean";
}

function word(value: unknown): string {
  if (typeof value === "string") return value;
  if (typeof value === "number" || typeof value === "boolean") {
    return String(value);
  }
  if (Array.isArray(value)) return value.map(word).join(" ");
  return isObject(value) ? pairs(value) : "not set";
}

function pairs(value: unknown): string {
  if (!isObject(value)) return word(value);
  return Object.entries(value)
    .map(([key, item]) => `${key} ${word(item)}`)
    .join(", ");
}

function recordsWords(
  of: { name: string; type: string },
  value: unknown,
): string {
  if (!isRecords(value) || value.data.length === 0) return "no records";
  const record = { id: "", name: of.name, type: of.type, ttl: null };
  const list = value.data
    .map((data) => formatData({ ...record, data }))
    .join(", ");
  return value.ttl === null ? list : `${list} with the TTL ${value.ttl}`;
}

// The records of a zone by "name type".
function setsWords(value: unknown): string {
  if (!isObject(value)) return "other records";
  return Object.entries(value)
    .map(([key, set]) => {
      const [name = "", type = ""] = key.split(" ");
      return `${name} ${type} ${recordsWords({ name, type }, set)}`;
    })
    .join("; ");
}

function lockWords(value: unknown): string {
  if (!isLock(value) || !value.locked) return "unlocked";
  return value.comment ? `locked (${value.comment})` : "locked";
}

/** Says what a conflict is about, like "www A in example.com". */
export function conflictTitle(c: Conflict): string {
  const records = `${c.name} ${c.type} in ${c.zone}`;
  const titles: Record<Conflict["kind"], string> = {
    records,
    lock: `The lock of ${records}`,
    settings: `The SOA settings of ${c.zone}`,
    zone: `The zone ${c.zone}`,
    replaced: `${c.zone}, as it was before its server joined`,
    option: `The option ${c.option} of BIND`,
    password: `The ${c.option} password of this web UI`,
    defaults: "The defaults for new zones",
  };
  return titles[c.kind];
}

/** Puts a lost or served value of a conflict into words. */
export function conflictValue(c: Conflict, value: unknown): string {
  const words: Record<Conflict["kind"], () => string> = {
    records: () =>
      recordsWords({ name: c.name ?? "", type: c.type ?? "" }, value),
    lock: () => lockWords(value),
    settings: () => pairs(value),
    zone: () => (value === true ? "exists" : "deleted"),
    replaced: () => setsWords(value),
    option: () => word(value),
    password: () => "another password",
    defaults: () => pairs(value),
  };
  return words[c.kind]();
}
