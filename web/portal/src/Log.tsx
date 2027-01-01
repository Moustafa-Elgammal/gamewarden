import { useState } from 'react';
import { api, own, type Entry } from './api';
import { Badge, Loading, Problem, shortId, useLoad, when, type Tone } from './ui';

const actions: Record<string, string> = {
  'staff.reset_link': 'Made a reset link', 'staff.reset': 'Reset password and app', 'password.change': 'Changed the password',
  'role.create': 'Made a role', 'role.update': 'Changed a role', 'role.delete': 'Deleted a role',
  'secret.reseal': 'Replaced the portal’s secret', 'staff.invite_cancel': 'Removed an invite link', 'staff.reset_cancel': 'Removed a reset link',
  sign_in: 'Signed in', 'staff.setup': 'Set up the portal', 'staff.join': 'Joined', 'staff.invite': 'Invited a person',
  'staff.update': 'Changed a person', 'game.create': 'Added a game', 'game.update': 'Changed a game', 'game.delete': 'Removed a game',
  'tool.stop': 'Stopped', 'tool.start': 'Started again', 'draft.create': 'Made a draft', 'draft.update': 'Edited a draft', 'draft.discard': 'Discarded a draft',
  'tools.publish': 'Published tools', 'tools.rollback': 'Rolled back', 'agent.revoke': 'Cut off an agent', 'activity.export': 'Exported activity',
};
const tones: Record<string, Tone> = { 'tool.stop': 'bad', 'tool.start': 'ok', 'tools.publish': 'info', 'tools.rollback': 'info', 'agent.revoke': 'bad' };
const pageSize = 100;

export function Log() {
  const { data, error } = useLoad(() => api<{ entries: Entry[] }>('GET', '/log'));
  const [older, setOlder] = useState<Entry[]>([]);
  const [end, setEnd] = useState(false);
  const [moreError, setMoreError] = useState('');
  const all = [...(data?.entries ?? []), ...older];
  const more = async () => {
    try {
      const { entries } = await api<{ entries: Entry[] }>('GET', `/log?before=${all.at(-1)?.id}`);
      setOlder([...older, ...entries]);
      setEnd(entries.length < pageSize);
      setMoreError('');
    } catch (e) {
      setMoreError((e as Error).message);
    }
  };
  return (
    <>
      <header className="title"><h1>Staff log</h1></header>
      <Problem text={error} />
      {!data && !error && <Loading rows={6} />}
      {data && (
        <div className="scroll" tabIndex={0} role="region" aria-label="Staff actions">
          <table>
            <thead><tr><th scope="col">Time</th><th scope="col">Person</th><th scope="col">Action</th><th scope="col">Game</th><th scope="col">Details</th></tr></thead>
            <tbody>
              {all.map((e) => (
                <tr key={e.id}><td className="time">{when(e.time, true)}</td><td>{e.login} <small>{shortId(e.staff_id)}</small></td><td>{own(tones, e.action) ? <Badge tone={own(tones, e.action)}>{own(actions, e.action)}</Badge> : own(actions, e.action) ?? e.action}</td><td>{e.game}</td><td className="detail">{e.detail}</td></tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
      <Problem text={moreError} />
      {data && data.entries.length === pageSize && !end && <button className="quiet" onClick={() => void more()}>Show older</button>}
    </>
  );
}
