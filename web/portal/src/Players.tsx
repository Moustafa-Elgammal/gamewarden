import { useState } from 'react';
import { api, ApiError, type Active, type Agent, type Live } from './api';
import { capsAt } from './caps';
import { moment } from './time';
import { limits } from './tool';
import { StopDialog } from './Stop';
import { Icon } from './icons';
import { Badge, Calls, Dialog, Empty, link, Loading, most, notify, Problem, Select, Table, useLoad, when } from './ui';

export function Players({ id, canRevoke, canStop, stopped }: { id: string; canRevoke: boolean; canStop: boolean; stopped: () => Promise<void> }) {
  const [minutes, setMinutes] = useState('15');
  return (
    <>
      <section>
        <h2>Active players</h2>
        <div className="filters">
          <Select label="Used a tool in the last" value={minutes} set={setMinutes} options={[['5', '5 minutes'], ['15', '15 minutes'], ['60', 'Hour']]} />
        </div>
        <Recent key={minutes} id={id} minutes={minutes} canStop={canStop} stopped={stopped} />
      </section>
      <section>
        <h2>Connected game clients</h2>
        <Clients id={id} />
      </section>
      <section>
        <h2>Linked agents</h2>
        <Agents id={id} canRevoke={canRevoke} />
      </section>
    </>
  );
}

function Recent({ id, minutes, canStop, stopped }: { id: string; minutes: string; canStop: boolean; stopped: () => Promise<void> }) {
  const [stop, setStop] = useState<string>();
  const { data, error } = useLoad(() => api<{ players: Active[]; more: boolean }>('GET', `/games/${id}/read/players?limit=200&minutes=${minutes}`), 30);
  return (
    <>
      <Problem text={error} />
      {!data && !error && <Loading />}
      {data?.players.length === 0 && <Empty icon="players">Nobody’s agent used a tool in this time.</Empty>}
      {!!data?.players.length && (
        <Table label="Active players" head={['Player', 'Last call', 'Tools', 'Calls', ...(canStop ? ['Change'] : [])]} wide={['Last call', 'Tools']}>
          {data.players.map((p) => (
            <tr key={p.player}>
              <th scope="row"><a href={link(id, 'activity', { player: p.player })}>{p.player}</a></th>
              <td className="nowrap wide">{when(p.last_seen)}</td>
              <td className="wide">{p.tools.join(', ')}</td>
              <td><Calls {...p} of={most(data.players)} /></td>
              {canStop && <td><button className="danger quiet" aria-label={`Stop tools for ${p.player}`} onClick={() => setStop(p.player)}>Stop</button></td>}
            </tr>
          ))}
        </Table>
      )}
      {data?.more && <p className="muted">These are the 200 most recent. There are more.</p>}
      {stop && <StopDialog id={id} player={stop} close={() => setStop(undefined)} done={() => { void stopped(); location.hash = link(id); }} />}
    </>
  );
}

function Clients({ id }: { id: string }) {
  const { data, error } = useLoad(async () => {
    try {
      return await api<{ players: string[]; more: boolean }>('GET', `/games/${id}/read/clients?limit=200`);
    } catch (e) {
      if (e instanceof ApiError && e.code === 'not_available') return null; // the relay is off
      throw e;
    }
  }, 30);
  if (data === null) return <p className="muted">This game does not use the relay, so its clients do not connect to the gateway.</p>;
  return (
    <>
      <Problem text={error} />
      {data?.players.length === 0 && <Empty icon="link">No game client is connected.</Empty>}
      {!!data?.players.length && <ul className="names">{data.players.map((p) => <li key={p}><a href={link(id, 'activity', { player: p })}>{p}</a></li>)}</ul>}
      {data?.more && <p className="muted">These are the first 200 by name. There are more.</p>}
    </>
  );
}

interface AgentPage { grants: Agent[]; next_cursor?: string }

function Agents({ id, canRevoke }: { id: string; canRevoke: boolean }) {
  const [typed, setTyped] = useState('');
  const [player, setPlayer] = useState('');
  return (
    <>
      <form className="filters" onSubmit={(e) => { e.preventDefault(); setPlayer(typed.trim()); }}>
        <div className="filter">
          <label htmlFor="agents-of">Agents of player</label>
          <input id="agents-of" value={typed} placeholder="Exact player id" autoComplete="off" spellCheck={false} onChange={(e) => setTyped(e.target.value)} />
        </div>
        <button className="quiet"><Icon name="search" />Find</button>
      </form>
      {player && <PlayerGroup key={'group ' + player} id={id} player={player} />}
      <AgentTable key={player} id={id} player={player} canRevoke={canRevoke} />
    </>
  );
}

