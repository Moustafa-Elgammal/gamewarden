import { useEffect, useState } from 'react';
import { Activity } from './Activity';
import { api, type Active, type Change, type Game, type Live, type Switch, type Tool, type Usage } from './api';
import { Boundary } from './Boundary';
import { Changes, DraftPage, VersionPage } from './Changes';
import { Connection } from './Games';
import { Economy } from './Economy';
import { Icon, type IconName } from './icons';
import { Players } from './Players';
import { describe, StartButton, StopDialog } from './Stop';
import { exact } from './tool';
import { ToolForm } from './ToolForm';
import { ToolInfo } from './ToolInfo';
import { Badge, Calls, count, Empty, link, Loading, most, notify, Problem, Select, Table, useLoad, useNow } from './ui';

const tabs: [string, string, IconName][] = [['', 'Overview', 'overview'], ['tools', 'Tools', 'tools'], ['changes', 'Changes', 'changes'], ['activity', 'Activity', 'activity'], ['economy', 'Economy', 'economy'], ['players', 'Players', 'players']];

/** What was stopped at the last answer, undefined before the first one. With an error, it may be different by now. */
interface Stops { list?: Switch[]; error: string; reload: () => Promise<void> }

export function GamePage({ id, tab, query }: { id: string; tab: string; query: string }) {
  const { data, error } = useLoad(() => api<{ games: Game[] }>('GET', '/games'));
  const game = data?.games.find((g) => g.id === id);
  const current = tabs.find(([t]) => t === (tab === 'draft' || tab === 'version' ? 'changes' : tab)) ?? tabs[0]!;
  const can = (p: Game['permissions'][number]) => !!game?.permissions.includes(p);
  const item = new URLSearchParams(query).get('id') ?? '';
  useEffect(() => { if (game) document.title = `${current[1]}, ${game.name}, Studio portal`; }, [game, current]);
  const switches = useLoad(() => api<{ switches: Switch[] }>('GET', `/games/${id}/read/switches`), 30);
  const [stopAll, setStopAll] = useState(false);
  if (error) return <Problem text={error} />;
  if (!data) return <Loading />;
  if (!game) return <Problem text="You have no game with this id. It may have been removed." />;
  const list = switches.data?.switches;
  const stops: Stops = { list: Array.isArray(list) ? list : undefined, error: switches.error, reload: switches.reload };
  const stopped = stops.list?.length ?? 0;
  return (
    <>
      <header className="title">
        <div className="game">
          <span className="sign" aria-hidden="true">{game.name.slice(0, 1).toUpperCase()}</span>
          <div><h1>{game.name}</h1><Connection id={id} /></div>
        </div>
        {can('tool.stop') && <button className="danger quiet" onClick={() => setStopAll(true)}><Icon name="stop" />Stop every tool</button>}
      </header>
      <nav className="tabs" aria-label={game.name}>
        {tabs.map(([t, name, icon]) => <a key={t} href={link(id, t)} aria-current={t === current[0] ? 'page' : undefined}><Icon name={icon} />{name}</a>)}
      </nav>
      {stopped > 0 && current[0] !== '' && (
        <p className="halt"><Icon name="stop" />{stopped === 1 ? 'Something is stopped in this game.' : `${count(stopped)} stops are on in this game.`} <a href={link(id)}>See what is stopped</a></p>
      )}
      {stops.error && !['', 'tools'].includes(current[0]) && <Problem text={`Nobody can tell right now what is stopped in this game. ${stops.error}`} />}
      {/* The tabs and the stop button stay when one part breaks, so there is always a way out. */}
      <Boundary what="This part" at={`${tab}?${query}`}>
        {current[0] === '' && <Overview id={id} canStop={can('tool.stop')} stops={stops} />}
        {current[0] === 'tools' && <Tools id={id} canStop={can('tool.stop')} canDraft={can('tool.draft')} stops={stops} />}
        {tab === 'changes' && <Changes game={game} />}
        {tab === 'draft' && <DraftPage key={item} game={game} id={item} />}
        {tab === 'version' && <VersionPage key={item} game={game} id={item} />}
        {current[0] === 'activity' && <Activity key={query} id={id} query={query} />}
        {current[0] === 'economy' && <Economy id={id} />}
        {current[0] === 'players' && <Players id={id} canRevoke={can('agent.revoke')} canStop={can('tool.stop')} stopped={switches.reload} />}
      </Boundary>
      {stopAll && <StopDialog id={id} close={() => setStopAll(false)} done={() => { setStopAll(false); void switches.reload(); }} />}
    </>
  );
}

