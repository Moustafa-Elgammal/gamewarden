// Writes a manifest as YAML, the way the docs show one. Only this direction is here: the gateway reads what somebody
// typed, so that there is one reader of YAML and not two that may disagree.

const words = /^(true|false|null|yes|no|on|off|y|n|nan|inf|infinity)$/i;
const plain = /^[A-Za-z_/][\w /.,;'()’×–-]*$/; // no colon, hash, quote, bracket or anything else with a meaning
const inList = /^[A-Za-z_][\w-]*$/;

/** Text in quotes as JSON has them is YAML too, so everything unusual is written that way. */
const text = (s: string, safe: RegExp) => (safe.test(s) && !words.test(s) && !s.endsWith(' ') ? s : JSON.stringify(s));
const scalar = (v: unknown, safe = plain) => (typeof v === 'string' ? text(v, safe) : String(v));

const indent = (lines: string[]) => lines.map((l) => '  ' + l);
const isMap = (v: unknown): v is Record<string, unknown> => typeof v === 'object' && v !== null && !Array.isArray(v);

function block(v: unknown): string[] {
  if (Array.isArray(v)) {
    return v.flatMap((item) => {
      const [first = '{}', ...rest] = isMap(item) || Array.isArray(item) ? block(item) : [scalar(item)];
      return ['- ' + first, ...indent(rest)];
    });
  }
  return Object.entries(v as Record<string, unknown>).filter(([, x]) => x !== undefined).flatMap(([name, x]) => {
    const key = text(name, inList) + ':';
    if (Array.isArray(x)) return x.length && x.some((i) => typeof i === 'object') ? [key, ...indent(block(x))] : [`${key} [${x.map((i) => scalar(i, inList)).join(', ')}]`];
    if (isMap(x)) return Object.values(x).some((y) => y !== undefined) ? [key, ...indent(block(x))] : [`${key} {}`];
    return [`${key} ${scalar(x)}`];
  });
}

/** v has only what JSON has: maps, lists, text, numbers, true, false and null. */
export const toYaml = (v: object) => block(v).join('\n') + '\n';
