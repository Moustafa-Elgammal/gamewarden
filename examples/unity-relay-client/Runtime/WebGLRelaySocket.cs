#if UNITY_WEBGL && !UNITY_EDITOR
using System;
using System.Collections.Generic;
using System.Net.WebSockets;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Threading.Tasks;

namespace AOT
{
    /// <summary>
    /// IL2CPP looks for an attribute with this name on a static method a native caller invokes
    /// (here the browser). Declared here because the Runtime assembly has no engine references.
    /// </summary>
    [AttributeUsage(AttributeTargets.Method)]
    internal sealed class MonoPInvokeCallbackAttribute : Attribute
    {
        public MonoPInvokeCallbackAttribute(Type type) { }
    }
}

namespace GameWarden.Relay
{
    /// <summary>
    /// The browser's WebSocket, through Plugins/WebGL/RelaySocket.jslib. A browser cannot set
    /// headers on a WebSocket, so the ticket goes in the ?ticket= query parameter (relay protocol
    /// 1.1 allows it), and the gateway must allow the page's origin (--relay-allowed-origins).
    /// Everything runs on the browser's one thread: the jslib calls back into C#, and the
    /// callbacks complete tasks that continue on Unity's synchronization context.
    /// </summary>
    internal sealed class WebGLRelaySocket : IRelaySocket
    {
        delegate void OpenCallback(int id);
        delegate void MessageCallback(int id, IntPtr data, int length);
        delegate void CloseCallback(int id, int code);
        delegate void TimerCallback(int token);

        [DllImport("__Internal")] static extern void GwRelayInit(OpenCallback open, MessageCallback message, CloseCallback close, TimerCallback timer);
        [DllImport("__Internal")] static extern int GwRelayOpen(string url);
        [DllImport("__Internal")] static extern int GwRelaySend(int id, byte[] data, int length);
        [DllImport("__Internal")] static extern void GwRelayClose(int id, int code, string reason);
        [DllImport("__Internal")] static extern void GwRelayFree(int id);
        [DllImport("__Internal")] static extern void GwRelaySetTimer(int token, int ms);
        [DllImport("__Internal")] static extern void GwRelayClearTimer(int token);

        static bool initialized;
        static readonly Dictionary<int, WebGLRelaySocket> sockets = new Dictionary<int, WebGLRelaySocket>();
        static readonly Dictionary<int, TaskCompletionSource<bool>> timers = new Dictionary<int, TaskCompletionSource<bool>>();
        static int nextTimer;

        static void Init()
        {
            if (initialized) return;
            GwRelayInit(OnOpen, OnMessage, OnClose, OnTimer);
            initialized = true;
        }

        int id;
        bool open;
        int? closeStatus;
        TaskCompletionSource<bool> opened;
        readonly Queue<string> inbox = new Queue<string>();
        TaskCompletionSource<string> waiting;

        public bool IsOpen => open;
        public int? CloseStatus => closeStatus;

        public async Task ConnectAsync(Uri url, string ticket, CancellationToken ct)
        {
            Init();
            var b = new UriBuilder(url);
            var q = "ticket=" + Uri.EscapeDataString(ticket);
            b.Query = string.IsNullOrEmpty(b.Query) || b.Query == "?" ? q : b.Query.TrimStart('?') + "&" + q;
            opened = new TaskCompletionSource<bool>();
            id = GwRelayOpen(b.Uri.AbsoluteUri);
            if (id <= 0) throw new WebSocketException("the browser refused to open a WebSocket to " + url.GetLeftPart(UriPartial.Path));
            sockets[id] = this;
            using (ct.Register(() => { GwRelayClose(id, 1000, "cancelled"); opened.TrySetCanceled(); }))
                await opened.Task.ConfigureAwait(true);
        }

        public Task SendTextAsync(byte[] utf8, CancellationToken ct)
        {
            if (open && GwRelaySend(id, utf8, utf8.Length) != 0) throw new WebSocketException("the browser could not send");
            return Task.CompletedTask;
        }

