import { useState } from 'react';
import { api, type Access, type Game, type Role, type Staff as Person } from './api';
import { Gives, Links } from './Links';
import { Roles } from './Roles';
import { Icon } from './icons';
import { Badge, Dialog, Loading, notify, Problem, shortId, useLoad } from './ui';

function AccessEditor({ access, set, games, roles }: { access: Access; set: (a: Access) => void; games: Game[]; roles: Role[] }) {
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
            {roles.map((r) => <option key={r.id} value={r.id}>{r.name}</option>)}
          </select>
        </label>
      ))}
      <small>A role for all games also covers games added later. Managing staff and games needs a role for all games.</small>
    </fieldset>
  );
}

function Link({ label, value }: { label: string; value: string }) {
  const [copied, setCopied] = useState(false);
  return (
    <>
      <div className="copy">
        <input readOnly value={value} aria-label={label} onFocus={(e) => e.target.select()} />
        <button type="button" className="quiet" onClick={() => void navigator.clipboard.writeText(value).then(() => setCopied(true))}>Copy</button>
      </div>
      <p role="status">{copied ? 'Copied.' : ''}</p>
    </>
  );
}

function Invite({ games, roles, close }: { games: Game[]; roles: Role[]; close: () => void }) {
  const [access, setAccess] = useState<Access>({});
  const [link, setLink] = useState('');
  const run = async () => {
    if (link) return close();
    setLink((await api<{ link: string }>('POST', '/invites', { access })).link);
  };
  return (
    <Dialog title="Invite a person" submit={link ? 'Done' : 'Create link'} close={close} run={run}>
      {link ? (
        <>
          <p>Send this link to one person. It works once, for 72 hours, and is not shown again.</p>
          <Link label="Invite link" value={link} />
        </>
      ) : <AccessEditor access={access} set={setAccess} games={games} roles={roles} />}
    </Dialog>
  );
}

function Edit({ person, games, roles, close, saved, reset }: { person: Person; games: Game[]; roles: Role[]; close: () => void; saved: () => void; reset: () => void }) {
  const [access, setAccess] = useState(person.access);
  const [disabled, setDisabled] = useState(person.disabled);
  return (
    <Dialog title={person.login} submit="Save" close={close}
      run={async () => { await api('PUT', `/staff/${person.id}`, { access, disabled }); saved(); notify('Saved.'); }}>
      <AccessEditor access={access} set={setAccess} games={games} roles={roles} />
      <label className="check"><input type="checkbox" checked={disabled} onChange={(e) => setDisabled(e.target.checked)} /> Block this person. They are signed out at once.</label>
      {person.local && !person.disabled && <p><button type="button" className="quiet" onClick={reset}>Reset password and app</button></p>}
    </Dialog>
  );
}

function Reset({ person, close }: { person: Person; close: () => void }) {
  const [link, setLink] = useState('');
  const run = async () => {
    if (link) return close();
    setLink((await api<{ link: string }>('POST', `/staff/${person.id}/reset`)).link);
  };
  return (
    <Dialog title={`Reset ${person.login}`} submit={link ? 'Done' : 'Create link'} close={close} run={run}>
      {link ? (
        <>
          <p>Send this link to {person.login} only. It works once, for 24 hours, and is not shown again.</p>
          <Link label="Reset link" value={link} />
        </>
      ) : <p>For somebody who lost their password or phone. Make sure it is really them who asks. With the link they set a new password and connect an app again. The old ones work until then.</p>}
    </Dialog>
  );
}

export function Staff() {
  const { data, error, reload } = useLoad(async () => {
    const [s, g, r] = await Promise.all([api<{ staff: Person[] }>('GET', '/staff'), api<{ games: Game[] }>('GET', '/games'), api<{ roles: Role[] }>('GET', '/roles')]);
    return { staff: s.staff, games: g.games, roles: r.roles };
  });
  const [edit, setEdit] = useState<Person>();
  const [invite, setInvite] = useState(false);
  const [reset, setReset] = useState<Person>();
  const [seen, setSeen] = useState(0); // grows when a link may have been made or ended
  return (
    <>
      <header className="title">
        <h1>Staff</h1>
        <button disabled={!data} onClick={() => setInvite(true)}><Icon name="plus" />Invite</button>
      </header>
      <Problem text={error} />
      {!data && !error && <Loading />}
      {data && (
        <section><div className="scroll" tabIndex={0} role="region" aria-label="Staff list">
          <table>
            <thead><tr><th scope="col">Person</th><th scope="col">Access</th><th scope="col" className="wide">Joined</th><th scope="col">Change</th></tr></thead>
            <tbody>
              {data.staff.map((p) => (
                <tr key={p.id}>
                  <th scope="row"><div className="person">
                    <span className="sign avatar wide" aria-hidden="true">{p.login.slice(0, 1).toUpperCase()}</span>
                    <div>{p.login}{p.disabled && <> <Badge tone="bad">Blocked</Badge></>} <small>{shortId(p.id)}</small>{p.local && <div><small>Signs in with a password</small></div>}</div>
                  </div></th>
                  <td><Gives access={p.access} games={data.games} roles={data.roles} /></td>
                  <td className="wide">{new Date(p.created_at).toLocaleDateString()}</td>
                  <td><button className="quiet" aria-label={`Edit ${p.login}`} onClick={() => setEdit(p)}>Edit</button></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div></section>
      )}
      {data && <Links games={data.games} roles={data.roles} seen={seen} />}
      {data && <Roles roles={data.roles} reload={() => void reload()} />}
      {invite && data && <Invite games={data.games} roles={data.roles} close={() => { setInvite(false); setSeen(seen + 1); }} />}
      {edit && data && <Edit person={edit} games={data.games} roles={data.roles} reset={() => { setReset(edit); setEdit(undefined); }} close={() => setEdit(undefined)} saved={() => { setEdit(undefined); setSeen(seen + 1); void reload(); }} />}
      {reset && <Reset person={reset} close={() => { setReset(undefined); setSeen(seen + 1); }} />}
    </>
  );
}
