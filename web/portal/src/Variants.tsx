import { capsAt, gameLimits, playerLimits, seasonAt, stricter, usedUpBy, type Limit } from './caps';
import { forGame, limitNames, limitsFor, soFar, type Form, type GroupText, type SeasonText, type Texts } from './form';
import { Icon } from './icons';
import { fromField, toField, utc, zone } from './time';
import { count, Field, Fold } from './ui';
import type { Tool } from './api';

// The parts of a tool's form that most tools never need: limits for all players together, for a group, for a season.
// They stay closed, and each says in its title line what is in it.

const inForm: Record<Limit, string> = { ...limitNames, game_per_day_amount: 'Amount, all players together', game_per_day_calls: 'Calls, all players together' };

const spent = (t: Tool, k: (typeof gameLimits)[number], now: Date) => {
  const by = usedUpBy(t, k, now);
  if (!by) return '';
  const n = by.players;
  return n < 10 ? `Too small: ${n === 1 ? 'one player' : `${n} players`} could use it up. It has to be at least 10 times the largest limit of a player, which is ${count(by.largest)}.`
    : `${count(n)} players can use it up, if each of them uses the largest limit of a player, ${count(by.largest)}.`;
};
const never = new Date(NaN); // no season is on then

export function ForGame({ form, set }: { form: Form; set: (part: Partial<Form>) => void }) {
  const tool = soFar(form);
  const parts = gameLimits.filter((k) => form.caps[k]);
  const needs = { game_per_day_amount: 'per_day_amount', game_per_day_calls: 'per_day_calls' } as const;
  const on = gameLimits.filter((k) => form.caps[needs[k]] || form.caps[k]);
  return (
    <Fold title="Limits for all players together" note={forGame(form) && parts.length ? parts.map((k) => `${count(Number(form.caps[k]))} ${k === 'game_per_day_calls' ? 'calls' : form.amountParam} a day`).join(', ') : 'None'}>
      {!forGame(form) ? <p className="muted">Not for this tool. It runs in the player’s own game client, so the game’s server cannot confirm what happened. A player could use up the day for everybody.</p> : (
        <>
          <p className="muted">When all players together reach it, agents are refused until midnight UTC. It keeps a mistake in one tool from flooding the game.</p>
          {!on.length && <p className="muted">First set an amount a day or calls a day for each player. This limit has to be at least 10 times as large.</p>}
          <div className="pair">
            {on.map((k) => <Field key={k} label={inForm[k]} value={form.caps[k] ?? ''} set={(v) => set({ caps: { ...form.caps, [k]: v } })} hint={spent(tool, k, never) || 'Each UTC day. Empty for no limit.'} />)}
          </div>
        </>
      )}
    </Fold>
  );
}

/** Fields for limits that replace the usual ones. Only what the tool limits can have another limit. */
function Limits({ limits, usual, value, set, hint }: { limits: readonly Limit[]; usual: Texts; value: Texts; set: (v: Texts) => void; hint: (k: Limit) => string }) {
  const on = limits.filter((k) => usual[k] || value[k]);
  if (!on.length) return <p className="muted">First set a limit for each player above. Here it can get another value.</p>;
  return <div className="pair">{on.map((k) => <Field key={k} label={inForm[k]} value={value[k] ?? ''} set={(v) => set({ ...value, [k]: v })} hint={hint(k)} />)}</div>;
}

const names = (named: string[], used: GroupText[]) => [...new Set([...named, ...used.map((g) => g.name)])];
const put = (groups: GroupText[], name: string, caps: Texts) =>
  (groups.some((g) => g.name === name) ? groups.map((g) => (g.name === name ? { ...g, caps } : g)) : [...groups, { name, caps }]);
const filled = (groups: GroupText[]) => groups.filter((g) => Object.values(g.caps).some(Boolean)).map((g) => g.name);
const show = (v?: number) => (v ? count(v) : 'no limit');

