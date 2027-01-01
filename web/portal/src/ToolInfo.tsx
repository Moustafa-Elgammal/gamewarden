import type { ReactNode } from 'react';
import { own, type Tool } from './api';
import { limits, tiers } from './tool';
import { Badge } from './ui';

/** What a tool is and what it may do, the same in every list of tools. */
export function ToolInfo({ t, children }: { t: Tool; children: ReactNode }) {
  return (
    <>
      {children}
      <small className="about">{t.description}</small>
      <div className="chips">
        <Badge tone={t.tier === 'medium' || t.tier === 'sensitive' ? 'warn' : 'plain'}>{own(tiers, t.tier) ?? t.tier}</Badge>
        {limits(t).map((l) => <Badge key={l}>{l}</Badge>)}
      </div>
    </>
  );
}
