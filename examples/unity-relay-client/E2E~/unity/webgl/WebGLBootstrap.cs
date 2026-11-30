// Test-only bootstrap for a WebGL player (E2E~/unity/webgl.sh). Drives the Basic sample
// (RelayBehaviour) like player/PlayerBootstrap.cs does in a macOS player, but a page has no
// environment variables or files: the relay and ticket URLs come from the page's query string
// (?relay=...&ticket=...), and the browser driver calls AgentDone through
// unityInstance.SendMessage("bootstrap", "AgentDone") once the agent's calls are made. Results
// go to the browser console, where the driver reads them.
using System;
using System.Collections;
using System.Reflection;
using UnityEngine;

public class WebGLBootstrap : MonoBehaviour
{
    const BindingFlags F = BindingFlags.Instance | BindingFlags.NonPublic;
    GameObject relay;
    RelayBehaviour behaviour;

    static string Query(string name)
    {
        var url = Application.absoluteURL;
        var q = url.IndexOf('?');
        if (q >= 0)
        {
            var end = url.IndexOf('#', q);
            var query = end < 0 ? url.Substring(q + 1) : url.Substring(q + 1, end - q - 1);
            foreach (var pair in query.Split('&'))
            {
                var eq = pair.IndexOf('=');
                if (eq > 0 && pair.Substring(0, eq) == name) return Uri.UnescapeDataString(pair.Substring(eq + 1));
            }
        }
        throw new Exception("add ?" + name + "= to the page URL");
    }

    void Start()
    {
        Debug.Log("[boot] unity " + Application.unityVersion + " platform " + Application.platform);
        relay = new GameObject("relay");
        behaviour = relay.AddComponent<RelayBehaviour>();
        var type = typeof(RelayBehaviour);
        type.GetField("relayUrl", F).SetValue(behaviour, Query("relay"));
        type.GetField("ticketUrl", F).SetValue(behaviour, Query("ticket"));
        Debug.Log("[boot] started, relay " + Query("relay"));
    }

    // Called from the page by the driver after the agent's calls.
    public void AgentDone(string _)
    {
        Debug.Log("[boot] agent-done seen");
        StartCoroutine(Finish());
    }

    IEnumerator Finish()
    {
        var wood = (int)typeof(RelayBehaviour).GetField("wood", F).GetValue(behaviour);
        Debug.Log("[boot] wood=" + wood);
        Destroy(relay); // OnDestroy says bye
        var t = Time.realtimeSinceStartup + 3;
        while (Time.realtimeSinceStartup < t) yield return null;
        Debug.Log("[boot] done");
    }
}