function Overview({ id, canStop, stops }: { id: string; canStop: boolean; stops: Stops }) {
  // Each part loads on its own, so one that fails does not hide the others.
  const usage = useLoad(() => api<{ tools: Usage[] }>('GET', `/games/${id}/read/usage?hours=1`), 30);
  const players = useLoad(() => api<{ players: Active[]; more: boolean }>('GET', `/games/${id}/read/players?limit=200`), 30);
  const total = (k: 'ok' | 'denied' | 'error') => usage.data?.tools.reduce((n, t) => n + t[k], 0);
  const show = (n?: number) => (n === undefined ? '…' : count(n));
  const failed = total('error');
  const all = (t: Usage) => t.ok + t.denied + t.error;
  // Failures first: they are what somebody has to look at.
  const busy = usage.data?.tools.filter((t) => all(t) > 0).sort((a, b) => b.error - a.error || all(b) - all(a)).slice(0, 8);
  return (
    <>
      <Problem text={stops.error || usage.error || players.error} />
      {!!stops.list?.length && (
        <section>
          <h2>Stopped now</h2>
          <ul className="stopped">{stops.list.map((s) => <li key={`${s.tool} ${s.player}`} className="row"><span><Icon name="stop" />{describe(s)}</span> {canStop && <StartButton id={id} what={s} done={stops.reload} />}</li>)}</ul>
        </section>
      )}
      {stops.list?.length === 0 && !stops.error && <p className="calm"><Icon name="check" />Nothing is stopped. Agents can use the tools within their limits.</p>}
      <section>
        <h2>Last hour</h2>
        <dl className="numbers">
          <div className="ok"><dt><Icon name="check" />Successful calls</dt><dd>{show(total('ok'))}</dd></div>
          <div className="warn"><dt><Icon name="cross" />Refused calls</dt><dd>{show(total('denied'))}</dd></div>
          <div className={failed ? 'bad' : undefined}><dt><Icon name="warn" />Failed calls</dt><dd>{show(failed)}</dd></div>
          <div><dt><Icon name="players" />Players, last 15 min</dt><dd>{players.data ? count(players.data.players.length) + (players.data.more ? '+' : '') : '…'}</dd></div>
        </dl>
      </section>
      <section>
        <h2>Calls by tool</h2>
        {!usage.data && !usage.error && <Loading />}
        {busy?.length === 0 && <Empty icon="activity">No agent used a tool in the last hour.</Empty>}
        {!!busy?.length && (
          <Table label="Calls by tool" head={['Tool', 'Calls']}>
            {busy.map((t) => (
              <tr key={t.tool}>
                <th scope="row"><a href={link(id, 'activity', { tool: t.tool, outcome: t.error ? 'error' : '', from: 'hour' })}>{t.tool}</a></th>
                <td><Calls {...t} of={most(busy)} /></td>
              </tr>
            ))}
          </Table>
        )}
      </section>
      <p className="muted">Refused means the gateway said no, for example because of a limit. Failed means the game did not answer as it should. This page updates every 30 seconds.</p>
    </>
  );
}

function Tools({ id, canStop, canDraft, stops }: { id: string; canStop: boolean; canDraft: boolean; stops: Stops }) {
  const [stop, setStop] = useState<string>();
  const [edit, setEdit] = useState<Tool>();
  const [hours, setHours] = useState('1');
  const tools = useLoad(() => api<Live>('GET', `/games/${id}/read/tools`));
  return (
    <>
      {/* A gateway may send anything, and this line is outside the boundary of the list. */}
      {Number.isInteger(tools.data?.version?.id) && (
        <p className="muted lead">
          These tools come from version {tools.data!.version.id} of the game’s manifest. {canDraft && 'Edit puts your change into a draft first. '}
          <a href={link(id, 'changes')}>All drafts and versions</a>
        </p>
      )}
      <div className="filters"><Select label="Count calls of the last" value={hours} set={setHours} options={[['1', 'Hour'], ['6', '6 hours'], ['24', '24 hours']]} /></div>
      <Problem text={tools.error || stops.error} />
      {!tools.data && !tools.error && <Loading rows={4} />}
      <Boundary what="The list of tools" at={hours}>
        {tools.data && <ToolTable key={hours} id={id} hours={hours} live={tools.data} stops={stops} stop={canStop ? setStop : undefined}
          edit={canDraft && exact(tools.data.manifest) ? setEdit : undefined} />}
      </Boundary>
      {edit && tools.data && <EditLive id={id} live={tools.data} tool={edit} close={() => setEdit(undefined)} />}
      {stop && <StopDialog id={id} tool={stop} close={() => setStop(undefined)} done={() => { setStop(undefined); void stops.reload(); }} />}
    </>
  );
}

