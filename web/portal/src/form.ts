import type { Caps, Groups, Param, PlayerCaps, Season, Tool } from './api';
import { allLimits, gameLimits, playerLimits, type Limit } from './caps.ts';
import { rest, type More } from './unknown.ts';

// What the form of a tool holds while somebody types, and the way from a tool to it and back. A tool that
// nobody changed must come back with everything in it: test/form.test.js.

export type Texts = Partial<Record<Limit, string>>;
// was: what the input had, for what the form does not show for its type.
export interface Input { key: number; more?: More; was?: Param; name: string; type: string; optional: boolean; min: string; max: string; choices: string }
// more: fields that a newer gateway has and this page does not know. They go back as they came.
export interface GroupText { name: string; caps: Texts; more?: More }
export interface SeasonText { key: number; name: string; from: string; to: string; caps: Texts; groups: GroupText[]; more?: More; moreCaps?: More }
export interface Form {
  name: string; description: string; tier: string; confirm: boolean; backend: string; method: string; url: string;
  caps: Texts; amountParam: string; groups: GroupText[]; seasons: SeasonText[];
  flow: string; unit: string; resultField: string; inputs: Input[];
  more?: More; moreCaps?: More; moreEconomy?: More; moreHttp?: More;
}

/** Each limit by the name people see. */
export const limitNames: Record<Limit, string> = {
  per_day_amount: 'Amount a day', per_day_calls: 'Calls a day', cooldown_seconds: 'Seconds between calls',
  game_per_day_amount: 'Amount a day, all players', game_per_day_calls: 'Calls a day, all players',
};

let keys = 0;
export const input = (name = '', p: Param = { type: 'string' }): Input => ({
  key: ++keys, more: rest('param', p), was: p, name, type: p.type, optional: !!p.optional, min: p.min?.toString() ?? '', max: p.max?.toString() ?? '', choices: p.enum?.join('\n') ?? '',
});
export const season = (s?: Season): SeasonText => ({
  key: ++keys, name: s?.name ?? '', from: s?.from ?? '', to: s?.to ?? '', caps: texts(s?.caps), groups: groupTexts(s?.caps_by_group),
  more: rest('season', s), moreCaps: rest('seasonCaps', s?.caps),
});
const texts = (c: Caps = {}, limits: readonly Limit[] = allLimits): Texts => Object.fromEntries(limits.filter((k) => c[k]).map((k) => [k, String(c[k])]));
const groupTexts = (g: Groups = {}): GroupText[] => Object.entries(g).map(([name, caps]) => ({ name, caps: texts(caps, playerLimits), more: rest('groupCaps', caps) }));

export const formOf = (t?: Tool): Form => ({
  name: t?.name ?? '', description: t?.description ?? '', tier: t?.tier ?? 'read', confirm: !!t?.confirm,
  backend: t?.backend || 'http', method: t?.http.method || 'GET', url: t?.http.url ?? '',
  caps: texts(t?.caps), amountParam: t?.caps?.amount_param ?? '', groups: groupTexts(t?.caps_by_group), seasons: (t?.seasons ?? []).map(season),
  flow: t?.economy?.flow ?? '', unit: t?.economy?.unit ?? '', resultField: t?.economy?.result_field ?? '',
  inputs: Object.entries(t?.params ?? {}).map(([n, p]) => input(n, p)),
  more: rest('tool', t), moreCaps: rest('caps', t?.caps), moreEconomy: rest('economy', t?.economy), moreHttp: rest('http', t?.http),
});

export const acts = (f: Form) => f.tier !== 'read';
/** The limits that a player of this tool can have. A tool that only looks has no limits for a day. */
export const limitsFor = (f: Form): readonly (keyof PlayerCaps)[] => (acts(f) ? playerLimits : ['cooldown_seconds']);

/** Whether all players together can have a limit. In the player's own client nobody can check what happened. */
export const forGame = (f: Form) => acts(f) && f.backend !== 'relay';

/** The tool as far as it can be read while somebody types, for the hints next to the fields. */
export function soFar(f: Form): Tool {
  const read = (c: Texts): Caps => Object.fromEntries(allLimits.filter((k) => Number(c[k]) > 0).map((k) => [k, Number(c[k])]));
  const groups = (g: GroupText[]): Groups => Object.fromEntries(g.map((x) => [x.name, read(x.caps)]));
  return {
    name: f.name, description: '', tier: f.tier, http: { method: '', url: '' }, caps: read(f.caps), caps_by_group: groups(f.groups),
    seasons: f.seasons.map((s) => ({ name: s.name, from: s.from, to: s.to, caps: read(s.caps), caps_by_group: groups(s.groups) })),
  };
}

function whole(label: string, v = ''): number | undefined {
  if (!v.trim()) return undefined;
  const n = Number(v);
  if (!Number.isSafeInteger(n)) throw new Error(`${label}: enter a whole number.`);
  return n;
}

