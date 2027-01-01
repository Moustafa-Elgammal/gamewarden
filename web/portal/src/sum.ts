// A total of the gateway has 64 bits. A browser counts exactly only up to 9007199254740991. Above that a number is
// rounded, and so is everything worked out from it, even a small difference. So a sum remembers whether it is exact.

export interface Sum { n: number; about: boolean }

const sumOf = (n: number, about = false): Sum => ({ n, about: about || !Number.isSafeInteger(n) });
export const add = (numbers: number[]): Sum => numbers.reduce((s, x) => sumOf(s.n + x, s.about || !Number.isSafeInteger(x)), sumOf(0));
export const plus = (a: Sum, b: number): Sum => sumOf(a.n + b, a.about || !Number.isSafeInteger(b));
export const minus = (a: Sum, b: Sum): Sum => sumOf(a.n - b.n, a.about || b.about);

const large: [number, string][] = [[1e21, 'sextillion'], [1e18, 'quintillion'], [1e15, 'quadrillion']]; // browsers have words up to trillion

/** The number as people read it. A rounded one says so, and shows only three digits that mean something. */
export function showSum({ n, about }: Sum, sign = false): string {
  const signDisplay = sign ? 'exceptZero' : 'auto';
  if (!about) return n.toLocaleString(undefined, { signDisplay });
  // The rounding of two large numbers can be larger than what is between them.
  if (sign && Math.abs(n) < 2 ** 53) return 'unknown';
  const [size, name] = large.find(([from]) => Math.abs(n) >= from) ?? [1, ''];
  return `about ${(n / size).toLocaleString(undefined, { signDisplay, maximumSignificantDigits: 3 })} ${name}`.trim();
}
