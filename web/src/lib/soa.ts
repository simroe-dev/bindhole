// What the forms for SOA records say about their times.
import { duration } from "./time";

export const soaTimes = [
  {
    key: "refresh",
    label: "Refresh",
    hint: "Secondary servers look for changes this often.",
  },
  {
    key: "retry",
    label: "Retry",
    hint: "Or this often, if there is no answer.",
  },
  {
    key: "expire",
    label: "Expire",
    hint: "Without an answer for this long, they give up the zone.",
  },
  {
    key: "minimum",
    label: "Negative TTL",
    hint: "Others remember for this long that a name does not exist.",
  },
] as const;

export const defaultTtlHint = "For all records without a TTL of their own.";

/** The meaning of a time in a form, after the time in words. */
export function timeHint(seconds: number | "", meaning: string): string {
  return seconds === "" ? meaning : `${duration(seconds)}. ${meaning}`;
}
