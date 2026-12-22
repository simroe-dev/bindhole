// Names in the DNS, and the two things that are written as one there: mail
// addresses and, for reverse zones, IP addresses.
import { UserError } from "./task";

/** Turns a name as in a zone file into a full one, with the dot at the end. */
export function fullName(name: string, zone: string): string {
  if (name === "@") return `${zone}.`;
  return name.endsWith(".") ? name : `${name}.${zone}.`;
}

export function isReverse(zone: string): boolean {
  return /\.(in-addr|ip6)\.arpa$/i.test(zone);
}

/** Turns hostmaster.example.com. into hostmaster@example.com. */
export function mailFromName(name: string): string {
  // The first dot is the @, unless there is a backslash in front of it.
  const [, user, domain] = /^((?:[^\\.]|\\\D)+)\.(.+)\.$/.exec(name) ?? [];
  if (!user || !domain) return name; // too unusual to be shown as an address
  return `${user.replaceAll(/\\(.)/g, "$1")}@${domain}`;
}

/** The opposite of mailFromName. A name stays what it is. */
export function nameFromMail(mail: string): string {
  const at = mail.lastIndexOf("@");
  if (at < 0) return mail;
  const user = mail.slice(0, at).replaceAll(/[\\.@]/g, String.raw`\$&`);
  return `${user}.${mail.slice(at + 1).replace(/\.$/, "")}.`;
}

/**
 * Returns the labels of an address in the order of the address: four numbers for
 * IPv4, or the 32 hexadecimal digits of IPv6. Anything else has none.
 */
function addressLabels(address: string): string[] | undefined {
  const numbers = address.split(".");
  if (numbers.length === 4 && !address.includes(":")) {
    // Some programs read 010 as 8 and others as 10, so do not accept it.
    const valid = numbers.every(
      (n) => /^(0|[1-9]\d{0,2})$/.test(n) && +n < 256,
    );
    return valid ? numbers : undefined;
  }
  if (!address.includes(":") || !/^[\da-f:.]+$/i.test(address))
    return undefined;
  let short: string;
  try {
    // The browser knows all spellings of an IPv6 address, and returns the usual.
    short = new URL(`http://[${address}]/`).hostname.slice(1, -1);
  } catch {
    return undefined;
  }
  const [start = "", end = ""] = short.split("::");
  const before = start ? start.split(":") : [];
  const after = end ? end.split(":") : [];
  const zeros = Array<string>(8 - before.length - after.length).fill("0");
  return [
    ...[...before, ...zeros, ...after].map((g) => g.padStart(4, "0")).join(""),
  ];
}

const suffix = (labels: string[]) =>
  labels.length === 4 ? "in-addr.arpa" : "ip6.arpa";

/** Turns 192.0.2.5 into 5.2.0.192.in-addr.arpa, and the same for IPv6. */
export function reverseName(address: string): string | undefined {
  const labels = addressLabels(address);
  return labels && `${labels.toReversed().join(".")}.${suffix(labels)}`;
}

/**
 * Returns the name of a record for what a user has entered. That can be an address
 * if the zone is a reverse zone.
 */
export function ownerName(input: string, zone: string): string {
  const name = isReverse(zone) && reverseName(input);
  if (!name) return input;
  return name.endsWith(`.${zone}`)
    ? name.slice(0, -zone.length - 1)
    : `${name}.`; // not in this zone, which bindholed will say
}

/**
 * Returns the name of the reverse zone for a network like 192.0.2.0/24. It throws
 * a UserError if there is none.
 */
export function reverseZone(network: string): string {
  const [, address = "", length] = /^(.+)\/(\d+)$/.exec(network.trim()) ?? [];
  const labels = addressLabels(address);
  if (!labels) {
    throw new UserError("Write a network like 192.0.2.0/24 or 2001:db8::/32.");
  }
  const bits = labels.length === 4 ? 8 : 4; // for each label
  const count = Number(length) / bits;
  if (!Number.isInteger(count) || count < 1 || count >= labels.length) {
    throw new UserError(
      bits === 8
        ? "There are only reverse zones for /8, /16 and /24. Create several for a network in between."
        : "There are only reverse zones for a length that is a multiple of 4, up to /124.",
    );
  }
  const name = labels.slice(0, count).toReversed().join(".");
  return `${name}.${suffix(labels)}`;
}

/**
 * Returns what a name in a reverse zone stands for: an address, or the network if
 * the name has fewer labels. Other names stand for nothing.
 */
export function addressOf(name: string): string | undefined {
  const [, start = "", type] =
    /^(.+)\.(in-addr|ip6)\.arpa\.?$/i.exec(name) ?? [];
  if (!type) return undefined;
  const v4 = type.toLowerCase() === "in-addr";
  const labels = start.split(".").toReversed();
  const missing = (v4 ? 4 : 32) - labels.length;
  if (
    missing < 0 ||
    !labels.every((l) => (v4 ? /^\d+$/ : /^[\da-f]$/i).test(l))
  )
    return undefined;
  const all = [...labels, ...Array<string>(missing).fill("0")];
  const address = v4
    ? all.join(".")
    : new URL(
        `http://[${all.join("").replaceAll(/.{4}(?!$)/g, "$&:")}]/`,
      ).hostname.slice(1, -1);
  if (!addressLabels(address)) return undefined; // 300.0.0.10.in-addr.arpa
  return missing ? `${address}/${labels.length * (v4 ? 8 : 4)}` : address;
}
