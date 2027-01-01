import type { ReactNode } from 'react';
import { own, type Tool } from './api';
import { capsAt, nextSeason, seasonAt } from './caps';
import { Icon } from './icons';
import { limits, tiers } from './tool';
import { moment } from './time';
import { Badge, Fold } from './ui';

/**
 * What a tool is and what it may do, the same in every list of tools. With now, the tool is live: then the limits are
 * those of this moment, and a season says so.
 */
export function ToolInfo({ t, now, children }: { t: Tool; now?: Date; children: ReactNode }) {
  const season = now && seasonAt(t, now);
  const next = now && nextSeason(t, now);
  const groups = Object.keys(t.caps_by_group ?? {}).sort();
  const seasons = t.seasons?.length ?? 0;
  return (
    <>
      {children}
      <small className="about">{t.description}</small>
      <div className="chips">
        <Badge tone={t.tier === 'medium' || t.tier === 'sensitive' ? 'warn' : 'plain'}>{own(tiers, t.tier) ?? t.tier}</Badge>
        {limits(t, now && capsAt(t, '', now)).map((l) => <Badge key={l}>{l}</Badge>)}
        {!now && groups.length > 0 && <Badge>{groups.length === 1 ? 'Other limits for 1 group' : `Other limits for ${groups.length} groups`}</Badge>}
        {!now && seasons > 0 && <Badge>{seasons === 1 ? '1 season' : `${seasons} seasons`}</Badge>}
      </div>
      {season && <p className="season on"><Icon name="clock" /><span><strong>Season {season.name} is on</strong> until {moment(season.to)}. These are its limits.</span></p>}
      {next && <p className="season"><Icon name="clock" /><span>Next season: {next.name}, from {moment(next.from)} until {moment(next.to)}.</span></p>}
      {now && groups.length > 0 && (
        <Fold title="Limits by group" note={groups.join(', ')}>
          <ul className="by-group">{groups.map((g) => <li key={g}><strong>{g}:</strong> {limits({ ...t, confirm: false }, { ...capsAt(t, g, now), game_per_day_amount: 0, game_per_day_calls: 0 }).join(', ')}</li>)}</ul>
        </Fold>
      )}
    </>
  );
}