function ToolState({ tool, stops }: { tool: string; stops: Stops }) {
  if (!stops.list && !stops.error) return <>…</>;
  const hit = (stops.list ?? []).filter((s) => !s.tool || s.tool === tool);
  if (hit.some((s) => !s.player)) return <Badge tone="bad" icon="stop">Stopped</Badge>;
  if (hit.length) return <Badge tone="warn" icon="stop">{hit.length === 1 ? 'Stopped for one player' : `Stopped for ${hit.length} players`}</Badge>;
  return stops.error ? <Badge tone="warn">Unknown</Badge> : <Badge tone="ok" icon="check">On</Badge>;
}

/** Edits a tool where people look for it. The change becomes a draft, which opens next, so nothing goes live by itself. */
function EditLive({ id, live, tool, close }: { id: string; live: Live; tool: Tool; close: () => void }) {
  const save = async (changed: Tool) => {
    const document = JSON.stringify({ ...live.manifest, tools: live.manifest.tools.map((t) => (t === tool ? changed : t)) });
    const made = await api<Change>('POST', `/games/${id}/changes`, { title: `Change ${tool.name}`, base: live.version.id, document });
    location.hash = link(id, 'draft', { id: made.id });
    notify('Your change is in a draft. Agents do not see it yet.');
  };
  return <ToolForm tool={tool} taken={live.manifest.tools.filter((t) => t !== tool).map((t) => t.name)} groups={live.manifest.groups ?? []} close={close} save={save} />;
}

function ToolTable({ id, hours, live, stops, stop, edit }: {
  id: string; hours: string; live: Live; stops: Stops; stop?: (tool: string) => void; edit?: (tool: Tool) => void;
}) {
  const usage = useLoad(() => api<{ tools: Usage[] }>('GET', `/games/${id}/read/usage?hours=${hours}`));
  const now = useNow(); // a season may begin or end while the page is open
  const none = { ok: 0, denied: 0, error: 0, players: 0 };
  return (
    <>
      <Problem text={usage.error} />
      <Table label="Tools" wide={['Calls', 'Players']} head={['Tool', 'State', 'Calls', 'Players', ...(stop || edit ? ['Change'] : [])]}>
        {live.manifest.tools.map((t) => {
          const u = usage.data && (usage.data.tools.find((x) => x.tool === t.name) ?? none);
          return (
            <tr key={t.name}>
              <th scope="row"><ToolInfo t={t} now={now}><a href={link(id, 'activity', { tool: t.name, from: 'today' })}>{t.name}</a></ToolInfo></th>
              <td><ToolState tool={t.name} stops={stops} /></td>
              <td className="wide">{u ? <Calls {...u} of={most(usage.data!.tools)} /> : usage.error ? '?' : '…'}</td>
              <td className="num wide">{u ? count(u.players) : usage.error ? '?' : '…'}</td>
              {(stop || edit) && (
                <td><div className="row">
                  {stop && (stops.list?.some((x) => x.tool === t.name && !x.player)
                    ? <StartButton id={id} what={{ tool: t.name }} done={stops.reload} />
                    : <button className="danger quiet" aria-label={`Stop ${t.name}`} onClick={() => stop(t.name)}>Stop</button>)}
                  {edit && <button className="quiet" aria-label={`Edit ${t.name}`} onClick={() => edit(t)}>Edit</button>}
                </div></td>
              )}
            </tr>
          );
        })}
      </Table>
    </>
  );
}