        public async Task<string> ReceiveTextAsync(CancellationToken ct)
        {
            if (inbox.Count > 0) return inbox.Dequeue();
            if (!open) return null;
            waiting = new TaskCompletionSource<string>();
            using (ct.Register(() => waiting?.TrySetCanceled()))
                return await waiting.Task.ConfigureAwait(true);
        }

        public Task CloseOutputAsync(int code, string reason, CancellationToken ct)
        {
            if (id > 0) GwRelayClose(id, code, reason ?? "");
            return Task.CompletedTask;
        }

        public void Dispose()
        {
            if (id <= 0) return;
            sockets.Remove(id);
            GwRelayFree(id); // closes the browser socket if it is still open
            id = 0;
        }

        [AOT.MonoPInvokeCallback(typeof(OpenCallback))]
        static void OnOpen(int id)
        {
            try { OnOpenCore(id); }
            catch (Exception e) { Console.WriteLine("[relay] webgl callback failed: " + e.GetType().Name); } // an exception must not reach the browser
        }

        static void OnOpenCore(int id)
        {
            if (!sockets.TryGetValue(id, out var s)) return;
            s.open = true;
            s.opened?.TrySetResult(true);
        }

        [AOT.MonoPInvokeCallback(typeof(MessageCallback))]
        static void OnMessage(int id, IntPtr data, int length)
        {
            try { OnMessageCore(id, data, length); }
            catch (Exception e) { Console.WriteLine("[relay] webgl callback failed: " + e.GetType().Name); } // an exception must not reach the browser
        }

        static void OnMessageCore(int id, IntPtr data, int length)
        {
            if (!sockets.TryGetValue(id, out var s)) return;
            if (length > RelayProtocol.MaxFrame)
            {
                GwRelayClose(id, 1009, "frame too large");
                return;
            }
            var bytes = new byte[length];
            if (length > 0) Marshal.Copy(data, bytes, 0, length);
            var text = Encoding.UTF8.GetString(bytes);
            var w = s.waiting;
            s.waiting = null;
            if (w == null || !w.TrySetResult(text)) s.inbox.Enqueue(text);
        }

        [AOT.MonoPInvokeCallback(typeof(CloseCallback))]
        static void OnClose(int id, int code)
        {
            try { OnCloseCore(id, code); }
            catch (Exception e) { Console.WriteLine("[relay] webgl callback failed: " + e.GetType().Name); } // an exception must not reach the browser
        }

        static void OnCloseCore(int id, int code)
        {
            if (!sockets.TryGetValue(id, out var s)) return;
            s.open = false;
            if (code > 0 && code != 1005 && code != 1006) s.closeStatus = code; // 1005 and 1006 mean no close frame
            s.opened?.TrySetException(new WebSocketException("could not connect (close " + code + ")"));
            var w = s.waiting;
            s.waiting = null;
            w?.TrySetResult(null);
        }

        [AOT.MonoPInvokeCallback(typeof(TimerCallback))]
        static void OnTimer(int token)
        {
            try { OnTimerCore(token); }
            catch (Exception e) { Console.WriteLine("[relay] webgl callback failed: " + e.GetType().Name); } // an exception must not reach the browser
        }

        static void OnTimerCore(int token)
        {
            if (timers.TryGetValue(token, out var t))
            {
                timers.Remove(token);
                t.TrySetResult(true);
            }
        }

        /// <summary>Task.Delay on the browser's setTimeout.</summary>
        public static Task Delay(TimeSpan wait, CancellationToken ct)
        {
            if (ct.IsCancellationRequested) return Task.FromCanceled(ct);
            Init();
            var token = ++nextTimer;
            var tcs = new TaskCompletionSource<bool>();
            timers[token] = tcs;
            if (ct.CanBeCanceled)
            {
                var reg = ct.Register(() =>
                {
                    if (!timers.Remove(token)) return;
                    GwRelayClearTimer(token);
                    tcs.TrySetCanceled();
                });
                tcs.Task.ContinueWith(_ => reg.Dispose(), TaskContinuationOptions.ExecuteSynchronously);
            }
            GwRelaySetTimer(token, (int)Math.Max(0, Math.Min(int.MaxValue, wait.TotalMilliseconds)));
            return tcs.Task;
        }
    }
}
#endif
