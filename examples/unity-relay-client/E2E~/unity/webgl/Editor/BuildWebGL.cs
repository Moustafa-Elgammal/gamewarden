// Editor side of E2E~/unity/webgl.sh: makes the one-scene project and builds a WebGL player
// (-out <folder>) with the minimal page template in Assets/WebGLTemplates/Relay. Compression is
// off, so any static file server can serve the build without Content-Encoding headers.
using System;
using System.IO;
using UnityEditor;
using UnityEditor.SceneManagement;
using UnityEngine;

public static class BuildWebGLCli
{
    const string ScenePath = "Assets/Scenes/Relay.unity";

    public static void MakeScene()
    {
        Directory.CreateDirectory("Assets/Scenes");
        var scene = EditorSceneManager.NewScene(NewSceneSetup.EmptyScene, NewSceneMode.Single);
        new GameObject("bootstrap").AddComponent<WebGLBootstrap>();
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
        var output = Arg("out") ?? throw new Exception("pass -out");
        PlayerSettings.WebGL.template = "PROJECT:Relay";
        PlayerSettings.WebGL.compressionFormat = WebGLCompressionFormat.Disabled;
        PlayerSettings.WebGL.decompressionFallback = false;
        PlayerSettings.WebGL.dataCaching = false;
        PlayerSettings.WebGL.nameFilesAsHashes = false;
        PlayerSettings.runInBackground = true;
        // The test page and its /ticket endpoint are plain http on the compose network. Unity 6
        // refuses http in UnityWebRequest by default; a real game serves both over https and
        // keeps that default. The relay socket itself is the browser's and is not affected.
        PlayerSettings.insecureHttpOption = InsecureHttpOption.AlwaysAllowed;
        Debug.Log("[build] target=WebGL backend=" + PlayerSettings.GetScriptingBackend(UnityEditor.Build.NamedBuildTarget.WebGL) +
                  " stripping=" + PlayerSettings.GetManagedStrippingLevel(UnityEditor.Build.NamedBuildTarget.WebGL) +
                  " exceptions=" + PlayerSettings.WebGL.exceptionSupport);
        var opts = new BuildPlayerOptions
        {
            scenes = new[] { ScenePath },
            locationPathName = output,
            target = BuildTarget.WebGL,
            options = BuildOptions.None,
        };
        var report = BuildPipeline.BuildPlayer(opts);
        Debug.Log("[build] result=" + report.summary.result + " errors=" + report.summary.totalErrors + " size=" + report.summary.totalSize);
        if (report.summary.result != UnityEditor.Build.Reporting.BuildResult.Succeeded) EditorApplication.Exit(1);
    }
}
