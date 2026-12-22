import type { DnsRecord } from "../api/types";

export interface DataField {
  label: string;
  example: string;
  value?: string; // to start with
  isName?: boolean; // a name, with the rules for the dot at the end
  options?: string[]; // what most people enter
}

/**
 * The types that bindhole can edit, with what their data mean. The same list, with
 * the rules for the values, is in engine/internal/bind/record.go.
 */
export const recordTypes: Record<string, DataField[]> = {
  A: [{ label: "IPv4 address", example: "192.0.2.1" }],
  AAAA: [{ label: "IPv6 address", example: "2001:db8::1" }],
  CNAME: [{ label: "Target", example: "www", isName: true }],
  MX: [
    { label: "Preference", example: "10", value: "10" },
    { label: "Mail server", example: "mail", isName: true },
  ],
  TXT: [{ label: "Text", example: "v=spf1 mx -all" }], // any number of them
  NS: [{ label: "Name server", example: "ns1", isName: true }],
  SRV: [
    { label: "Priority", example: "0", value: "0" },
    { label: "Weight", example: "0", value: "0" },
    { label: "Port", example: "5060" },
    { label: "Target", example: "sip", isName: true },
  ],
  PTR: [{ label: "Host name", example: "www.example.com.", isName: true }],
  CAA: [
    { label: "Flags", example: "0", value: "0" },
    {
      label: "Tag",
      example: "issue",
      value: "issue",
      options: ["issue", "issuewild", "iodef"],
    },
    { label: "Value", example: "letsencrypt.org" },
  ],
};

/** Writes the data of a record on one line, with quotes around texts. */
export function formatData(record: DnsRecord): string {
  const firstText = record.type === "TXT" ? 0 : record.type === "CAA" ? 2 : 9;
  return record.data
    .map((word, i) =>
      i < firstText || record.read_only // which has them already
        ? word
        : `"${word.replaceAll(/["\\]/g, String.raw`\$&`)}"`,
    )
    .join(" ");
}