export function GroupLimits({ form, named, set }: { form: Form; named: string[]; set: (g: GroupText[]) => void }) {
  const all = names(named, form.groups);
  const tool = soFar(form);
  return (
    <Fold title="Other limits for a group of players" note={filled(form.groups).join(', ') || 'None'}>
      <p className="muted">The limits above are for every player that your game’s server said nothing about, so keep them strict. A group raises them.</p>
      {!all.length && <p className="muted">This manifest names no groups yet. Open a draft and add them under “Groups of players”.</p>}
      {all.map((name) => {
        const caps = form.groups.find((g) => g.name === name)?.caps ?? {};
        return (
          <fieldset key={name} className="param">
            <legend>{name}</legend>
            {!named.includes(name) && <p className="muted">The manifest does not name this group any more.</p>}
            <Limits limits={limitsFor(form)} usual={form.caps} value={caps} set={(v) => set(put(form.groups, name, v))}
              hint={(k) => (stricter(k, Number(caps[k]), tool.caps?.[k]) ? `Stricter than the usual ${show(tool.caps?.[k])}. A player whose group the gateway was not told gets the usual one.` : `Empty: ${show(tool.caps?.[k])}, as for everybody.`)} />
          </fieldset>
        );
      })}
    </Fold>
  );
}

export function Seasons({ form, named, set, add }: { form: Form; named: string[]; set: (s: SeasonText[]) => void; add: () => void }) {
  const change = (key: number, part: Partial<SeasonText>) => set(form.seasons.map((s) => (s.key === key ? { ...s, ...part } : s)));
  const limits = [...limitsFor(form), ...(forGame(form) ? gameLimits : [])];
  const on = seasonAt(soFar(form), new Date());
  return (
    <Fold title="Other limits for a season" note={form.seasons.map((s) => s.name).filter(Boolean).join(', ') || 'None'}>
      <p className="muted">For an event. It begins and ends by itself, and nobody has to publish anything on that day.</p>
      {form.seasons.map((s, n) => (
        <fieldset key={s.key} className="param">
          <legend>{s.name || `Season ${n + 1}`}{on && on.name === s.name && on.from === s.from ? ' (on now)' : Date.parse(s.to) <= Date.now() ? ' (over)' : ''}</legend>
          <OneSeason form={form} named={named} s={s} limits={limits} change={(part) => change(s.key, part)} />
          <button type="button" className="quiet" aria-label={`Remove season ${s.name || n + 1}`} onClick={() => set(form.seasons.filter((x) => x.key !== s.key))}>Remove season</button>
        </fieldset>
      ))}
      <button type="button" className="quiet" onClick={add}><Icon name="plus" />Add season</button>
    </Fold>
  );
}

function OneSeason({ form, named, s, limits, change }: { form: Form; named: string[]; s: SeasonText; limits: readonly Limit[]; change: (part: Partial<SeasonText>) => void }) {
  // The limits while this season is on, whenever that is.
  const now = new Date(0);
  const during = (groups: GroupText[]) => soFar({ ...form, seasons: [{ ...s, from: new Date(-1).toISOString(), to: new Date(1).toISOString(), groups }] });
  const time = (label: string, k: 'from' | 'to') => (
    <Field label={label} type="datetime-local" step={/:\d\d:(?!00)\d\d/.test(s[k]) ? 1 : undefined} value={toField(s[k])} set={(v) => change({ [k]: fromField(v) })}
      hint={`${s[k] ? `That is ${utc(s[k])}. ` : ''}Your time zone is ${zone()}.`} />
  );
  return (
    <>
      <Field label="Season name" value={s.name} set={(name) => change({ name })} hint="For staff. For example winter-event." />
      <div className="pair">{time('Begins', 'from')}{time('Ends', 'to')}</div>
      <Limits limits={limits} usual={form.caps} value={s.caps} set={(caps) => change({ caps })}
        hint={(k) => (s.caps[k] && (k === 'game_per_day_amount' || k === 'game_per_day_calls') && spent(during(s.groups), k, now)) || `Empty: ${show(Number(form.caps[k]))}, as always.`} />
      {names(named, [...form.groups, ...s.groups]).length > 0 && (
        <Fold title="In this season, for a group" note={filled(s.groups).join(', ') || 'None'}>
          <p className="muted">A group keeps its own limits in a season. But a stricter limit of the season holds for groups too. Enter a limit here to give a group another one.</p>
          {names(named, [...form.groups, ...s.groups]).map((name) => {
            const without = during(s.groups.filter((g) => g.name !== name));
            return (
              <fieldset key={name} className="param">
                <legend>{name}</legend>
                <Limits limits={limits.filter((k) => (playerLimits as readonly Limit[]).includes(k))} usual={form.caps} value={s.groups.find((g) => g.name === name)?.caps ?? {}}
                  set={(caps) => change({ groups: put(s.groups, name, caps) })} hint={(k) => `Empty: ${show(capsAt(without, name, now)[k])} in this season.`} />
              </fieldset>
            );
          })}
        </Fold>
      )}
    </>
  );
}
