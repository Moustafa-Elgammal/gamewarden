// Runs the package's Basic sample (RelayBehaviour) in play mode against a real gateway.
// The shell side (run.sh) starts the gateway, serves tickets and plays the agent.
using System;
using System.Collections;
using System.IO;
using System.Reflection;
using NUnit.Framework;
using UnityEngine;
using UnityEngine.TestTools;

public class RelayPlayModeTests
{
    static string Env(string name) => Environment.GetEnvironmentVariable(name) ?? throw new Exception("set " + name);

    [UnityTest, Timeout(240000)]
    public IEnumerator BasicSampleAnswersAnAgentThroughTheGateway()
    {
        var type = Type.GetType("RelayBehaviour, Assembly-CSharp") ?? throw new Exception("the Basic sample is not imported");
        var go = new GameObject("relay");
        var behaviour = go.AddComponent(type);
        const BindingFlags F = BindingFlags.Instance | BindingFlags.NonPublic;
        type.GetField("relayUrl", F).SetValue(behaviour, Env("RELAY_URL"));
        type.GetField("ticketUrl", F).SetValue(behaviour, Env("TICKET_URL"));
        File.WriteAllText(Env("STATE_DIR") + "/started", "1");

        // run.sh connects an agent, calls get_wood and chop_tree, then writes "agent-done".
        var done = Env("STATE_DIR") + "/agent-done";
        var until = Time.realtimeSinceStartup + 200;
        while (!File.Exists(done) && Time.realtimeSinceStartup < until) yield return null;
        Assert.IsTrue(File.Exists(done), "the agent side did not finish");

        var wood = (int)type.GetField("wood", F).GetValue(behaviour);
        File.WriteAllText(Env("STATE_DIR") + "/wood", wood.ToString());
        Assert.AreEqual(13, wood, "chop_tree with count 3 ran once on the main thread");

        UnityEngine.Object.Destroy(go); // OnDestroy says bye
        var t = Time.realtimeSinceStartup + 5;
        while (Time.realtimeSinceStartup < t) yield return null;
    }
}
