import { expect, test } from "vitest";
import {
  addressOf,
  fullName,
  mailFromName,
  nameFromMail,
  ownerName,
  reverseName,
  reverseZone,
} from "../src/lib/names";
import { UserError } from "../src/lib/task";

const backslash = "\\";
const documentation = "8.b.d.0.1.0.0.2.ip6.arpa"; // 2001:db8::/32

test("names in a zone", () => {
  expect(fullName("@", "example.com")).toBe("example.com.");
  expect(fullName("www", "example.com")).toBe("www.example.com.");
  expect(fullName("www.example.net.", "example.com")).toBe("www.example.net.");
});

test.each([
  ["hostmaster.example.com.", "hostmaster@example.com"],
  [`first${backslash}.last.example.com.`, "first.last@example.com"],
  [`a${backslash}${backslash}b.example.com.`, `a${backslash}b@example.com`],
])("%s is a mail address", (name, mail) => {
  expect(mailFromName(name)).toBe(mail);
  expect(nameFromMail(mail)).toBe(name);
});

test.each([".", "hostmaster", "hostmaster.", `a${backslash}064b.example.com.`])(
  "%s is not shown as a mail address",
  (name) => {
    expect(mailFromName(name)).toBe(name);
    expect(nameFromMail(name)).toBe(name);
  },
);

test.each([
  ["192.0.2.5", "5.2.0.192.in-addr.arpa"],
  ["2001:db8::5", `5.${"0.".repeat(23)}${documentation}`],
  ["2001:db8::", `${"0.".repeat(24)}${documentation}`],
  ["::", `${"0.".repeat(32)}ip6.arpa`],
])("the reverse name of %s", (address, name) => {
  expect(reverseName(address)).toBe(name);
  expect(addressOf(name)).toBe(address);
  expect(addressOf(`${name}.`)).toBe(address);
});

test("an IPv6 address can be written in many ways", () => {
  const name = reverseName("2001:db8::c000:201");
  expect(name).toBeDefined();
  expect(reverseName("2001:0DB8:0:0:0000::C000:0201")).toBe(name);
  expect(reverseName("2001:db8::192.0.2.1")).toBe(name);
});

test.each([
  "",
  "www",
  "192.0.2",
  "192.0.2.256",
  "192.0.2.010", // 8 or 10?
  "192.0.2.1.5",
  "192.0.2.0/24",
  "2001:db8",
  "2001:db8::1::2",
  "[2001:db8::1]",
  "2001:db8::1%eth0",
])("%j is not an address", (text) => {
  expect(reverseName(text)).toBeUndefined();
});

test.each([
  ["192.0.2.0/24", "2.0.192.in-addr.arpa"],
  ["172.16.0.0/16", "16.172.in-addr.arpa"],
  ["10.0.0.0/8", "10.in-addr.arpa"],
  ["2001:db8::/32", documentation],
  ["2001:db8:1234::/48", `4.3.2.1.${documentation}`],
])("the zone for the network %s", (network, zone) => {
  expect(reverseZone(network)).toBe(zone);
  expect(reverseZone(` ${network} `)).toBe(zone);
  expect(addressOf(zone)).toBe(network);
});

test.each([
  ["", "Write a network like"],
  ["192.0.2.0", "Write a network like"],
  ["192.0.2.0/", "Write a network like"],
  ["192.0.2.0/24/8", "Write a network like"],
  ["example.com/24", "Write a network like"],
  ["192.0.2.0/25", "/8, /16 and /24"],
  ["192.0.2.1/32", "/8, /16 and /24"],
  ["0.0.0.0/0", "/8, /16 and /24"],
  ["2001:db8::/33", "a multiple of 4"],
  ["2001:db8::1/128", "a multiple of 4"],
])("there is no zone for the network %j", (network, message) => {
  expect(() => reverseZone(network)).toThrow(UserError);
  expect(() => reverseZone(network)).toThrow(message);
});

test.each([
  "example.com",
  "arpa",
  "in-addr.arpa",
  "300.2.0.192.in-addr.arpa",
  "1.5.2.0.192.in-addr.arpa",
  "0/25.2.0.192.in-addr.arpa",
  "ns1.2.0.192.in-addr.arpa",
  `10.${documentation}`,
])("%s does not stand for an address", (name) => {
  expect(addressOf(name)).toBeUndefined();
});

test("an address as the name of a record", () => {
  expect(ownerName("192.0.2.5", "2.0.192.in-addr.arpa")).toBe("5");
  expect(ownerName("10.1.2.3", "1.10.in-addr.arpa")).toBe("3.2");
  expect(ownerName("2001:db8::5", documentation)).toBe(`5${".0".repeat(23)}`);
  expect(ownerName("5", "2.0.192.in-addr.arpa")).toBe("5");
  // This belongs into another zone, which bindholed has to say.
  expect(ownerName("192.0.12.5", "2.0.192.in-addr.arpa")).toBe(
    "5.12.0.192.in-addr.arpa.",
  );
  expect(ownerName("192.0.2.5", "example.com")).toBe("192.0.2.5");
});
