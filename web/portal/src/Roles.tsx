import { useState } from 'react';
import { api, type Permission, type Role } from './api';
import { Icon } from './icons';
import { Badge, Check, Dialog, Field, notify, Table } from './ui';

const names: [Permission, string][] = [
  ['game.view', 'See the game'],
  ['tool.stop', 'Stop and start tools'],
  ['tool.draft', 'Draft tool changes'],
  ['tool.publish', 'Publish and roll back'],
  ['agent.revoke', 'Cut off agents'],
  ['games.manage', 'Manage games'],
  ['staff.manage', 'Manage staff and roles'],
  ['log.view', 'See the staff log'],
];
const portalWide = new Set<Permission>(['games.manage', 'staff.manage', 'log.view']);

function Edit({ role, close, saved }: { role?: Role; close: () => void; saved: () => void }) {
  const [name, setName] = useState(role?.name ?? '');
  const [has, setHas] = useState(new Set<Permission>(role?.permissions ?? ['game.view']));
  const flip = (p: Permission, on: boolean) => {
    const next = new Set(has);
    if (on) next.add(p);
    else next.delete(p);
    setHas(next);
  };
  const box = ([p, label]: [Permission, string]) => <Check key={p} label={label} value={has.has(p)} set={(on) => flip(p, on)} />;
  return (
    <Dialog title={role ? role.name : 'New role'} submit={role ? 'Save' : 'Create role'} close={close}
      run={async () => {
        await api(role ? 'PUT' : 'POST', role ? `/roles/${role.id}` : '/roles', { name, permissions: [...has] });
        saved();
        notify('The role is saved.');
      }}>
      <Field label="Name" value={name} set={setName} required />
      <fieldset>
        <legend>In a game</legend>
        <p className="muted">Every role can see its games.</p>
        {names.filter(([p]) => p !== 'game.view' && !portalWide.has(p)).map(box)}
      </fieldset>
      <fieldset>
        <legend>In the whole portal</legend>
        <p className="muted">These count only when the role is given for all games.</p>
        {names.filter(([p]) => portalWide.has(p)).map(box)}
      </fieldset>
      {role && <p className="muted">A change applies at once to everybody who has this role.</p>}
    </Dialog>
  );
}

export function Roles({ roles, reload }: { roles: Role[]; reload: () => void }) {
  const [edit, setEdit] = useState<Role | 'new'>();
  const [remove, setRemove] = useState<Role>();
  const done = () => { setEdit(undefined); setRemove(undefined); reload(); };
  return (
    <section>
      <header className="title">
        <h2>Roles</h2>
        <button className="quiet" onClick={() => setEdit('new')}><Icon name="plus" />New role</button>
      </header>
      <Table label="Roles" head={['Role', 'Allows', 'Change']} wide={['Allows']}>
        {roles.map((r) => (
          <tr key={r.id}>
            <th scope="row">{r.name}</th>
            <td className="wide">{names.filter(([p]) => r.permissions.includes(p)).map(([, n]) => n).join(', ')}</td>
            <td>{r.ready_made ? <Badge>Ready-made</Badge> : (
              <div className="row">
                <button className="quiet" aria-label={`Edit role ${r.name}`} onClick={() => setEdit(r)}>Edit</button>
                <button className="quiet" aria-label={`Delete role ${r.name}`} onClick={() => setRemove(r)}>Delete</button>
              </div>
            )}</td>
          </tr>
        ))}
      </Table>
      {edit && <Edit role={edit === 'new' ? undefined : edit} close={() => setEdit(undefined)} saved={done} />}
      {remove && (
        <Dialog title={`Delete ${remove.name}?`} submit="Delete" danger close={() => setRemove(undefined)}
          run={async () => { await api('DELETE', `/roles/${remove.id}`); done(); }}>
          <p>Only a role that nobody has can be deleted.</p>
        </Dialog>
      )}
    </section>
  );
}
