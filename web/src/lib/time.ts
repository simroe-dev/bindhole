const units: [name: string, seconds: number][] = [
  ["day", 24 * 3600],
  ["hour", 3600],
  ["minute", 60],
  ["second", 1],
];

/** Writes 5400 as "1 hour 30 minutes", or as "1 hour" if one unit is enough. */
export function duration(seconds: number, parts = units.length): string {
  const words: string[] = [];
  for (const [name, size] of units) {
    const n = Math.floor(seconds / size);
    seconds %= size;
    if (n > 0) words.push(`${n} ${name}${n === 1 ? "" : "s"}`);
  }
  return words.slice(0, parts).join(" ") || "0 seconds";
}

/** Writes a time from bindholed the way people do where the browser is. */
export function dateTime(time: string): string {
  return new Date(time).toLocaleString(undefined, {
    dateStyle: "medium",
    timeStyle: "short",
  });
}
