import { useEffect, useState } from 'react';
import { api, type Game, type Status } from './api';
import { Icon } from './icons';
import { Badge, Check, Dialog, Empty, Field, link, Loading, notify, Problem, useLoad, type Tone } from './ui';

const states: Record<Status['state'], [Tone, string]> = {
  ok: ['ok', 'Connected'],
  unreachable: ['bad', 'Gateway does not answer. Check its address and network.'],
  key_refused: ['bad', 'Gateway refuses the admin key. Enter the current key.'],
  unexpected: ['bad', 'The address answers, but not like a gateway with manifest uploads on.'],
};

export function Connection({ id }: { id: string }) {
  const [status, setStatus] = useState<Status | string>();
  useEffect(() => {
    let live = true;
    api<Status>('GET', `/games/${id}/status`).then((s) => live && setStatus(s), (e: Error) => live && setStatus(e.message));
    return () => { live = false; };
  }, [id]);
  if (!status) return <p className="status">Checking the gateway…</p>;
  if (typeof status === 'string') return <Problem text={status} />;
  const [tone, text] = states[status.state];
  const v = status.manifest_version;
  if (tone === 'bad') return <p className="problem">{text}</p>;
  return <p className="status"><Badge tone={tone} icon="link">{text}</Badge>{v && <span>Tools version {v.id}, {v.tools} {v.tools === 1 ? 'tool' : 'tools'}</span>}</p>;
}

function GameForm({ game, close, saved }: { game?: Game; close: () => void; saved: () => void }) {
  const [id, setId] = useState(game?.id ?? '');
  const [name, setName] = useState(game?.name ?? '');
  const [url, setUrl] = useState(game?.url ?? '');
  const [keyId, setKeyId] = useState(game?.key_id ?? 'admin-1');
  const [key, setKey] = useState('');
  const [approval, setApproval] = useState(game?.approval ?? false);
  const moved = !!game && url !== game.url;
  const run = async () => {
    const body = { id, name, url, key_id: keyId, admin_key: key, approval };
    await (game ? api('PUT', `/games/${game.id}`, body) : api('POST', '/games', body));
    saved();
    notify(game ? 'Saved.' : 'The game is added.');
  };
  return (
    <Dialog title={game ? `Edit ${game.name}` : 'Add a game'} submit={game ? 'Save' : 'Add game'} close={close} run={run}>
      <Field label="Name" value={name} set={setName} required />
      <Field label="Id" value={id} set={setId} required disabled={!!game} hint="Lowercase letters, digits and dashes. It cannot be changed later." />
      <Field label="Gateway address" value={url} set={setUrl} required hint="For example https://gateway.example.com" />
      <Field label="Admin key id" value={keyId} set={setKeyId} required />
      <Field label="Admin key" type="password" value={key} set={setKey} required={!game || moved}
        hint={moved ? 'A new address needs the key again.' : game ? 'Leave empty to keep the current key.' : 'Stored encrypted. Nobody can read it back here.'} />
      <Check label="A second person must publish changes" value={approval} set={setApproval} />
      <small>Whoever edited a draft cannot publish it. Stopping a tool and rolling back never wait.</small>
    </Dialog>
  );
}

export function Games({ manage }: { manage: boolean }) {
  const { data, error, reload } = useLoad(() => api<{ games: Game[] }>('GET', '/games'));
  const [edit, setEdit] = useState<Game | 'new'>();
  const [remove, setRemove] = useState<Game>();
  const [round, setRound] = useState(0); // a new round checks the connections again
  const done = () => { setEdit(undefined); setRemove(undefined); setRound(round + 1); void reload(); };
  return (
    <>
      <header className="title">
        <h1>Games</h1>
        {manage && <button onClick={() => setEdit('new')}><Icon name="plus" />Add game</button>}
      </header>
      <Problem text={error} />
      {data?.games.length === 0 && <Empty icon="games">{manage ? 'No games yet. Add the first one with its gateway address and admin key.' : 'You have no games yet. Ask an admin for access.'}</Empty>}
      {!data && !error && <Loading rows={2} />}
      <ul className="cards">
        {data?.games.map((g) => (
          <li key={g.id}>
            <div className="game">
              <span className="sign" aria-hidden="true">{g.name.slice(0, 1).toUpperCase()}</span>
              <div><h2><a href={link(g.id)}>{g.name}</a></h2><p className="muted">{g.url ?? g.id}</p></div>
            </div>
            <Connection key={round} id={g.id} />
            {g.approval && <p className="status">A second person publishes changes</p>}
            {manage && (
              <div className="actions">
                <button className="quiet" onClick={() => setEdit(g)} aria-label={`Edit ${g.name}`}>Edit</button>
                <button className="quiet" onClick={() => setRemove(g)} aria-label={`Remove ${g.name}`}>Remove</button>
              </div>
            )}
          </li>
        ))}
      </ul>
      {edit && <GameForm game={edit === 'new' ? undefined : edit} close={() => setEdit(undefined)} saved={done} />}
      {remove && (
        <Dialog title={`Remove ${remove.name}?`} submit="Remove game" danger close={() => setRemove(undefined)}
          run={async () => { await api('DELETE', `/games/${remove.id}`); done(); }}>
          <p>The portal forgets its address and key, and staff lose their role for it. The game and its gateway keep running.</p>
        </Dialog>
      )}
    </>
  );
}
