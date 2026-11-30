// A Unity sample. It runs against the real gateway in the Unity 6.3 editor (E2E~/unity/run.sh
// in the package) and in Mono and IL2CPP macOS players (E2E~/unity/player.sh). Mobile, Windows
// and WebGL players have not been tried.
//
// What it shows:
//   * connect when the scene starts, leave with a bye when it ends;
//   * answer tools on the MAIN thread (the relay calls the handler on a thread pool thread,
//     and Unity objects may only be touched on the main thread);
//   * fetch a fresh ticket from your own backend before every connect.
using System;
using System.Collections.Concurrent;
using System.Net.Http;
using System.Threading;
using System.Threading.Tasks;
using GameWarden.Relay;
using Newtonsoft.Json.Linq;
using UnityEngine;

public class RelayBehaviour : MonoBehaviour
{
    [SerializeField] string relayUrl = "ws://127.0.0.1:8080/v1/relay/connect";
    [SerializeField] string ticketUrl = "https://your-game-backend.example/relay-ticket"; // returns {"ticket":"..."}

    readonly ConcurrentQueue<Action> mainThread = new ConcurrentQueue<Action>();
    RelayClient client;
    CancellationTokenSource cts;
    int wood = 10;

    void Start()
    {
        cts = new CancellationTokenSource();
        client = new RelayClient(new RelayOptions
        {
            Url = new Uri(relayUrl),
            GetTicket = FetchTicketAsync,
            Log = m => Debug.Log("[relay] " + m),
        }, new DelegateHandler(HandleOnMainThread));
        client.Fatal += m => Debug.LogError("[relay] " + m);
        _ = client.RunAsync(cts.Token);
    }

    // Drain the queue here, so game code runs on the main thread.
    void Update()
    {
        while (mainThread.TryDequeue(out var work)) work();
    }

    async void OnDestroy()
    {
        if (client != null) await client.StopAsync("scene closed");
        cts?.Cancel();
    }

    static readonly HttpClient http = new HttpClient();

    // Ask YOUR backend, which signs a studio request to the gateway (the game never holds the
    // studio key) and answers {"ticket":"..."}. The client calls this before every connect, off
    // the main thread, so it uses HttpClient rather than UnityWebRequest. Add your player's
    // session to the request so your backend knows whose ticket to mint.
    async Task<string> FetchTicketAsync(CancellationToken ct)
    {
        using (var res = await http.GetAsync(ticketUrl, ct))
        {
            res.EnsureSuccessStatusCode();
            var ticket = (string)JObject.Parse(await res.Content.ReadAsStringAsync())["ticket"];
            if (string.IsNullOrEmpty(ticket)) throw new InvalidOperationException("the ticket endpoint returned no ticket");
            return ticket;
        }
    }

    Task<CallResult> HandleOnMainThread(CallRequest call, CancellationToken ct)
    {
        var tcs = new TaskCompletionSource<CallResult>();
        ct.Register(() => tcs.TrySetCanceled());
        mainThread.Enqueue(() =>
        {
            if (ct.IsCancellationRequested) return; // the gateway already gave up
            tcs.TrySetResult(Run(call));
        });
        return tcs.Task;
    }

    CallResult Run(CallRequest call)
    {
        switch (call.Tool)
        {
            case "get_wood":
                return CallResult.Success(new { wood });
            case "chop_tree":
                if (!(call.Args["count"] is JValue n) || n.Type != JTokenType.Integer)
                    return CallResult.Fail("invalid_arguments", "count must be a whole number");
                wood += (int)n;
                return CallResult.Success(new { wood });
            default:
                return CallResult.Fail("unknown_tool", "this game has no tool " + call.Tool);
        }
    }
}
