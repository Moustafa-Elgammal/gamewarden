using System;
using System.Threading;
using System.Threading.Tasks;

namespace GameWarden.Relay
{
    /// <summary>
    /// What differs between a WebGL player and everything else. WebGL runs C# on the browser's one
    /// thread: there is no thread pool, and timers (Task.Delay, CancelAfter) need the browser's
    /// setTimeout. Elsewhere this is plain .NET.
    /// </summary>
    internal static class RelayPlatform
    {
#if UNITY_WEBGL && !UNITY_EDITOR
        /// <summary>
        /// On WebGL every continuation goes back to Unity's synchronization context (the main
        /// thread) instead of to a thread pool that does not exist.
        /// </summary>
        public static readonly bool KeepContext = true;

        public static Task Delay(TimeSpan wait, CancellationToken ct) => WebGLRelaySocket.Delay(wait, ct);

        public static void CancelAfter(CancellationTokenSource cts, int ms)
        {
            WebGLRelaySocket.Delay(TimeSpan.FromMilliseconds(ms), cts.Token).ContinueWith(t =>
            {
                if (t.Status != TaskStatus.RanToCompletion) return;
                try { cts.Cancel(); } catch (ObjectDisposedException) { }
            }, TaskContinuationOptions.ExecuteSynchronously);
        }

        /// <summary>Runs a call on the main thread; the handler decides when it yields.</summary>
        public static Task Start(Func<Task> work) => work();
#else
        public static readonly bool KeepContext = false;

        public static Task Delay(TimeSpan wait, CancellationToken ct) => Task.Delay(wait, ct);

        public static void CancelAfter(CancellationTokenSource cts, int ms) => cts.CancelAfter(ms);

        /// <summary>Runs a call on the thread pool, so a slow handler never blocks the socket.</summary>
        public static Task Start(Func<Task> work) => Task.Run(work);
#endif
    }
}
