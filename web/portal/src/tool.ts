import { own, type Manifest, type Tool } from './api';
import { count } from './ui';

export const tiers: Record<string, string> = { read: 'Read only', safe: 'Safe', medium: 'Medium', sensitive: 'Sensitive' };

export function limits(t: Tool) {
  const c = t.caps ?? {};
  return [
    t.confirm && 'Player confirms each call',
    c.cooldown_seconds && `Every ${count(c.cooldown_seconds)} s`,
    c.per_day_calls && `${count(c.per_day_calls)} calls a day`,
    c.per_day_amount && `${count(c.per_day_amount)} ${c.amount_param ?? ''} a day`,
  ].filter(Boolean) as string[];
}

/** Every setting of a tool by the name people see, so two tools can be compared line by line. */
function settings(t: Tool): Map<string, string> {
  const c = t.caps ?? {};
  const out = new Map<string, string>();
  const set = (name: string, v: unknown) => { if (v !== undefined && v !== '' && v !== 0 && v !== false) out.set(name, v === true ? 'Yes' : String(v)); };
  set('Description', t.description);
  set('Risk', own(tiers, t.tier) ?? t.tier);
  set('Player confirms', t.confirm);
  set('Seconds between calls', c.cooldown_seconds);
  set('Calls a day', c.per_day_calls);
  set('Amount a day', c.per_day_amount);
  set('Amount is', c.amount_param);
  set('Goes to', t.backend === 'relay' ? 'The game client' : `${t.http.method} ${t.http.url}`);
  for (const [name, p] of Object.entries(t.params ?? {})) {
    set(`Input ${name}`, [p.type, p.optional && 'optional', p.min !== undefined && `from ${p.min}`, p.max !== undefined && `to ${p.max}`,
      p.enum?.length && `one of ${p.enum.map((v) => JSON.stringify(v)).join(', ')}`].filter(Boolean).join(', '));
  }
  return out;
}

export interface Difference { tool: string; kind: 'New' | 'Removed' | 'Changed'; lines: { name: string; before?: string; after?: string }[] }

export function compare(before: Manifest, after: Manifest): Difference[] {
  const old = new Map(before.tools.map((t) => [t.name, t]));
  const out: Difference[] = [];
  const lines = (a: Map<string, string>, b: Map<string, string>) =>
    [...new Set([...a.keys(), ...b.keys()])].filter((k) => a.get(k) !== b.get(k)).map((name) => ({ name, before: a.get(name), after: b.get(name) }));
  for (const t of after.tools) {
    const was = old.get(t.name);
    old.delete(t.name);
    const l = lines(was ? settings(was) : new Map(), settings(t));
    if (l.length) out.push({ tool: t.name, kind: was ? 'Changed' : 'New', lines: l });
  }
  for (const t of old.values()) out.push({ tool: t.name, kind: 'Removed', lines: [] });
  if ((before.game ?? '') !== (after.game ?? '')) out.push({ tool: 'The game’s name', kind: 'Changed', lines: [{ name: 'Name', before: before.game, after: after.game }] });
  return out;
}

/** What a gateway refuses in this tool although it may run already, because the rule is newer than the tool. */
export function mistakes(t: Tool): string[] {
  const of = t.caps?.per_day_amount ? t.caps.amount_param : undefined;
  const p = of ? t.params?.[of] : undefined;
  return [
    p?.type === 'integer' && (p.optional || p.min === undefined || p.min < 0)
      && `The amount a day counts the input ${of}. Give ${of} a smallest value of 0 or more, and do not make it optional.`,
    /[?#]/.test(t.http.url) && 'The path cannot have a ? or a #. An input that is not in the path is sent to the game anyway.',
  ].filter(Boolean) as string[];
}

/** False when a number is too large for a browser to keep exactly. Saving would change it. */
export function exact(v: unknown): boolean {
  if (typeof v === 'number') return Number.isSafeInteger(v);
  return typeof v !== 'object' || v === null || Object.values(v).every(exact);
}
