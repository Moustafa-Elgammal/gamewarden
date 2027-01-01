import { useState } from 'react';
import { api, type Switch } from './api';
import { Icon } from './icons';
import { Dialog, Field, notify, Problem } from './ui';

export const describe = (s: Switch) =>
  s.tool && s.player ? `${s.tool} is stopped for ${s.player}`
    : s.tool ? `${s.tool} is stopped for everybody`
      : s.player ? `All tools are stopped for ${s.player}` : 'All tools are stopped for everybody';

/** Stops one tool, one player, or everything. Without a player, the form can name one. */
export function StopDialog({ id, tool = '', player = '', close, done }: { id: string; tool?: string; player?: string; close: () => void; done: () => void }) {
  const [who, setWho] = useState(player);
  const [reason, setReason] = useState('');
  return (
    <Dialog title={player ? `Stop tools for ${player}?` : tool ? `Stop ${tool}?` : 'Stop every tool?'} submit="Stop now" danger close={close}
      run={async () => { await api('PUT', `/games/${id}/switches`, { tool, player: who.trim(), reason, stop: true }); done(); notify('Stopped. Agents are refused from the next call on.'); }}>
      <p>{tool ? 'Agents cannot use this tool' : 'Agents cannot use any tool, not even to look,'} until somebody starts it again. This works at once.</p>
      {!player && <Field label="Only for one player" value={who} set={setWho} hint="Exact player id. Leave empty to stop it for everybody." />}
      <Field label="Reason" value={reason} set={setReason} hint="Optional. Kept in the staff log." />
    </Dialog>
  );
}

export function StartButton({ id, what, done }: { id: string; what: Switch; done: () => Promise<void> }) {
  const [error, setError] = useState('');
  const start = () => api('PUT', `/games/${id}/switches`, { tool: what.tool ?? '', player: what.player ?? '', stop: false }).then(() => { notify('Agents can use it from the next call on.'); return done(); }, (e: Error) => setError(e.message));
  const name = [what.tool || 'every tool', what.player && `for ${what.player}`].filter(Boolean).join(' ');
  return <><button className="quiet" aria-label={`Start again: ${name}`} onClick={() => void start()}><Icon name="play" />Start again</button><Problem text={error} /></>;
}
