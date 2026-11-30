using System;
using System.IO;
using System.Text;
using Newtonsoft.Json;
using Newtonsoft.Json.Linq;

namespace GameWarden.Relay
{
    /// <summary>
    /// Every JSON read and write of the client is here. It uses Newtonsoft.Json, which Unity
    /// ships as com.unity.nuget.newtonsoft-json, so a Unity project needs no extra plugin.
    /// </summary>
    internal static class RelayJson
    {
        /// <summary>
        /// The parsed frame or data value, or null when the text is not one JSON value. Strings
        /// that look like dates stay strings, so an argument reaches the handler as the agent sent it.
        /// </summary>
        public static JToken Parse(string text)
        {
            try
            {
                using (var r = new JsonTextReader(new StringReader(text)) { DateParseHandling = DateParseHandling.None, MaxDepth = 64 })
                {
                    var t = JToken.ReadFrom(r);
                    while (r.Read()) { if (r.TokenType != JsonToken.Comment) return null; } // trailing data
                    return t;
                }
            }
            catch (JsonException) { return null; }
        }

        /// <summary>The frame's "type", or null when it is not a JSON object with a string type.</summary>
        public static string FrameType(JToken root) =>
            root is JObject o && o["type"] is JValue t && t.Type == JTokenType.String ? (string)t : null;

        public static ServerHello ParseHello(JToken root) => new ServerHello
        {
            Protocol = Int(root, "protocol"),
            Minor = Int(root, "minor"),
            CallTimeoutMs = Int(root, "call_timeout_ms"),
            PingIntervalMs = Int(root, "ping_interval_ms"),
            MaxInFlight = Int(root, "max_in_flight"),
            MaxFrame = Int(root, "max_frame"),
        };

        public static CallRequest ParseCall(JToken root) => new CallRequest
        {
            Id = Str(root, "id"),
            Tool = Str(root, "tool"),
            Player = Str(root, "player"),
            Idem = Str(root, "idem"),
            DeadlineMs = Int(root, "deadline_ms"),
            Args = root["args"] is JObject a ? a : new JObject(),
        };

        /// <summary>Serializes a handler's result object (anonymous types work).</summary>
        public static string Serialize(object data) => JsonConvert.SerializeObject(data);

        public static byte[] ClientHello(string client) => Write(w =>
        {
            w.WritePropertyName("type"); w.WriteValue("hello");
            w.WritePropertyName("protocol"); w.WriteValue(RelayProtocol.Major);
            w.WritePropertyName("minor"); w.WriteValue(RelayProtocol.Minor);
            w.WritePropertyName("client"); w.WriteValue(client);
            w.WritePropertyName("capabilities");
            w.WriteStartArray();
            w.WriteValue("deadline");
            w.WriteValue("busy");
            w.WriteValue("bye");
            w.WriteEndArray();
        });

        public static byte[] Bye(string reason) => Write(w =>
        {
            w.WritePropertyName("type"); w.WriteValue("bye");
            w.WritePropertyName("reason"); w.WriteValue(reason ?? "");
        });

        public static byte[] Result(string id, CallResult r) => Write(w =>
        {
            w.WritePropertyName("type"); w.WriteValue("result");
            w.WritePropertyName("id"); w.WriteValue(id);
            w.WritePropertyName("ok"); w.WriteValue(r.Ok);
            if (!r.Ok)
            {
                w.WritePropertyName("code"); w.WriteValue(string.IsNullOrEmpty(r.Code) ? "client_error" : r.Code);
                if (!string.IsNullOrEmpty(r.Message)) { w.WritePropertyName("message"); w.WriteValue(r.Message); }
                if (r.RetryAfterMs > 0) { w.WritePropertyName("retry_after_ms"); w.WriteValue(r.RetryAfterMs); }
            }
            if (!string.IsNullOrEmpty(r.DataJson))
            {
                var data = Parse(r.DataJson) ?? throw new FormatException("result data is not JSON");
                w.WritePropertyName("data");
                data.WriteTo(w);
            }
        });

        static byte[] Write(Action<JsonTextWriter> body)
        {
            var sw = new StringWriter();
            using (var w = new JsonTextWriter(sw) { Formatting = Formatting.None })
            {
                w.WriteStartObject();
                body(w);
                w.WriteEndObject();
            }
            return Encoding.UTF8.GetBytes(sw.ToString());
        }

        static int Int(JToken e, string name) =>
            e[name] is JValue v && v.Type == JTokenType.Integer && v.Value is long l && l >= int.MinValue && l <= int.MaxValue ? (int)l : 0;

        static string Str(JToken e, string name) =>
            e[name] is JValue v && v.Type == JTokenType.String ? (string)v : null;
    }
}
