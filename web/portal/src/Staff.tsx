import { useState } from 'react';
import { api, roles, type Access, type Game, type Staff as Person } from './api';
import { Dialog, Problem, useLoad } from './ui';

function AccessEditor({ access, set, games }: { access: Access; set: (a: Access) => void; games: Game[] }) {
  const change = (key: string, role: string) => {
    const next = { ...access };
    if (role) next[key] = role;
    else delete next[key];
    set(next);
  };
  return (
    <fieldset>
      <legend>Role</legend>
      {[{ id: '*', name: 'All games' }, ...games].map((g) => (
        <label key={g.id} className="role">
          <span>{g.name}</span>
          <select value={access[g.id] ?? ''} onChange={(e) => change(g.id, e.target.value)}>
            <option value="">No role</option>
            {Object.entries(roles).map(([id, name]) => <option key={id} value={id}>{name}</option>)}
          </select>
        </label>
      ))}
      <small>A role for all games also covers games added later. Only an admin of all games can manage staff and games.</small>
    </fieldset>
  );
}

function Invite({ games, close }: { games: Game[]; close: () => void }) {
  const [access, setAccess] = useState<Access>({});
  const [link, setLink] = useState('');
  const [copied, setCopied] = useState(false);
  const run = async () => {
    if (link) return close();
    setLink((await api<{ link: string }>('POST', '/invites', { access })).link);
  };
  return (
    <Dialog title="Invite a person" submit={link ? 'Done' : 'Create link'} close={close} run={run}>
      {link ? (
        <>
          <p>Send this link to one person. It works once, for 72 hours, and is not shown again.</p>
          <div className="copy">
            <input readOnly value={link} aria-label="Invite link" onFocus={(e) => e.target.select()} />
            <button type="button" className="quiet" onClick={() => void navigator.clipboard.writeText(link).then(() => setCopied(true))}>Copy</button>
          </div>
          <p role="status">{copied ? 'Copied.' : ''}</p>
        </>
      ) : <AccessEditor access={access} set={setAccess} games={games} />}
    </Dialog>
  );
}

function Edit({ person, games, close, saved }: { person: Person; games: Game[]; close: () => void; saved: () => void }) {
  const [access, setAccess] = useState(person.access);
  const [disabled, setDisabled] = useState(person.disabled);
  return (
    <Dialog title={person.login} submit="Save" close={close}
      run={async () => { await api('PUT', `/staff/${person.id}`, { access, disabled }); saved(); }}>
      <AccessEditor access={access} set={setAccess} games={games} />
      <label className="check"><input type="checkbox" checked={disabled} onChange={(e) => setDisabled(e.target.checked)} /> Block this person. They are signed out at once.</label>
    </Dialog>
  );
}

export function Staff() {
  const { data, error, reload } = useLoad(async () => {
    const [s, g] = await Promise.all([api<{ staff: Person[] }>('GET', '/staff'), api<{ games: Game[] }>('GET', '/games')]);
    return { staff: s.staff, games: g.games };
  });
  const [edit, setEdit] = useState<Person>();
  const [invite, setInvite] = useState(false);
  const name = (id: string) => (id === '*' ? 'All games' : data?.games.find((g) => g.id === id)?.name ?? id);
  return (
    <>
      <header className="title">
        <h1>Staff</h1>
        <button disabled={!data} onClick={() => setInvite(true)}>Invite</button>
      </header>
      <Problem text={error} />
      {data && (
        <div className="scroll" tabIndex={0} role="region" aria-label="Staff list">
          <table>
            <thead><tr><th scope="col">Person</th><th scope="col">Access</th><th scope="col" className="wide">Joined</th><th scope="col">Change</th></tr></thead>
            <tbody>
              {data.staff.map((p) => (
                <tr key={p.id}>
                  <th scope="row">{p.login}{p.disabled && <span className="tag">Blocked</span>}</th>
                  <td>{Object.entries(p.access).map(([g, r]) => <div key={g}>{name(g)}: {roles[r] ?? r}</div>)}{Object.keys(p.access).length === 0 && 'No role'}</td>
                  <td className="wide">{new Date(p.created_at).toLocaleDateString()}</td>
                  <td><button className="quiet" aria-label={`Edit ${p.login}`} onClick={() => setEdit(p)}>Edit</button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      {invite && data && <Invite games={data.games} close={() => setInvite(false)} />}
      {edit && data && <Edit person={edit} games={data.games} close={() => setEdit(undefined)} saved={() => { setEdit(undefined); void reload(); }} />}
    </>
  );
}
