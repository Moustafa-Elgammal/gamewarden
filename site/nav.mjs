// The sidebar. Tutorials and guides are listed by hand, grouped by what the reader wants to do, with
// short labels. sync-docs.mjs stops when a page under guides/ is missing here. The other sections list
// their pages by themselves, in the order of sync-docs.mjs.
const page = ([slug, label]) => ({ slug: `guides/${slug}`, label });

const build = [
  ['01-play-the-example-game', '1. Play the example game'],
  ['02-describe-your-actions', '2. Describe your actions'],
  ['03-accept-signed-calls', '3. Accept signed calls'],
  ['04-link-a-player', '4. Link a player'],
  ['05-ask-before-big-actions', '5. Ask before big actions'],
  ['06-go-live', '6. Go live'],
  ['07-test-your-integration', '7. Test your integration'],
];
const run = [
  ['08-sign-in-with-your-identity-provider', '8. Player sign-in with OIDC'],
  ['09-run-it-on-kubernetes', '9. Kubernetes'],
  ['10-connect-a-unity-game-through-the-relay', '10. Unity through the relay'],
  ['11-run-it-on-docker-desktop-kubernetes', '11. Docker Desktop'],
  ['12-connect-claude-desktop-as-a-player', '12. Claude Desktop, for players'],
];
const portal = [
  ['13-run-the-studio-portal', '13. Run the portal'],
  ['14-handle-an-incident-in-the-portal', '14. Handle an incident'],
  ['15-change-tools-in-the-portal', '15. Change tools'],
  ['16-give-staff-the-right-access', '16. Give staff access'],
  ['17-connect-the-portal-to-your-studio', '17. Connect it to your studio'],
  ['18-run-the-studio-portal-on-kubernetes', '18. Kubernetes'],
];
const economy = [
  ['19-see-and-limit-the-economy', '19. See and limit the economy'],
  ['20-limits-for-groups-and-seasons', '20. Groups and seasons'],
  ['21-compare-players-with-and-without-an-agent', '21. Compare players'],
];
const howTo = [
  ['add-your-manifest', 'Add your manifest'],
  ['cookbook', 'Cookbook'],
  ['best-practices', 'Best practices'],
  ['go-live-checklist', 'Go-live checklist'],
  ['first-pilot', 'Your first pilot'],
  ['local-https', 'Local HTTPS'],
  ['troubleshooting', 'Troubleshooting'],
  ['faq', 'FAQ'],
];
const all = [['start-here', 'All tutorials'], ...build, ...run, ...portal, ...economy, ...howTo];

export const guides = all.map(([slug]) => `guides/${slug}`);

const list = (label, directory, collapsed = false) => ({ label, collapsed, items: [{ autogenerate: { directory } }] });

export const sidebar = [
  list('Get started', 'get-started'),
  { label: 'Tutorials', items: [page(all[0]), { label: 'Build your integration', items: build.map(page) }, { label: 'Run and connect', collapsed: true, items: run.map(page) }] },
  { label: 'Studio portal', items: portal.map(page) },
  { label: 'Game economy', items: economy.map(page) },
  { label: 'How-to guides', items: howTo.map(page) },
  list('Concepts', 'concepts'),
  list('Reference', 'reference', true),
  list('Operate', 'operate', true),
  list('Project', 'project', true),
];
