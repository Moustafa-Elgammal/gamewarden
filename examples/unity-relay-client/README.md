# gamewarden relay client for Unity (C#)

A small reference client for the [gamewarden](../../README.md) relay. Use it when your game's
logic runs in the client (a Unity game, for example) and has no backend endpoint the gateway can
call. The game opens an outbound WebSocket to the gateway, and the gateway sends it the tool calls
an AI agent makes for the player. The game runs them and answers.

**Status.** Plain C# with Newtonsoft.Json and no engine references, written against relay protocol 1.1
([docs/PROTOCOL.md](../../docs/PROTOCOL.md), "Relay"). It is tested with .NET 8 against an
in-process fake gateway and against the real gateway (see below), and the Basic sample runs in
Unity against the real gateway on macOS (Unity 6.3): in the editor in play mode, installed from
the git URL into a fresh project, and in standalone macOS players built with Mono and with IL2CPP
(default stripping, no `link.xml` needed). Mobile, Windows and WebGL players have not been tried.

## What it does

- Connects with a ticket and reads the gateway's hello (limits, call timeout, ping interval).
- Answers each `call` through your `IRelayHandler`, with the call's deadline as a cancellation
  token, and ignores a call id it has already seen.
- Refuses calls over the gateway's in-flight limit with `client_busy` and a retry hint.
- Reconnects with exponential backoff and full jitter, asking for a fresh ticket every time, and
  waits the longest time after code 4000 (another client of the same player took over).
- Leaves with a `bye` frame on `StopAsync`.
- Never logs tickets or call arguments, and never sends an exception message to the agent.

## Layout

| Path | What |
|---|---|
| `Runtime/` | the library (`GameWarden.Relay` asmdef): `RelayClient`, `IRelayHandler`, `CallRequest`, `CallResult`, `Backoff`, `CallDeduper`, `RelayJson` |
| `Samples~/Basic/` | a Unity `MonoBehaviour` that fetches a ticket and answers two tools on the main thread |
| `ConsoleGame~/` | a console game (two tools, in-memory state) |
| `Tests~/` | 16 tests against an in-process fake gateway, Newtonsoft.Json only |
| `E2E~/run.sh` | the console game against the real gateway in Docker |
| `E2E~/unity/` | the Basic sample in the Unity editor (`run.sh`) and in macOS players (`player.sh`) against the real gateway |
| `package.json` | Unity package manifest (`com.gamewarden.relay-client`) |

Folders ending in `~` are skipped by Unity, so a project that installs the package imports only
`Runtime/` and the sample you choose. Every file Unity imports has a `.meta` next to it: a package
installed from git is read only, and Unity ignores files without one.

## Use it in Unity

1. In the Package Manager, choose "Install package from git URL" and enter
   `https://github.com/Moustafa-Elgammal/gamewarden.git?path=examples/unity-relay-client` (add
   `#v0.2.0` or another tag to pin a version). Or use "Install package from disk" on a checkout, or
   copy `Runtime/` into `Assets/`. To try the sample, select the package and import "Basic".
2. The client uses Newtonsoft.Json, which Unity ships as `com.unity.nuget.newtonsoft-json`.
   `package.json` declares it, so the Package Manager installs it with the client. If you copy
   `Runtime/` instead, add that package yourself. Arguments arrive as a `JObject` in `call.Args`:
   read them with `(int?)call.Args["count"]` or `call.Args.ToObject<MyArgs>()`.
3. `ClientWebSocket` works in the Unity editor and on desktop and mobile players. It does not work
   in WebGL builds: they need the browser's WebSocket, which needs a small adapter, and the gateway
   must allow your page's origin (`WithOriginPatterns`).
4. Get a ticket from **your own game backend** before every connect. The backend calls
   `POST /v1/studio/relay/tickets`, signed with the studio key, and returns the ticket to the
   game. The game never holds the studio key.
5. Handlers run on a thread pool thread. Hand the work to the main thread and await it, as
   `Samples~/Basic/RelayBehaviour.cs` does.
