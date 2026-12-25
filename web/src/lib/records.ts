import type { DnsRecord } from "../api/types";

export interface DataField {
  label: string;
  example: string;
  value?: string; // to start with
  hint?: string;
  options?: string[]; // what most people enter
  optional?: boolean; // it can be empty
  quoted?: boolean; // a text, which zone files have in quotes
  list?: boolean; // any number of values with spaces between them, at the end
}

const nameHint = "A name in this zone, or a full name with a dot at the end.";

// HTTPS records are SVCB records for the web.
const serviceFields = (target: string): DataField[] => [
  {
    label: "Priority",
    example: "1",
    value: "1",
    hint: "Lower numbers are preferred. 0 makes the record an alias.",
  },
  {
    label: "Target",
    example: "web",
    value: target,
    hint: "A name in this zone, a full name with a dot at the end, or . for the name of the record.",
  },
  {
    label: "Parameters",
    example: "alpn=h2,h3 port=443",
    hint: "With spaces between them. None are needed.",
    optional: true,
    list: true,
  },
];

/**
 * The types that bindhole can edit. engine/internal/bind/record.go has the same
 * list, with the rules for the values.
 */
export const recordTypes: Record<string, DataField[]> = {
  A: [{ label: "IPv4 address", example: "192.0.2.1" }],
  AAAA: [{ label: "IPv6 address", example: "2001:db8::1" }],
  CNAME: [{ label: "Target", example: "www", hint: nameHint }],
  MX: [
    { label: "Preference", example: "10", value: "10" },
    { label: "Mail server", example: "mail", hint: nameHint },
  ],
  // A TXT record can have any number of texts.
  TXT: [{ label: "Text", example: "v=spf1 mx -all", quoted: true }],
  NS: [{ label: "Name server", example: "ns1", hint: nameHint }],
  SRV: [
    { label: "Priority", example: "0", value: "0" },
    { label: "Weight", example: "0", value: "0" },
    { label: "Port", example: "5060" },
    { label: "Target", example: "sip", hint: nameHint },
  ],
  PTR: [{ label: "Host name", example: "www.example.com.", hint: nameHint }],
  CAA: [
    { label: "Flags", example: "0", value: "0" },
    {
      label: "Tag",
      example: "issue",
      value: "issue",
      options: ["issue", "issuewild", "iodef"],
    },
    { label: "Value", example: "letsencrypt.org", quoted: true },
  ],
  HTTPS: serviceFields("."),
  SVCB: serviceFields(""),
  TLSA: [
    {
      label: "Usage",
      example: "3",
      value: "3",
      hint: "3 is the server's own certificate, 2 your own CA. 0 and 1 also need a public CA.",
    },
    {
      label: "Selector",
      example: "1",
      value: "1",
      hint: "1 is the public key, 0 the whole certificate.",
    },
    {
      label: "Matching type",
      example: "1",
      value: "1",
      hint: "1 is SHA-256, 2 is SHA-512, 0 is no digest.",
    },
    {
      label: "Certificate data",
      example: "0C72AC70B745AC19…",
      hint: "In hex digits.",
    },
  ],
  SSHFP: [
    {
      label: "Algorithm",
      example: "4",
      hint: "1 is RSA, 3 is ECDSA, 4 is Ed25519.",
    },
    {
      label: "Fingerprint type",
      example: "2",
      hint: "1 is SHA-1, 2 is SHA-256.",
    },
    {
      label: "Fingerprint",
      example: "123456789ABCDEF6…",
      hint: "The command ssh-keygen -r prints these records for a server.",
    },
  ],
  DS: [
    {
      label: "Key tag",
      example: "12345",
      hint: "A DS record is next to the NS records of a delegation, and has what its operator gives you.",
    },
    {
      label: "Algorithm",
      example: "13",
      hint: "8 is RSA with SHA-256, 13 is ECDSA P-256, 15 is Ed25519.",
    },
    { label: "Digest type", example: "2", hint: "2 is SHA-256, 4 is SHA-384." },
    { label: "Digest", example: "49FD46E6C4B45C55…" },
  ],
  NAPTR: [
    { label: "Order", example: "100", value: "100" },
    { label: "Preference", example: "10", value: "10" },
    {
      label: "Flags",
      example: "U",
      hint: "U, S, A or P. Empty if more rules follow.",
      optional: true,
      quoted: true,
    },
    { label: "Services", example: "E2U+sip", optional: true, quoted: true },
    {
      label: "Regexp",
      example: "!^.*$!sip:info@example.com!",
      hint: "Use this or a replacement.",
      optional: true,
      quoted: true,
    },
    {
      label: "Replacement",
      example: "_sip._udp",
      value: ".",
      hint: "A name in this zone, a full name with a dot at the end, or . for none.",
    },
  ],
};

/** Writes the data of a record on one line, with quotes around texts. */
/** Whether the record can be changed: it is neither read-only nor locked. */
export function isChangeable(record: DnsRecord): boolean {
  return !record.read_only && !record.lock;
}

export function formatData(record: DnsRecord): string {
  const fields = recordTypes[record.type] ?? [];
  return record.data
    .map((word, i) => {
      const field = fields[i] ?? fields.at(-1); // the last one can repeat
      return field?.quoted && !record.read_only // which has them already
        ? `"${word.replaceAll(/["\\]/g, String.raw`\$&`)}"`
        : word;
    })
    .join(" ");
}

/**
 * Gives a form one text for each field of a type. A list takes all the values
 * from its place on.
 */
export function formValues(type: string, data: string[]): string[] {
  const fields = recordTypes[type] ?? [];
  return fields.map((field, i) =>
    field.list ? data.slice(i).join(" ") : (data[i] ?? ""),
  );
}

/** Reads the texts of a form back into the data of a record. */
export function recordData(type: string, values: string[]): string[] {
  const fields = recordTypes[type] ?? [];
  return values.flatMap((value, i) => {
    if (fields[i]?.list) return value.split(/\s+/).filter(Boolean);
    // In a text, blanks at the ends count.
    return [fields[i]?.quoted ? value : value.trim()];
  });
}
