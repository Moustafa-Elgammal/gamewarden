import { useState } from 'react';
import { api, type Event, type Tool } from './api';
import { link, Problem, Select, Table, useLoad, when } from './ui';

const outcomes: Record<string, string> = { ok: 'Successful', denied: 'Refused', error: 'Failed' };
const periods: [string, string][] = [['', 'Any time'], ['hour', 'Last hour'], ['today', 'Today'], ['week', 'Last 7 days']];

function since(from: string) {
  const d = new Date();
  if (from === 'hour') d.setHours(d.getHours() - 1);
  else if (from === 'today') d.setHours(0, 0, 0, 0);
  else if (from === 'week') d.setDate(d.getDate() - 7);
  else return '';
  return d.toISOString().replace(/\.\d+/, '');
}

/** What the name in the Tool column is when it is not a tool of the game. */
const note = (e: Event) => (e.tier === 'player' ? 'decided by the player' : e.tool === '(unknown)' ? 'no such tool' : '');

interface Page { events: Event[]; next_before?: number }

/** The filters live in the address, so a view can be sent to a colleague. */
export function Activity({ id, query }: { id: string; query: string }) {
  const now = new URLSearchParams(query);
  const [tool, setTool] = useState(now.get('tool') ?? '');
  const [player, setPlayer] = useState(now.get('player') ?? '');
  const [outcome, setOutcome] = useState(now.get('outcome') ?? '');
  const [from, setFrom] = useState(now.get('from') ?? '');
  const [filter] = useState(() => {
    const q = new URLSearchParams();
    for (const k of ['tool', 'player', 'outcome']) if (now.get(k)) q.set(k, now.get(k)!);
    const start = since(now.get('from') ?? '');
    if (start) q.set('since', start);
    return q.toString();
  });
  const load = (before = '') => api<Page>('GET', `/games/${id}/read/activity?${filter}${before && '&before=' + before}`);
  const { data, error } = useLoad(() => load());
  const tools = useLoad(() => api<{ manifest: { tools: Tool[] } }>('GET', `/games/${id}/read/tools`));
  const [older, setOlder] = useState<Page[]>([]);
  const [moreError, setMoreError] = useState('');
  const pages = data ? [data, ...older] : [];
  const next = pages.at(-1)?.next_before;
  const more = () => load(String(next)).then((p) => { setOlder([...older, p]); setMoreError(''); }, (e: Error) => setMoreError(e.message));
  // A removed tool is not in the manifest any more, but its events are still here.
  const names = [...new Set([...(tools.data?.manifest.tools.map((t) => t.name) ?? []), ...(tool ? [tool] : [])])].sort();
  const events = pages.flatMap((p) => p.events);
  return (
    <>
      <form className="filters" onSubmit={(e) => { e.preventDefault(); location.hash = link(id, 'activity', { tool, player: player.trim(), outcome, from }); }}>
        <Select label="Tool" value={tool} set={setTool} options={[['', 'All tools'], ...names.map((n): [string, string] => [n, n])]} />
        <div className="filter">
          <label htmlFor="player">Player</label>
          <input id="player" value={player} placeholder="Exact player id" autoComplete="off" spellCheck={false} onChange={(e) => setPlayer(e.target.value)} />
        </div>
        <Select label="Result" value={outcome} set={setOutcome} options={[['', 'All results'], ...Object.entries(outcomes)]} />
        <Select label="Time" value={from} set={setFrom} options={periods} />
        <button>Show</button>
      </form>
      <Problem text={error} />
      {data && events.length === 0 && <p className="empty">Nothing matches these filters.</p>}
      {events.length > 0 && (
        <>
          <Table label="Activity" head={['Time', 'Player', 'Tool', 'Result', 'Reason']}>
            {events.map((e) => (
              <tr key={e.id}>
                <td className="nowrap">{when(e.time)}</td>
                <td>{e.tier === 'admin' ? <>{e.player} <small>(staff)</small></> : <a href={link(id, 'activity', { player: e.player })}>{e.player}</a>}</td>
                <td>{e.tool}{note(e) && <> <small>({note(e)})</small></>}</td>
                <td className={'outcome-' + e.outcome}>{outcomes[e.outcome] ?? e.outcome}</td>
                <td>{e.code}</td>
              </tr>
            ))}
          </Table>
          <Problem text={moreError} />
          <div className="actions">
            {next && <button className="quiet" onClick={() => void more()}>Show older</button>}
            <a className="button" href={`/api/games/${id}/activity.csv?${filter}`} download>Export CSV</a>
          </div>
          <p className="muted">An export holds the newest 5,000 entries that match. What an agent sent to a tool is not kept, only a fingerprint of it.</p>
        </>
      )}
    </>
  );
}
