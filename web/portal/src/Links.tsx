import { useEffect, useRef, useState } from 'react';
import { api, type Access, type Game, type Role } from './api';
import { Badge, Dialog, Loading, Problem, Table, useLoad, when, whenIn } from './ui';

interface Invite { id: string; access: Access; by: string; expires: string; works: boolean }
interface Reset { staff: string; login: string; by: string; expires: string; works: boolean }
interface Open { invites: Invite[]; resets: Reset[]; hidden: number }
interface Row { key: string; path: string; what: string; name: string; access?: Access; by: string; expires: string; works: boolean }

/** What a person or a link may do, one line for each game. */
export function Gives({ access, games, roles }: { access: Access; games: Game[]; roles: Role[] }) {
  const name = (id: string) => (id === '*' ? 'All games' : games.find((g) => g.id === id)?.name ?? id);
  const all = Object.entries(access);
  if (!all.length) return <>No role</>;
  return <>{all.map(([g, r]) => <div key={g}>{name(g)}: {roles.find((o) => o.id === r)?.name ?? r}</div>)}</>;
}

/** The invites and reset links that still wait for somebody. seen changes when there may be a new one. */
export function Links({ games, roles, seen }: { games: Game[]; roles: Role[]; seen: number }) {
  const { data, error, reload } = useLoad(() => api<Open>('GET', '/invites'));
  const [remove, setRemove] = useState<Row>();
  const [done, setDone] = useState('');
  const title = useRef<HTMLHeadingElement>(null);
  const first = useRef(true);
  useEffect(() => {
    if (first.current) first.current = false;
    else void reload();
  }, [seen, reload]);
  useEffect(() => {
    if (done) title.current?.focus(); // the button that had the focus is gone
  }, [done]);
  const rows: Row[] = [
    ...(data?.invites ?? []).map((i) => ({ ...i, key: i.id, path: `/invites/${i.id}`, what: 'Invite', name: `invite made by ${i.by}, until ${whenIn(i.expires)}` })),
    ...(data?.resets ?? []).map((r) => ({ ...r, key: r.staff, path: `/staff/${r.staff}/reset`, what: `Reset for ${r.login}`, name: `reset link for ${r.login}` })),
  ].sort((a, b) => a.expires.localeCompare(b.expires));
  return (
    <section>
      <header className="title">
        <h2 ref={title} tabIndex={-1}>Open links</h2>
      </header>
      <Problem text={error} />
      <p role="status">{done}</p>
      {!data && !error && <Loading rows={1} />}
      {data && !rows.length && <p className="muted">No invite or reset link is waiting to be used.</p>}
      {rows.length > 0 && (
        <Table label="Open links" head={['Link', 'Gives', 'Works until', 'Change']} wide={['Gives']}>
          {rows.map((r) => (
            <tr key={r.key}>
              <th scope="row">
                {r.what}{!r.works && <> <Badge tone="bad">Does not work</Badge></>}
                <div><small>Made by {r.by}</small></div>
                {!r.works && <div><small>Whoever made it may not give this any more.</small></div>}
              </th>
              <td className="wide">{r.access ? <Gives access={r.access} games={games} roles={roles} /> : 'A new password and app'}</td>
              <td>{when(r.expires)}</td>
              <td><button className="quiet" aria-label={`Remove the ${r.name}`} onClick={() => { setDone(''); setRemove(r); }}>Remove</button></td>
            </tr>
          ))}
        </Table>
      )}
      {!!data?.hidden && <p className="muted">{data.hidden === 1 ? '1 more link gives' : `${data.hidden} more links give`} more than you are allowed to do, so you cannot see or remove {data.hidden === 1 ? 'it' : 'them'}.</p>}
      {remove && (
        <Dialog title="Remove this link?" submit="Remove link" danger close={() => setRemove(undefined)}
          run={async () => {
            await api('DELETE', remove.path);
            await reload();
            setRemove(undefined);
            setDone('The link is removed.');
          }}>
          <p>{remove.access ? `The invite made by ${remove.by} stops working at once.` : `The reset link stops working at once. ${remove.what.slice('Reset for '.length)} keeps the password and app they have.`}</p>
          {remove.access && <Gives access={remove.access} games={games} roles={roles} />}
        </Dialog>
      )}
    </section>
  );
}