function numbers(c: Texts, limits: readonly Limit[], where = ''): Caps {
  const out: Caps = {};
  for (const k of limits) {
    const label = where ? `${where}, ${limitNames[k].toLowerCase()}` : limitNames[k];
    const n = whole(label, c[k]);
    if (where && n !== undefined && n < 1) throw new Error(`${label}: enter 1 or more. Leave it empty to keep the usual limit.`);
    if (n) out[k] = n;
  }
  return out;
}

/** Limits that differ from the usual ones. Each needs a usual one, so that no player is ever without a limit. */
function other(c: Texts, limits: readonly Limit[], where: string, usual: Caps, more?: More): Caps | undefined {
  const out: Caps = { ...more, ...numbers(c, limits, where) };
  for (const k of limits) if (out[k] && !usual[k]) throw new Error(`${where}: the tool itself has no limit for “${limitNames[k]}”. Set that one first, or empty this one.`);
  return Object.keys(out).length ? out : undefined;
}

function byGroup(groups: GroupText[], limits: readonly Limit[], where: string, usual: Caps): Groups | undefined {
  const out = groups.map((g) => [g.name, other(g.caps, limits, `${where}Group ${g.name}`, usual, g.more)] as const).filter((x): x is [string, Caps] => !!x[1]);
  return out.length ? Object.fromEntries(out) : undefined;
}

function seasonOf(s: SeasonText, mine: readonly Limit[], all: readonly Limit[], usual: Caps): Season {
  const name = s.name.trim();
  if (!name) throw new Error('Each season needs a name.');
  if (!s.from || !s.to) throw new Error(`Season ${name}: enter the day and the time when it begins and ends.`);
  if (Date.parse(s.to) <= Date.parse(s.from)) throw new Error(`Season ${name}: it ends before it begins.`);
  return { ...s.more, name, from: s.from, to: s.to, caps: other(s.caps, all, `Season ${name}`, usual, s.moreCaps), caps_by_group: byGroup(s.groups, mine, `Season ${name}: `, usual) };
}

function paramsOf(inputs: Input[]): Record<string, Param> | undefined {
  const params: Record<string, Param> = {};
  for (const i of inputs) {
    if (!/^[a-z][a-z0-9_]*$/.test(i.name)) throw new Error('Each input needs a name of lowercase letters, digits and underscores.');
    if (Object.hasOwn(params, i.name)) throw new Error(`Two inputs are called ${i.name}.`);
    const number = i.type === 'integer' || i.type === 'number';
    const choices = i.type === 'string' ? i.choices.split('\n').map((c) => c.trim()).filter(Boolean) : [];
    // Nobody can have changed what the form does not show. It goes only when the type changes.
    const kept = i.type === i.was?.type ? i.was : undefined;
    const same = i.choices === (kept?.enum?.join('\n') ?? '');
    params[i.name] = {
      ...i.more, type: i.type, optional: i.optional || undefined, enum: i.type !== 'string' || same ? kept?.enum : choices.length ? choices : undefined,
      min: number ? whole(`${i.name}, smallest`, i.min) : kept?.min, max: number ? whole(`${i.name}, largest`, i.max) : kept?.max,
    };
  }
  return inputs.length ? params : undefined;
}

/** The tool that a form describes. It throws what has to be corrected first. was is the tool before, if there was one. */
export function toolOf(f: Form, was?: Tool): Tool {
  const mine = limitsFor(f);
  const relay = f.backend === 'relay'; // any other backend has an address, also one that this page does not know
  const all = forGame(f) ? allLimits : mine;
  const caps: Caps = { ...f.moreCaps, ...numbers(f.caps, mine) };
  if (acts(f)) {
    if (forGame(f)) Object.assign(caps, numbers(f.caps, gameLimits));
    if ((caps.game_per_day_amount && !caps.per_day_amount) || (caps.game_per_day_calls && !caps.per_day_calls)) {
      throw new Error('A limit for all players together needs a limit of the same kind for each player. Otherwise one player could use up the day for everybody.');
    }
    // Without a limit it still says what is counted, for the totals and for a limit that comes later in the day.
    caps.amount_param = f.amountParam.trim() || undefined;
  }
  if (acts(f) && f.flow && !f.unit.trim()) throw new Error('The game’s economy: say what is counted, for example coins.');
  return {
    ...f.more, name: f.name, description: f.description, tier: f.tier, confirm: (acts(f) && f.confirm) || undefined, backend: f.backend === 'http' ? was?.backend && 'http' : f.backend,
    caps, caps_by_group: byGroup(f.groups, mine, '', caps), seasons: f.seasons.length ? f.seasons.map((s) => seasonOf(s, mine, all, caps)) : undefined,
    economy: acts(f) && f.flow ? { ...f.moreEconomy, flow: f.flow, unit: f.unit.trim(), result_field: (!relay && f.resultField.trim()) || undefined } : undefined,
    http: relay ? { ...f.moreHttp, method: '', url: '' } : { ...f.moreHttp, method: f.method, url: f.url },
    params: paramsOf(f.inputs),
  };
}