6. IL2CPP can strip reflection that `CallResult.Success(object)` uses. If a build fails to
   serialize, pass raw JSON: `CallResult.Success("{\"wood\":3}")`.

```csharp
var client = new RelayClient(new RelayOptions
{
    Url = new Uri("wss://game.example/v1/relay/connect"),
    GetTicket = ct => MyBackend.FetchRelayTicketAsync(ct),
}, new DelegateHandler(async (call, ct) =>
{
    if (call.Tool == "build_farm") return CallResult.Success(new { built = 1 });
    return CallResult.Fail("unknown_tool", "this game has no tool " + call.Tool);
}));
_ = client.RunAsync(cancellationToken);
// ...
await client.StopAsync("app quit");
```

## Rules for handlers

- Answer before `call.DeadlineMs`. The token is cancelled at the deadline: stop work you have
  not started. After the deadline the gateway has told the agent the outcome is unknown and drops
  your late result.
- Return failures as `CallResult.Fail("a_stable_code", "what the agent should do about it")`.
  The agent reads the code and message. Put `retryAfterMs` on failures that are temporary.
- The gateway never resends a call, so `idem` is only for your own bookkeeping. If a call was in
  flight when the socket dropped, its outcome is unknown to the agent: keep your game state
  consistent either way.
- Validate arguments again. The gateway checks them against the manifest, but the game owns its
  rules (the sample checks that a farm is affordable).

## Run the tests

```bash
docker compose run --rm unity-client-test        # from the gamewarden repository root
```

Expect `ALL 16 TESTS PASSED`. The tests check the client against protocol 1.1 as the docs describe
it: hello, calls, results, dedupe, deadlines, busy, reconnect with a fresh ticket, backoff, bye.

## Try it against the real gateway

```bash
bash 'examples/unity-relay-client/E2E~/run.sh'
```

It starts the gateway with the relay on (OAuth mode, as production would), publishes the console
game, mints a relay ticket for a player, connects, then links an agent and calls the game's tools
over MCP. It checks a success, a refusal that comes from the game, a clean `bye` (counted in
`relay_socket_closes_total{reason="bye"}`) and `client_offline` afterwards.

## Run the Basic sample in Unity

With a licensed Unity editor on the machine (macOS paths are found on their own; set `UNITY`
elsewhere):

```bash
bash 'examples/unity-relay-client/E2E~/unity/run.sh'                  # this checkout
PACKAGE_REF=main bash 'examples/unity-relay-client/E2E~/unity/run.sh'  # from the git URL
```

It creates a fresh project, installs the package, imports the Basic sample and runs a play mode
test (`E2E~/unity/RelayPlayModeTests.cs`) that adds `RelayBehaviour` to a scene. The script plays
the game's backend, serving a fresh relay ticket on every request to the sample's `ticketUrl`, and
then the agent: `get_wood`, `chop_tree` with a count of 3, a refused count of 0, and `get_wood`
again. The test checks that the wood changed on the main thread, destroys the object, and the
script checks the `bye` and `client_offline`. It fails if Unity skipped a package file for want
of a `.meta`. CI cannot run it, because it needs a Unity license.

The same sample in a standalone macOS player, built with either scripting backend (needs Mac
Build Support, and its IL2CPP variation for `il2cpp`):

```bash
bash 'examples/unity-relay-client/E2E~/unity/player.sh' mono
bash 'examples/unity-relay-client/E2E~/unity/player.sh' il2cpp
```

It builds a one-scene project in which `E2E~/unity/player/PlayerBootstrap.cs` adds the unchanged
`RelayBehaviour`, runs the player against the gateway with the same agent calls, and checks that the
player saw the wood change, said bye and quit cleanly.

To point the console game at your own gateway:

```bash
RELAY_URL=ws://host.docker.internal:8080/v1/relay/connect RELAY_TICKET=<ticket> \
  docker compose run --rm unity-client-sample
```

Tickets last 60 seconds, so mint one right before you start the game.
