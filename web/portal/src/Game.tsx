import { useEffect, useState } from 'react';
import { Activity } from './Activity';
import { api, type Active, type Game, type Switch, type Tool, type Usage } from './api';
import { Connection } from './Games';
import { Players } from './Players';
import { count, link, Problem, Select, Table, useLoad } from './ui';

const tabs = [['', 'Overview'], ['tools', 'Tools'], ['activity', 'Activity'], ['players', 'Players']] as const;

export function GamePage({ id, tab, query }: { id: string; tab: string; query: string }) {
  const { data, error } = useLoad(() => api<{ games: Game[] }>('GET', '/games'));
  const game = data?.games.find((g) => g.id === id);
  const current = tabs.find(([t]) => t === tab) ?? tabs[0];
  useEffect(() => { if (game) document.title = `${current[1]}, ${game.name}, Studio portal`; }, [game, current]);
  if (error) return <Problem text={error} />;
  if (!data) return null;
  if (!game) return <Problem text="You have no game with this id. It may have been removed." />;
  return (
    <>
      <header className="title"><h1>{game.name}</h1></header>
      <nav className="tabs" aria-label={game.name}>
        {tabs.map(([t, name]) => <a key={t} href={link(id, t)} aria-current={t === current[0] ? 'page' : undefined}>{name}</a>)}
      </nav>
      {current[0] === '' && <Overview id={id} />}
      {current[0] === 'tools' && <Tools id={id} />}
      {current[0] === 'activity' && <Activity key={query} id={id} query={query} />}
      {current[0] === 'players' && <Players id={id} canRevoke={game.permissions.includes('agent.revoke')} />}
    </>
  );
}

const describe = (s: Switch) =>
  s.tool && s.player ? `${s.tool} is stopped for ${s.player}`
    : s.tool ? `${s.tool} is stopped for everybody`
      : s.player ? `All tools are stopped for ${s.player}` : 'All tools are stopped for everybody';

function Overview({ id }: { id: string }) {
  // Each part loads on its own, so one that fails does not hide the others.
  const switches = useLoad(() => api<{ switches: Switch[] }>('GET', `/games/${id}/read/switches`), 30);
  const usage = useLoad(() => api<{ tools: Usage[] }>('GET', `/games/${id}/read/usage?hours=1`), 30);
  const players = useLoad(() => api<{ players: Active[]; more: boolean }>('GET', `/games/${id}/read/players?limit=200`), 30);
  const sum = (k: 'ok' | 'denied' | 'error') => (usage.data ? count(usage.data.tools.reduce((n, t) => n + t[k], 0)) : '…');
  const trouble = usage.data?.tools.filter((t) => t.error > 0).sort((a, b) => b.error - a.error).slice(0, 5) ?? [];
  const stopped = switches.data?.switches ?? [];
  return (
    <>
      <Connection id={id} />
      <Problem text={switches.error || usage.error || players.error} />
      {stopped.length > 0 && (
        <section>
          <h2>Stopped now</h2>
          <ul>{stopped.map((s) => <li key={`${s.tool} ${s.player}`}>{describe(s)}</li>)}</ul>
        </section>
      )}
      <h2>Last hour</h2>
      <dl className="numbers">
        <div><dt>Successful calls</dt><dd>{sum('ok')}</dd></div>
        <div><dt>Refused calls</dt><dd>{sum('denied')}</dd></div>
        <div><dt>Failed calls</dt><dd>{sum('error')}</dd></div>
        <div><dt>Players, last 15 min</dt><dd>{players.data ? count(players.data.players.length) + (players.data.more ? '+' : '') : '…'}</dd></div>
      </dl>
      {trouble.length > 0 && (
        <section>
          <h2>Tools that failed</h2>
          <Table label="Tools that failed" head={['Tool', 'Failed calls']}>
            {trouble.map((t) => <tr key={t.tool}><th scope="row"><a href={link(id, 'activity', { tool: t.tool, outcome: 'error', from: 'hour' })}>{t.tool}</a></th><td>{count(t.error)}</td></tr>)}
          </Table>
        </section>
      )}
      <p className="muted">Refused means the gateway said no, for example a limit or a cooldown. Failed means the game did not answer as it should. This page updates every 30 seconds.</p>
    </>
  );
}

const tiers: Record<string, string> = { read: 'Read only', safe: 'Safe', medium: 'Medium', sensitive: 'Sensitive' };

function limits(t: Tool) {
  const c = t.caps ?? {};
  return [
    t.confirm && 'Player confirms each call',
    c.cooldown_seconds && `Every ${count(c.cooldown_seconds)} s`,
    c.per_day_calls && `${count(c.per_day_calls)} calls a day`,
    c.per_day_amount && `${count(c.per_day_amount)} ${c.amount_param ?? ''} a day`,
  ].filter(Boolean) as string[];
}

function Tools({ id }: { id: string }) {
  const [hours, setHours] = useState('1');
  const tools = useLoad(() => api<{ manifest: { tools: Tool[] } }>('GET', `/games/${id}/read/tools`));
  const switches = useLoad(() => api<{ switches: Switch[] }>('GET', `/games/${id}/read/switches`), 30);
  const state = (tool: string) => {
    if (!switches.data) return switches.error ? 'Unknown' : '…';
    const hit = switches.data.switches.filter((s) => !s.tool || s.tool === tool);
    if (hit.some((s) => !s.player)) return 'Stopped';
    return hit.length ? `On, stopped for ${hit.length === 1 ? 'one player' : `${hit.length} players`}` : 'On';
  };
  return (
    <>
      <div className="filters">
        <Select label="Count calls of the last" value={hours} set={setHours} options={[['1', 'Hour'], ['6', '6 hours'], ['24', '24 hours']]} />
      </div>
      <Problem text={tools.error || switches.error} />
      {tools.data && <ToolTable key={hours} id={id} hours={hours} tools={tools.data.manifest.tools} state={state} />}
    </>
  );
}

function ToolTable({ id, hours, tools, state }: { id: string; hours: string; tools: Tool[]; state: (tool: string) => string }) {
  const usage = useLoad(() => api<{ tools: Usage[] }>('GET', `/games/${id}/read/usage?hours=${hours}`));
  const none = { ok: 0, denied: 0, error: 0, players: 0 };
  return (
    <>
      <Problem text={usage.error} />
      <Table label="Tools" head={['Tool', 'State', 'Risk', 'Limits', 'Successful', 'Refused', 'Failed', 'Players']}>
        {tools.map((t) => {
          const u = usage.data && (usage.data.tools.find((x) => x.tool === t.name) ?? none);
          const s = state(t.name);
          return (
            <tr key={t.name}>
              <th scope="row"><a href={link(id, 'activity', { tool: t.name, from: 'today' })}>{t.name}</a><br /><small>{t.description}</small></th>
              <td>{s === 'Stopped' ? <span className="tag">{s}</span> : s}</td>
              <td>{tiers[t.tier] ?? t.tier}</td>
              <td>{limits(t).map((l) => <div key={l}>{l}</div>)}</td>
              {(['ok', 'denied', 'error', 'players'] as const).map((k) => <td key={k} className="num">{u ? count(u[k]) : usage.error ? '?' : '…'}</td>)}
            </tr>
          );
        })}
      </Table>
    </>
  );
}
