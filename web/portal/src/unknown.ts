// A gateway may be newer than this portal and have fields that no page knows. They are shown by their own name and
// value, and saving a form keeps them. Who approves a change must see all of it.

const ofPlayer = ['cooldown_seconds', 'per_day_calls', 'per_day_amount'];
const ofGame = ['game_per_day_calls', 'game_per_day_amount'];
const known = {
  manifest: ['version', 'game', 'tools', 'groups'],
  tool: ['name', 'description', 'tier', 'confirm', 'backend', 'caps', 'caps_by_group', 'seasons', 'economy', 'http', 'params'],
  // Each kind of limits has its own fields, as in Go. What only another kind has is unknown here too.
  caps: [...ofPlayer, ...ofGame, 'amount_param'],
  groupCaps: ofPlayer,
  seasonCaps: [...ofPlayer, ...ofGame],
  season: ['name', 'from', 'to', 'caps', 'caps_by_group'],
  economy: ['flow', 'unit', 'result_field'],
  http: ['method', 'url'],
  param: ['type', 'enum', 'min', 'max', 'optional'],
};
export type More = Record<string, unknown>;

/** What is in a part of a manifest that this page does not know. */
export function rest(part: keyof typeof known, v: unknown): More | undefined {
  const more = Object.entries(v && typeof v === 'object' ? v : {}).filter(([k, x]) => x !== undefined && !known[part].includes(k));
  return more.length ? Object.fromEntries(more) : undefined;
}

interface Shape {
  caps?: object; caps_by_group?: object; seasons?: { name: string; caps?: object; caps_by_group?: object }[];
  economy?: object; http?: object; params?: object;
}

/** Every unknown field of a tool, by the way to it, like caps.per_week_calls. */
export function unknownIn(t: Shape): [path: string, value: string][] {
  const out: [string, string][] = [];
  const add = (path: string, part: keyof typeof known, v: unknown) => {
    for (const [k, x] of Object.entries(rest(part, v) ?? {})) out.push([path + k, JSON.stringify(x)]);
  };
  const groups = (path: string, g: object = {}) => { for (const [name, c] of Object.entries(g)) add(`${path}caps_by_group.${name}.`, 'groupCaps', c); };
  add('', 'tool', t);
  add('caps.', 'caps', t.caps);
  groups('', t.caps_by_group);
  t.seasons?.forEach((s, i) => {
    const path = `seasons.${s.name || i + 1}.`;
    add(path, 'season', s);
    add(path + 'caps.', 'seasonCaps', s.caps);
    groups(path, s.caps_by_group);
  });
  add('economy.', 'economy', t.economy);
  add('http.', 'http', t.http);
  for (const [name, p] of Object.entries(t.params ?? {})) add(`params.${name}.`, 'param', p);
  return out;
}

/** The same content gives the same text, whatever the order of the names. Empty parts count as missing. */
export function content(v: unknown): string {
  const tidy = (x: unknown): unknown => {
    if (Array.isArray(x)) return x.map(tidy);
    if (typeof x !== 'object' || x === null) return x;
    const parts = Object.entries(x).sort(([a], [b]) => (a < b ? -1 : 1)).map(([k, y]) => [k, tidy(y)] as const)
      .filter(([, y]) => y !== undefined && !(y && typeof y === 'object' && !Array.isArray(y) && !Object.keys(y).length));
    return Object.fromEntries(parts);
  };
  return JSON.stringify(tidy(v)) ?? '';
}
