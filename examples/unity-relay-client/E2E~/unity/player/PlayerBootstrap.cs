// Test-only bootstrap for a standalone player build (E2E~/unity/player.sh). Drives the Basic
// sample (RelayBehaviour) the way RelayPlayModeTests does in the editor, but in a built player.
using System;
using System.Collections;
using System.IO;
using System.Reflection;
using UnityEngine;

public class PlayerBootstrap : MonoBehaviour
{
    static string Arg(string name)
    {
        var v = Environment.GetEnvironmentVariable(name);
        if (!string.IsNullOrEmpty(v)) return v;
        var args = Environment.GetCommandLineArgs();
        for (int i = 0; i < args.Length - 1; i++) if (args[i] == "-" + name) return args[i + 1];
        throw new Exception("set " + name);
    }

    IEnumerator Start()
    {
        Application.targetFrameRate = 30;
        Debug.Log("[boot] unity " + Application.unityVersion);
        var state = Arg("STATE_DIR");
        var go = new GameObject("relay");
        var behaviour = go.AddComponent<RelayBehaviour>();
        const BindingFlags F = BindingFlags.Instance | BindingFlags.NonPublic;
        var type = typeof(RelayBehaviour);
        type.GetField("relayUrl", F).SetValue(behaviour, Arg("RELAY_URL"));
        type.GetField("ticketUrl", F).SetValue(behaviour, Arg("TICKET_URL"));
        File.WriteAllText(Path.Combine(state, "started"), "1");
        Debug.Log("[boot] started, relay " + Arg("RELAY_URL"));

        var done = Path.Combine(state, "agent-done");
        var until = Time.realtimeSinceStartup + 300;
        while (!File.Exists(done) && Time.realtimeSinceStartup < until) yield return null;
        Debug.Log("[boot] agent-done seen: " + File.Exists(done));

        var wood = (int)type.GetField("wood", F).GetValue(behaviour);
        File.WriteAllText(Path.Combine(state, "wood"), wood.ToString());
        Debug.Log("[boot] wood=" + wood);

        Destroy(go); // OnDestroy says bye
        var t = Time.realtimeSinceStartup + 3;
        while (Time.realtimeSinceStartup < t) yield return null;
        Debug.Log("[boot] quitting");
        Application.Quit(0);
    }
}
