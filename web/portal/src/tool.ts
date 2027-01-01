import type { Caps, Manifest, Tool } from './api';
import { allLimits, playerLimits, type Limit } from './caps.ts';
import { limitNames } from './form.ts';
import { own } from './own.ts';
import { moment } from './time.ts';
import { content, rest, unknownIn } from './unknown.ts';

export const tiers: Record<string, string> = { read: 'Read only', safe: 'Safe', medium: 'Medium', sensitive: 'Sensitive' };
const count = (n: number) => n.toLocaleString();

/** The limits of a tool in short. c is what counts now, when that is not what the tool says for everybody. */
export function limits(t: Tool, c: Caps = t.caps ?? {}) {
  const what = c.amount_param ?? '';
  return [
    t.confirm && 'Player confirms each call',
    c.cooldown_seconds && `Every ${count(c.cooldown_seconds)} s`,
    c.per_day_calls && `${count(c.per_day_calls)} calls a day`,
    c.per_day_amount && `${count(c.per_day_amount)} ${what} a day`,
    c.game_per_day_calls && `All players: ${count(c.game_per_day_calls)} calls a day`,
    c.game_per_day_amount && `All players: ${count(c.game_per_day_amount)} ${what} a day`,
  ].filter(Boolean) as string[];
}

/** Limits as words: Amount a day 300. */
export const capWords = (c: Caps = {}, names: readonly Limit[] = allLimits) => names.filter((k) => c[k]).map((k) => `${limitNames[k]}: ${count(c[k]!)}`);
const inLine = (c?: Caps) => capWords(c, playerLimits).map((w) => w.charAt(0).toLowerCase() + w.slice(1)).join(', ') || 'nothing of its own';

/** Every setting of a tool by the name people see, so two tools can be compared line by line. */
function settings(t: Tool): Map<string, string> {
  const c = t.caps ?? {};
  const out = new Map<string, string>();
  const set = (name: string, v: unknown) => {
    if (v === undefined || v === '' || v === 0 || v === false) return;
    let free = name;
    for (let i = 2; out.has(free); i++) free = `${name} (${i})`; // two seasons may have one name
    out.set(free, v === true ? 'Yes' : String(v));
  };
  set('Description', t.description);
  set('Risk', own(tiers, t.tier) ?? t.tier);
  set('Player confirms', t.confirm);
  for (const k of allLimits) set(limitNames[k], c[k]);
  set('Amount is', c.amount_param);
  for (const [name, g] of Object.entries(t.caps_by_group ?? {}).sort()) set(`Group ${name}`, capWords(g, playerLimits).join('\n') || 'Nothing of its own');
  for (const s of t.seasons ?? []) {
    set(`Season ${s.name}`, [`From ${moment(s.from)}`, `Until ${moment(s.to)}`, ...capWords(s.caps),
      ...Object.entries(s.caps_by_group ?? {}).sort().map(([name, g]) => `Group ${name}: ${inLine(g)}`)].join('\n'));
  }
  const e = t.economy;
  if (e) {
    const of = e.result_field ? `${e.result_field} in the game’s answer` : `the input ${c.amount_param ?? '?'}`;
    set('The game’s economy', `${e.flow === 'in' ? 'Brings in' : e.flow === 'out' ? 'Takes out' : e.flow} ${e.unit}, counted from ${of}`);
  }
  const address = [t.http.method, t.http.url].filter(Boolean).join(' ');
  const to = t.backend === 'relay' ? 'The game client' : t.backend && t.backend !== 'http' ? t.backend : '';
  set('Goes to', [to, address].filter(Boolean).join(': '));
  for (const [name, p] of Object.entries(t.params ?? {})) {
    set(`Input ${name}`, [p.type, p.optional && 'optional', p.min !== undefined && `from ${p.min}`, p.max !== undefined && `to ${p.max}`,
      p.enum?.length && `one of ${p.enum.map((v) => JSON.stringify(v)).join(', ')}`].filter(Boolean).join(', '));
  }
  for (const [path, v] of unknownIn(t)) set(path, v);
  return out;
}

export interface Difference { tool: string; kind: 'New' | 'Removed' | 'Changed'; lines: { name: string; before?: string; after?: string }[] }

/** What is different. Two manifests that differ in any way never give an empty list. */
export function compare(before: Manifest, after: Manifest): Difference[] {
  const old = new Map(before.tools.map((t) => [t.name, t]));
  const out: Difference[] = [];
  const lines = (a: Map<string, string>, b: Map<string, string>) =>
    [...new Set([...a.keys(), ...b.keys()])].filter((k) => a.get(k) !== b.get(k)).map((name) => ({ name, before: a.get(name), after: b.get(name) }));
  for (const t of after.tools) {
    const was = old.get(t.name);
    old.delete(t.name);
    const l = lines(was ? settings(was) : new Map(), settings(t));
    if (was && !l.length && content(was) !== content(t)) l.push({ name: 'As the gateway has it', before: content(was), after: content(t) });
    if (l.length) out.push({ tool: t.name, kind: was ? 'Changed' : 'New', lines: l });
  }
  for (const t of old.values()) out.push({ tool: t.name, kind: 'Removed', lines: [] });
  const whole = (tool: string, name: string, a?: string, b?: string) => { if ((a ?? '') !== (b ?? '')) out.push({ tool, kind: 'Changed', lines: [{ name, before: a, after: b }] }); };
  whole('The game’s name', 'Name', before.game, after.game);
  whole('Groups of players', 'Names', before.groups?.join(', '), after.groups?.join(', '));
  whole('The whole manifest', 'Version of the format', String(before.version), String(after.version));
  const [a, b] = [rest('manifest', before) ?? {}, rest('manifest', after) ?? {}];
  for (const k of new Set([...Object.keys(a), ...Object.keys(b)])) whole('The whole manifest', k, text(own(a, k)), text(own(b, k)));
  const order = (x: Manifest, y: Manifest) => x.tools.map((t) => t.name).filter((name) => y.tools.some((t) => t.name === name)).join();
  if (order(before, after) !== order(after, before) || (!out.length && content(before) !== content(after))) out.push({ tool: 'The order of the tools', kind: 'Changed', lines: [] });
  return out;
}
const text = (v: unknown) => (v === undefined ? undefined : JSON.stringify(v));

/** What a gateway refuses in this tool although it may run already, because the rule is newer than the tool. */
export function mistakes(t: Tool): string[] {
  const counted = t.caps?.per_day_amount || (t.economy && !t.economy.result_field);
  const of = counted ? t.caps?.amount_param : undefined;
  const p = of ? own(t.params ?? {}, of) : undefined;
  return [
    p?.type === 'integer' && (p.optional || p.min === undefined || p.min < 0)
      && `The amount a day counts the input ${of}. Give ${of} a smallest value of 0 or more, and do not make it optional.`,
    /[?#]/.test(t.http.url) && 'The path cannot have a ? or a #. An input that is not in the path is sent to the game anyway.',
  ].filter(Boolean) as string[];
}

/** False when a number is too large for a browser to keep exactly. Saving would change it. */
export function exact(v: unknown): boolean {
  if (typeof v === 'number') return Number.isSafeInteger(v) || (Number.isFinite(v) && !Number.isInteger(v));
  return typeof v !== 'object' || v === null || Object.values(v).every(exact);
}
