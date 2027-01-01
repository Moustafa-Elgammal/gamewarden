import { useState } from 'react';
import { api, ApiError } from './api';
import { Icon } from './icons';
import { count, Empty, Problem, Select, whenIn } from './ui';

interface Judged {
  name: string; calls: number; players: number;
  refused_cooldown: number; refused_day: number; players_refused: number; refused_before: number;
}
interface Answer {
  rev: number; live: number;
  from?: string; to?: string; // missing when there was nothing to ask the gateway
  complete: boolean; stopped: '' | 'time' | 'players';
  first_call: string | null; players_refused: number; tools: Judged[];
  not_covered: { tool: string; why: 'amount' | 'game' | 'variants' | 'too_many' }[];
}

const periods: [string, string][] = [['1', 'Today'], ['3', 'Last 3 days'], ['7', 'Last 7 days']];
const n = (number: number, one: string) => `${count(number)} ${one}${number === 1 ? '' : 's'}`;

function explain(e: Error) {
  const code = e instanceof ApiError ? e.code : '';
  if (code === 'slow_down') return 'You asked for this very often in the last hour. Wait some minutes, then try again.';
  if (code === 'gateway_busy') return 'The gateway could not answer in time, or somebody else is asking it right now. Try fewer days, or try again in a moment.';
  return e.message;
}

/** What the limits of a draft would have refused. It is only a help: publishing never waits for it. */
export function Preview({ at, rev, live }: { at: string; rev: number; live: number }) {
  const [days, setDays] = useState('7');
  const [busy, setBusy] = useState(false);
  const [data, setData] = useState<Answer>();
  const [problem, setProblem] = useState('');
  const [old, setOld] = useState(false);
  const run = async () => {
    setBusy(true);
    setProblem('');
    setOld(false);
    setData(undefined);
    try {
      const got = await api<Answer>('GET', `${at}/preview?days=${days}`);
      // The numbers are for the draft as it is now, which may not be the one on this page.
      if (got.rev !== rev || got.live !== live) setProblem('This draft or the live tools changed meanwhile. Reload the page, then ask again.');
      else setData(got);
    } catch (e) {
      if (e instanceof ApiError && e.code === 'signed_out') location.reload();
      if (e instanceof ApiError && e.code === 'not_available') setOld(true);
      else setProblem(explain(e as Error));
    } finally {
      setBusy(false);
    }
  };
  return (
    <section>
      <h2>What these limits would have refused</h2>
      <p className="muted">Checks the recorded calls of players against the calls a day and the seconds between calls in this draft. It changes nothing. The amount a day is not covered, because the amounts of past calls are not kept. Limits for all players together, for groups and for seasons are not covered either.</p>
      <form className="filters" onSubmit={(e) => { e.preventDefault(); void run(); }}>
        <Select label="Recorded calls of" value={days} set={setDays} options={periods} />
        <button className="quiet" disabled={busy}><Icon name="search" />{busy ? 'Working…' : 'Check past calls'}</button>
      </form>
      <Problem text={problem} />
      <div role="status">
        {old && <p className="notice">This gateway is too old to show this. You can still publish.</p>}
        {data && <Summary data={data} />}
      </div>
      {data && <Details data={data} />}
    </section>
  );
}

/** The answer in short. It is read out when it arrives, so it has everything that limits it. */
function Summary({ data }: { data: Answer }) {
  if (!data.tools.length) return <Empty icon="info">This draft does not change the calls a day or the seconds between calls of any tool, so there is nothing to check.</Empty>;
  const calls = data.tools.reduce((sum, t) => sum + t.calls, 0);
  const refused = data.players_refused > 0 ? `These limits would have refused calls of ${data.complete ? '' : 'at least '}${n(data.players_refused, 'player')}.`
    : calls > 0 ? `${data.complete ? 'None' : 'So far, none'} of the ${n(calls, 'judged call')} would have been refused.`
      : 'There was no call to judge.';
  return (
    <>
      {!data.complete && (
        <p className="notice">
          <strong>Only a part of the period.</strong> {data.stopped === 'players' ? 'There were too many players to check all of them.' : 'There were too many calls to check all of them in time.'} The
          numbers end at {whenIn(data.to!)}. What came after that is not in them, so the real numbers can be higher. Try fewer days.
        </p>
      )}
      {data.first_call
        ? <p><strong>{refused}</strong> From {whenIn(data.from!)} to {whenIn(data.to!)}.</p>
        : <Empty icon="info">No recorded calls of these tools from {whenIn(data.from!)} to {whenIn(data.to!)}. This says nothing about how the new limits will work.</Empty>}
    </>
  );
}

function Details({ data }: { data: Answer }) {
  const why = (reason: Answer['not_covered'][number]['why']) => data.not_covered.filter((x) => x.why === reason).map((x) => x.tool);
  const [amounts, games, variants, tooMany] = [why('amount'), why('game'), why('variants'), why('too_many')];
  return (
    <>
      {data.first_call && (
        <>
          <p className="muted">The oldest recorded call of these tools in this period is from {whenIn(data.first_call)}. If your studio keeps calls for a shorter time, older ones are missing here.</p>
          {data.tools.map((t) => <ToolResult key={t.name} t={t} />)}
        </>
      )}
      {amounts.length > 0 && <p className="notice">Not covered: the new amount a day of {amounts.join(', ')}. It can refuse more calls than you see here.</p>}
      {games.length > 0 && <p className="notice">Not covered: the limit for all players together of {games.join(', ')}.</p>}
      {variants.length > 0 && <p className="notice">Not the whole answer for {variants.join(', ')}: this counts as if no player were in a group and no season were on, because past calls do not say that.</p>}
      {tooMany.length > 0 && <p className="notice">Only the first {count(data.tools.length)} tools by name were checked. Not checked: {tooMany.join(', ')}.</p>}
      {data.tools.length > 0 && <p className="muted">This repeats what happened. With other limits, players and their agents would have done other things. Calls that were never recorded are missing. The limit a minute, stopped tools and what an agent is allowed to do are not checked. Days start at midnight UTC, like the limits.</p>}
    </>
  );
}

function ToolResult({ t }: { t: Judged }) {
  const refused = t.refused_cooldown + t.refused_day;
  return (
    <div className="diff" style={{ overflowWrap: 'anywhere' }}>
      <h3>{t.name}</h3>
      <dl>
        <dt>Would be refused</dt>
        <dd>{t.calls === 0 ? 'No calls to judge' : <><strong>{count(refused)} of {n(t.calls, 'call')}</strong>, from {count(t.players_refused)} of {n(t.players, 'player')}</>}</dd>
        {refused > 0 && <><dt>Why</dt><dd>{[t.refused_cooldown > 0 && `${count(t.refused_cooldown)} too soon after the last call`, t.refused_day > 0 && `${count(t.refused_day)} over the calls a day`].filter(Boolean).join('\n')}</dd></>}
        {t.refused_before > 0 && <><dt>Not judged</dt><dd>{n(t.refused_before, 'call')} that the limits of that time refused. Nobody knows if they would have worked.</dd></>}
      </dl>
    </div>
  );
}
