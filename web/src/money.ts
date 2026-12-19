// Amounts are whole sen in a bigint, never a float: 0.10 has no exact float,
// but it is exactly 10 sen. They travel as strings ("12.50"), as the API
// sends them, and are only ever turned into sen to add or compare them.

export type Sen = bigint;

// The server's rules (internal/money): up to ten digits, then at most two
// decimals, with an optional "RM" in front.
const amount = /^(\d{1,10})(?:\.(\d{1,2}))?$/;

/** parse reads an amount as people type it: "12", "12.5", "12.50" or
 * "RM12.50". It gives null for anything the server would refuse. */
export function parse(text: string): Sen | null {
  let s = text.trim();
  if (/^rm/i.test(s)) {
    s = s.slice(2).trim();
  }
  const m = amount.exec(s);
  if (!m) {
    return null;
  }
  const whole = m[1] ?? "0";
  const frac = (m[2] ?? "").padEnd(2, "0");
  return BigInt(whole) * 100n + BigInt(frac);
}

/** fromAPI reads an amount the API sent, which may be negative. */
export function fromAPI(text: string): Sen {
  const negative = text.startsWith("-");
  const v = parse(negative ? text.slice(1) : text);
  if (v === null) {
    throw new Error(`the server sent an amount that isn't one: ${text}`);
  }
  return negative ? -v : v;
}

/** toAPI formats an amount the way the API takes it: "12.50". */
export function toAPI(sen: Sen): string {
  const sign = sen < 0n ? "-" : "";
  const v = sen < 0n ? -sen : sen;
  return `${sign}${v / 100n}.${(v % 100n).toString().padStart(2, "0")}`;
}

/** rm formats an amount for people: "RM1,514.20". A negative amount keeps
 * its sign, but most callers show the size and say who owes in words. */
export function rm(sen: Sen): string {
  const sign = sen < 0n ? "-" : "";
  const v = sen < 0n ? -sen : sen;
  const whole = (v / 100n).toString().replace(/\B(?=(\d{3})+(?!\d))/g, ",");
  return `${sign}RM${whole}.${(v % 100n).toString().padStart(2, "0")}`;
}

/** abs is an amount's size. */
export function abs(sen: Sen): Sen {
  return sen < 0n ? -sen : sen;
}

/** eachOf says what each person pays when total is split equally between
 * count people, as the server splits it: some may pay a sen more. */
export function eachOf(total: Sen, count: number): string {
  if (count <= 0) {
    return "";
  }
  const n = BigInt(count);
  const each = total / n;
  return total % n === 0n ? `${rm(each)} each` : `${rm(each)} or ${rm(each + 1n)} each`;
}

/** splitEqually splits total between count people as the server does: the
 * sen left over go one each to the first people listed. */
export function splitEqually(total: Sen, count: number): Sen[] {
  const n = BigInt(count);
  const each = total / n;
  const left = total % n;
  return Array.from({ length: count }, (_, i) => (BigInt(i) < left ? each + 1n : each));
}