/** The group of a player, who said so, and what it means. A game without groups shows nothing. */
function PlayerGroup({ id, player }: { id: string; player: string }) {
  const { data, error } = useLoad(async () => {
    const { manifest } = await api<Live>('GET', `/games/${id}/read/tools`);
    if (!manifest.groups?.length) return null;
    try {
      return { manifest, in: await api<{ group?: string; until?: string }>('GET', `/games/${id}/read/group?${new URLSearchParams({ player })}`) };
    } catch (e) {
      if (e instanceof ApiError && e.code === 'not_available') return null; // an earlier version
      throw e;
    }
  });
  if (error) return <Problem text={`The group of this player cannot be shown. ${error}`} />;
  if (!data) return null;
  const group = data.in.group ?? '';
  const until = data.in.until && !data.in.until.startsWith('0001-') ? data.in.until : '';
  const known = data.manifest.groups!.includes(group);
  const other = known ? data.manifest.tools.filter((t) => t.caps_by_group || t.seasons?.some((s) => s.caps_by_group)) : [];
  return (
    <div className="card">
      <p><Icon name="players" /><span>{group ? <>{player} is in the group <strong>{group}</strong>{until ? ` until ${moment(until)}` : ', with no end'}.</> : <>{player} is in <strong>no group</strong> and has the usual limits.</>}</span></p>
      {group && !known && <p className="muted">The live tools do not name this group, so this player has the usual limits.</p>}
      {other.length > 0 && <ul className="by-group">{other.map((t) => <li key={t.name}><strong>{t.name}:</strong> {limits({ ...t, confirm: false }, { ...capsAt(t, group, new Date()), game_per_day_amount: 0, game_per_day_calls: 0 }).join(', ')}</li>)}</ul>}
      <p className="muted">The game’s server decides who is in a group. Nobody can change it here.</p>
    </div>
  );
}

function AgentTable({ id, player, canRevoke }: { id: string; player: string; canRevoke: boolean }) {
  const load = (cursor = '') => api<AgentPage>('GET', `/games/${id}/read/agents?${new URLSearchParams({ player, cursor })}`);
  const { data, error, reload } = useLoad(() => load());
  const [older, setOlder] = useState<AgentPage[]>([]);
  const [moreError, setMoreError] = useState('');
  const [revoke, setRevoke] = useState<Agent>();
  const pages = data ? [data, ...older] : [];
  const agents = pages.flatMap((p) => p.grants);
  const next = pages.at(-1)?.next_cursor;
  const more = () => load(next).then((p) => { setOlder([...older, p]); setMoreError(''); }, (e: Error) => setMoreError(e.message));
  return (
    <>
      <Problem text={error} />
      {data && agents.length === 0 && <Empty icon="link">{player ? 'This player has no linked agent.' : 'No player has linked an agent.'}</Empty>}
      {agents.length > 0 && (
        <Table label="Linked agents" head={['Player', 'Agent', 'May', 'Linked', ...(canRevoke ? ['Change'] : [])]} wide={['Linked']}>
          {agents.map((a) => (
            <tr key={a.id}>
              <th scope="row"><a href={link(id, 'activity', { player: a.player })}>{a.player}</a></th>
              <td>{a.client_name || 'Unknown agent'}</td>
              <td>{a.scope === 'coach' ? <Badge>Look only</Badge> : a.scope === 'operator' ? <Badge tone="info">Look and act</Badge> : a.scope}</td>
              <td className="nowrap wide">{when(a.created_at)}</td>
              {canRevoke && <td><button className="danger quiet" aria-label={`Cut off ${a.client_name} of ${a.player}`} onClick={() => setRevoke(a)}>Cut off</button></td>}
            </tr>
          ))}
        </Table>
      )}
      <Problem text={moreError} />
      {next && <div className="actions"><button className="quiet" onClick={() => void more()}>Show more</button></div>}
      {revoke && (
        <Dialog title={`Cut off ${revoke.client_name || 'this agent'}?`} submit="Cut off" danger close={() => setRevoke(undefined)}
          run={async () => {
            await api('DELETE', `/games/${id}/agents/${encodeURIComponent(revoke.id)}?${new URLSearchParams({ player: revoke.player })}`);
            setRevoke(undefined);
            setOlder([]);
            await reload();
            notify('The agent is cut off.');
          }}>
          <p>The agent of {revoke.player} loses access with its next call. The player can link it again. To keep an agent out for good, stop the player’s tools.</p>
        </Dialog>
      )}
    </>
  );
}
