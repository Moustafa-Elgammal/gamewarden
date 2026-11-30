// Editor side of E2E~/unity/player.sh: makes the one-scene project and builds a macOS player
// with the Mono or IL2CPP scripting backend (-backend mono|il2cpp, -out <path>.app).
using System;
using System.IO;
using UnityEditor;
using UnityEditor.Build;
using UnityEditor.SceneManagement;
using UnityEngine;

public static class BuildPlayerCli
{
    const string ScenePath = "Assets/Scenes/Relay.unity";

    public static void MakeScene()
    {
        Directory.CreateDirectory("Assets/Scenes");
        var scene = EditorSceneManager.NewScene(NewSceneSetup.EmptyScene, NewSceneMode.Single);
        new GameObject("bootstrap").AddComponent<PlayerBootstrap>();
        if (!EditorSceneManager.SaveScene(scene, ScenePath)) throw new Exception("could not save scene");
        Debug.Log("[build] scene saved " + ScenePath);
    }

    static string Arg(string name)
    {
        var a = Environment.GetCommandLineArgs();
        for (int i = 0; i < a.Length - 1; i++) if (a[i] == "-" + name) return a[i + 1];
        return null;
    }

    public static void Build()
    {
        var backend = Arg("backend") ?? "mono";
        var output = Arg("out") ?? throw new Exception("pass -out");
        var nbt = NamedBuildTarget.Standalone;
        PlayerSettings.SetScriptingBackend(nbt, backend == "il2cpp" ? ScriptingImplementation.IL2CPP : ScriptingImplementation.Mono2x);
        Debug.Log("[build] backend=" + PlayerSettings.GetScriptingBackend(nbt) +
                  " stripping=" + PlayerSettings.GetManagedStrippingLevel(nbt) +
                  " api=" + PlayerSettings.GetApiCompatibilityLevel(nbt));
        var opts = new BuildPlayerOptions
        {
            scenes = new[] { ScenePath },
            locationPathName = output,
            target = BuildTarget.StandaloneOSX,
            options = BuildOptions.None,
        };
        var report = BuildPipeline.BuildPlayer(opts);
        Debug.Log("[build] result=" + report.summary.result + " errors=" + report.summary.totalErrors + " size=" + report.summary.totalSize);
        if (report.summary.result != UnityEditor.Build.Reporting.BuildResult.Succeeded) EditorApplication.Exit(1);
    }
}
