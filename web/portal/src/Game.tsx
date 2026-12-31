import { useEffect, useState } from 'react';
import { Activity } from './Activity';
import { api, type Active, type Game, type Live, type Switch, type Usage } from './api';
import { Boundary } from './Boundary';
import { Changes, DraftPage, VersionPage } from './Changes';
import { Connection } from './Games';
import { Players } from './Players';
import { describe, StartButton, StopDialog } from './Stop';
import { limits, tiers } from './tool';
import { count, link, Problem, Select, Table, useLoad } from './ui';

const tabs = [['', 'Overview'], ['tools', 'Tools'], ['changes', 'Changes'], ['activity', 'Activity'], ['players', 'Players']] as const;

export function GamePage({ id, tab, query }: { id: string; tab: string; query: string }) {
  const { data, error } = useLoad(() => api<{ games: Game[] }>('GET', '/games'));
  const game = data?.games.find((g) => g.id === id);
  const current = tabs.find(([t]) => t === (tab === 'draft' || tab === 'version' ? 'changes' : tab)) ?? tabs[0];
  const can = (p: Game['permissions'][number]) => !!game?.permissions.includes(p);
  const item = new URLSearchParams(query).get('id') ?? '';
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
      {/* The tabs stay when one of them breaks, so there is always a way to the stop button. */}
      <Boundary what="This part" at={`${tab}?${query}`}>
        {current[0] === '' && <Overview id={id} canStop={can('tool.stop')} />}
        {current[0] === 'tools' && <Tools id={id} canStop={can('tool.stop')} />}
        {tab === 'changes' && <Changes game={game} />}
        {tab === 'draft' && <DraftPage key={item} game={game} id={item} />}
        {tab === 'version' && <VersionPage key={item} game={game} id={item} />}
        {current[0] === 'activity' && <Activity key={query} id={id} query={query} />}
        {current[0] === 'players' && <Players id={id} canRevoke={can('agent.revoke')} canStop={can('tool.stop')} />}
      </Boundary>
    </>
  );
}

function Overview({ id, canStop }: { id: string; canStop: boolean }) {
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
          <ul className="stopped">{stopped.map((s) => <li key={`${s.tool} ${s.player}`} className="row">{describe(s)} {canStop && <StartButton id={id} what={s} done={switches.reload} />}</li>)}</ul>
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

function Tools({ id, canStop }: { id: string; canStop: boolean }) {
  const [stop, setStop] = useState<{ tool?: string }>();
  const [hours, setHours] = useState('1');
  const tools = useLoad(() => api<Live>('GET', `/games/${id}/read/tools`));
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
        {canStop && <button className="danger" onClick={() => setStop({})}>Stop every tool</button>}
      </div>
      <Problem text={tools.error || switches.error} />
      {/* Stopping every tool must stay possible when this list breaks. */}
      <Boundary what="The list of tools" at={hours}>
        {tools.data && <ToolTable key={hours} id={id} hours={hours} live={tools.data} state={state} switches={switches.data?.switches} reload={switches.reload} stop={canStop ? (tool) => setStop({ tool }) : undefined} />}
      </Boundary>
      {stop && <StopDialog id={id} tool={stop.tool} close={() => setStop(undefined)} done={() => { setStop(undefined); void switches.reload(); }} />}
    </>
  );
}

function ToolTable({ id, hours, live, state, switches, reload, stop }: {
  id: string; hours: string; live: Live; state: (tool: string) => string; switches?: Switch[]; reload: () => Promise<void>; stop?: (tool: string) => void;
}) {
  const usage = useLoad(() => api<{ tools: Usage[] }>('GET', `/games/${id}/read/usage?hours=${hours}`));
  const none = { ok: 0, denied: 0, error: 0, players: 0 };
  return (
    <>
      <Problem text={usage.error} />
      <Table label="Tools" head={['Tool', 'State', 'Risk', 'Limits', 'Successful', 'Refused', 'Failed', 'Players', ...(stop ? ['Change'] : [])]}>
        {live.manifest.tools.map((t) => {
          const u = usage.data && (usage.data.tools.find((x) => x.tool === t.name) ?? none);
          const s = state(t.name);
          return (
            <tr key={t.name}>
              <th scope="row"><a href={link(id, 'activity', { tool: t.name, from: 'today' })}>{t.name}</a><br /><small>{t.description}</small></th>
              <td>{s === 'Stopped' ? <span className="tag">{s}</span> : s}</td>
              <td>{tiers[t.tier] ?? t.tier}</td>
              <td>{limits(t).map((l) => <div key={l}>{l}</div>)}</td>
              {(['ok', 'denied', 'error', 'players'] as const).map((k) => <td key={k} className="num">{u ? count(u[k]) : usage.error ? '?' : '…'}</td>)}
              {stop && (
                <td>
                  {switches?.some((x) => x.tool === t.name && !x.player)
                    ? <StartButton id={id} what={{ tool: t.name }} done={reload} />
                    : <button className="quiet" aria-label={`Stop ${t.name}`} onClick={() => stop(t.name)}>Stop</button>}
                </td>
              )}
            </tr>
          );
        })}
      </Table>
    </>
  );
}
