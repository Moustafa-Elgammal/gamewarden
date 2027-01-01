# Tutorials and guides

Every tutorial runs against an example game on your own computer, and needs Docker and nothing else, unless
it says so. CI runs their commands, so a step that stops working fails the build. The exceptions are the three
Kubernetes tutorials, 9, 11 and 18, which need a cluster and are run by hand.

New here? Do tutorial 1, then go on with the part that is your job.

## Build your integration

For whoever works on the game's backend. Follow them in order.

| Tutorial | Time | You will |
|---|---|---|
| [1. Play the example game with an agent](../tutorials/01-play-the-example-game.md) | 15&nbsp;min | run the demo, connect an agent, watch caps and the audit |
| [2. Describe your game's actions](../tutorials/02-describe-your-actions.md) | 20&nbsp;min | write a manifest from scratch and validate it |
| [3. Make your backend accept signed calls](../tutorials/03-accept-signed-calls.md) | 20&nbsp;min | verify signatures in Go, Python, TypeScript or C# |
| [4. Link a player](../tutorials/04-link-a-player.md) | 15&nbsp;min | mint a link ticket, choose coach or operator, list and revoke grants |
| [5. Ask the player before big actions](../tutorials/05-ask-before-big-actions.md) | 15&nbsp;min | mark a tool `confirm` and build the approve and deny path |
| [6. Go live](../tutorials/06-go-live.md) | 20&nbsp;min | use Postgres and Redis, the admin key, upload, roll back, rotate keys |
| [7. Test your integration](../tutorials/07-test-your-integration.md) | 15&nbsp;min | run the conformance suite against your setup |

## Run and connect

Pick the ones that match your setup.

| Tutorial | Time | You will |
|---|---|---|
| [8. Sign in with your identity provider](../tutorials/08-sign-in-with-your-identity-provider.md) | 20&nbsp;min | let players sign in at consent with your OIDC login instead of a code |
| [9. Run it on Kubernetes](../tutorials/09-run-it-on-kubernetes.md) | 25&nbsp;min | on a kind cluster: install the Helm chart, play through two replicas, upload a manifest, kill a pod |
| [10. Connect a Unity game through the relay](../tutorials/10-connect-a-unity-game-through-the-relay.md) | 25&nbsp;min | let an agent play a game whose rules run in the client: tickets, a WebSocket, takeover, offline |
| [11. Run it on Docker Desktop](../tutorials/11-run-it-on-docker-desktop-kubernetes.md) | 25&nbsp;min | the same as tutorial 9 on Docker Desktop's built in Kubernetes, with no image loading |
| [12. Connect Claude Desktop to a game (for players)](../tutorials/12-connect-claude-desktop-as-a-player.md) | 10&nbsp;min | for players: add a game's gateway as a connector in Claude, link it with a code, choose coach or operator, revoke it. Studios can copy it into their help pages |

## Studio portal

For the people who run the live game: everything here happens in the browser. Do 13 first, the others in any
order.

| Tutorial | Time | You will |
|---|---|---|
| [13. Run the studio portal](../tutorials/13-run-the-studio-portal.md) | 20&nbsp;min | sign in, add a game, invite a team lead, stop a tool, change a limit and roll it back. Start here |
| [14. Handle an incident](../tutorials/14-handle-an-incident-in-the-portal.md) | 15&nbsp;min | find out who is involved, stop only what has to stop, see what agents see, and start it again |
| [15. Change tools](../tutorials/15-change-tools-in-the-portal.md) | 20&nbsp;min | draft, compare, publish and roll back, upload a file, and require a second person |
| [16. Give staff the right access](../tutorials/16-give-staff-the-right-access.md) | 15&nbsp;min | make a role, invite, reset, block, and read the staff log |
| [17. Connect the portal to your studio](../tutorials/17-connect-the-portal-to-your-studio.md) | 20&nbsp;min | let staff sign in with their studio account, and give the portal a key that you can replace |
| [18. Run the portal on Kubernetes](../tutorials/18-run-the-studio-portal-on-kubernetes.md) | 30&nbsp;min | install the portal with its Helm chart next to a gateway, open it over https, and see who can reach it |

## Game economy

For whoever owns the limits and the balance of the game. The first two use the studio of tutorial 13.

| Tutorial | Time | You will |
|---|---|---|
| [19. See and limit what agents do to your economy](../tutorials/19-see-and-limit-the-economy.md) | 20&nbsp;min | set a limit for all players together, run into it, and read the daily totals. Needs a version after v0.7.0 |
| [20. Limits for groups of players and for a season](../tutorials/20-limits-for-groups-and-seasons.md) | 20&nbsp;min | start everybody with a strict limit, give established players and subscribers more, run an event, and see which limit counts. Needs a version after v0.7.0 |
| [21. Compare players with and without an agent](../tutorials/21-compare-players-with-and-without-an-agent.md) | 15&nbsp;min | join your own numbers with who used an agent, on your computer, and read the result with care. Needs a version after v0.7.0 |

## How-to guides

- [Add your manifest to the gateway](add-your-manifest.md): run the gateway on your own manifest locally, then change it in production without a restart.
- [Test over HTTPS on a local domain](local-https.md): reach the compose stack at `https://gamewarden.test`, copy and trust the certificate, and use it from containers.
- [Go-live checklist](go-live-checklist.md): every production setting on one page, and a check for your Helm values.
- [Your first pilot](first-pilot.md): check the running setup with one command, start read only, and know when to go on.
- [Best practices](best-practices.md): design tools for an agent, tiers, caps, confirmation, keys, operations.
- [Cookbook](cookbook.md): manifests and recipes you can paste.
- [Troubleshooting](troubleshooting.md): every result code, with cause, check and fix.
- [FAQ](faq.md): short answers.

## Before you start

You need Docker with Compose v2 and nothing else. Every command runs in containers. The concepts
behind the guides are in [how a call flows](../concepts/pipeline.md),
[tiers and policy](../concepts/tiers-and-policy.md) and
[players, grants and confirmations](../concepts/players-grants-confirmations.md).

## Versions

Each tutorial states the version it was verified against. See the
[changelog](../../CHANGELOG.md) for changes since.
