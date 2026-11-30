using System;
using System.IO;
using System.Net.WebSockets;
using System.Threading;
using System.Threading.Tasks;

namespace GameWarden.Relay
{
    /// <summary>
    /// The one socket a <see cref="RelayClient"/> session talks through. Text messages only, read
    /// whole. <see cref="ClientWebSocketTransport"/> serves the editor, desktop and mobile; WebGL
    /// players use the browser's WebSocket (WebGLRelaySocket.cs), because ClientWebSocket does not
    /// work there.
    /// </summary>
    internal interface IRelaySocket : IDisposable
    {
        /// <summary>Opens the socket. The ticket goes where this platform can put it.</summary>
        Task ConnectAsync(Uri url, string ticket, CancellationToken ct);
        bool IsOpen { get; }
        /// <summary>Sends one UTF-8 text message. Callers send one message at a time.</summary>
        Task SendTextAsync(byte[] utf8, CancellationToken ct);
        /// <summary>One whole text message, or null when the socket closed or the message was too large.</summary>
        Task<string> ReceiveTextAsync(CancellationToken ct);
        /// <summary>Starts a normal close and does not wait for the peer.</summary>
        Task CloseOutputAsync(int code, string reason, CancellationToken ct);
        /// <summary>The close code the peer sent, if any.</summary>
        int? CloseStatus { get; }
    }

    internal static class RelaySockets
    {
        public static IRelaySocket Create()
        {
#if UNITY_WEBGL && !UNITY_EDITOR
            return new WebGLRelaySocket();
#else
            return new ClientWebSocketTransport();
#endif
        }
    }

    /// <summary>System.Net.WebSockets. The ticket goes in "Authorization: Bearer".</summary>
    internal sealed class ClientWebSocketTransport : IRelaySocket
    {
        readonly ClientWebSocket ws = new ClientWebSocket();

        public async Task ConnectAsync(Uri url, string ticket, CancellationToken ct)
        {
            ws.Options.SetRequestHeader("Authorization", "Bearer " + ticket);
            await ws.ConnectAsync(url, ct).ConfigureAwait(false);
        }

        public bool IsOpen => ws.State == WebSocketState.Open;

        public int? CloseStatus => ws.CloseStatus.HasValue ? (int)ws.CloseStatus.Value : (int?)null;

        public Task SendTextAsync(byte[] utf8, CancellationToken ct) =>
            ws.SendAsync(new ArraySegment<byte>(utf8), WebSocketMessageType.Text, true, ct);

        public Task CloseOutputAsync(int code, string reason, CancellationToken ct) =>
            ws.CloseOutputAsync((WebSocketCloseStatus)code, reason, ct);

        public async Task<string> ReceiveTextAsync(CancellationToken ct)
        {
            var buf = new byte[8192];
            using (var ms = new MemoryStream())
            {
                while (true)
                {
                    WebSocketReceiveResult r;
                    try { r = await ws.ReceiveAsync(new ArraySegment<byte>(buf), ct).ConfigureAwait(false); }
                    catch (WebSocketException) { return null; }
                    if (r.MessageType == WebSocketMessageType.Close)
                    {
                        try { await ws.CloseOutputAsync(WebSocketCloseStatus.NormalClosure, "", CancellationToken.None).ConfigureAwait(false); } catch { }
                        return null;
                    }
                    ms.Write(buf, 0, r.Count);
                    if (ms.Length > RelayProtocol.MaxFrame)
                    {
                        await ws.CloseAsync(WebSocketCloseStatus.MessageTooBig, "frame too large", CancellationToken.None).ConfigureAwait(false);
                        return null;
                    }
                    if (r.EndOfMessage) break;
                }
                return System.Text.Encoding.UTF8.GetString(ms.GetBuffer(), 0, (int)ms.Length);
            }
        }

        public void Dispose() => ws.Dispose();
    }
}
