// The browser side of WebGLRelaySocket.cs: the browser's WebSocket and setTimeout, for the
// gamewarden relay client in Unity WebGL players. Sockets live in a table keyed by a small
// integer, so C# never holds a JavaScript object. Events call back into C# through the function
// pointers GwRelayInit received.
var GwRelayLib = {
  $GWR: { next: 1, socks: {}, timers: {}, open: 0, message: 0, close: 0, timer: 0 },

  GwRelayInit: function (onOpen, onMessage, onClose, onTimer) {
    GWR.open = onOpen;
    GWR.message = onMessage;
    GWR.close = onClose;
    GWR.timer = onTimer;
  },

  GwRelayOpen: function (urlPtr) {
    var ws;
    try {
      ws = new WebSocket(UTF8ToString(urlPtr));
    } catch (e) {
      return 0;
    }
    var id = GWR.next++;
    ws.binaryType = "arraybuffer";
    GWR.socks[id] = ws;
    ws.onopen = function () {
      if (GWR.socks[id] !== ws) return;
      {{{ makeDynCall('vi', 'GWR.open') }}}(id);
    };
    ws.onmessage = function (ev) {
      if (GWR.socks[id] !== ws) return;
      var bytes = typeof ev.data === "string" ? new TextEncoder().encode(ev.data) : new Uint8Array(ev.data);
      var ptr = _malloc(Math.max(1, bytes.length));
      HEAPU8.set(bytes, ptr);
      try {
        {{{ makeDynCall('viii', 'GWR.message') }}}(id, ptr, bytes.length);
      } finally {
        _free(ptr);
      }
    };
    ws.onclose = function (ev) {
      if (GWR.socks[id] !== ws) return;
      {{{ makeDynCall('vii', 'GWR.close') }}}(id, ev.code);
    };
    return id;
  },

  GwRelaySend: function (id, ptr, len) {
    var ws = GWR.socks[id];
    if (!ws || ws.readyState !== 1) return 1;
    try {
      // Sent as a string: the relay speaks JSON text frames.
      ws.send(new TextDecoder().decode(HEAPU8.slice(ptr, ptr + len)));
      return 0;
    } catch (e) {
      return 1;
    }
  },

  GwRelayClose: function (id, code, reasonPtr) {
    var ws = GWR.socks[id];
    if (!ws || ws.readyState > 1) return;
    try {
      // A page may only send 1000 or 3000 to 4999.
      ws.close(code === 1000 || (code >= 3000 && code <= 4999) ? code : 1000, UTF8ToString(reasonPtr));
    } catch (e) {}
  },

  GwRelayFree: function (id) {
    var ws = GWR.socks[id];
    if (!ws) return;
    delete GWR.socks[id];
    if (ws.readyState <= 1) {
      try { ws.close(1000, ""); } catch (e) {}
    }
  },

  GwRelaySetTimer: function (token, ms) {
    GWR.timers[token] = setTimeout(function () {
      delete GWR.timers[token];
      {{{ makeDynCall('vi', 'GWR.timer') }}}(token);
    }, ms);
  },

  GwRelayClearTimer: function (token) {
    if (GWR.timers[token] === undefined) return;
    clearTimeout(GWR.timers[token]);
    delete GWR.timers[token];
  }
};

autoAddDeps(GwRelayLib, "$GWR");
mergeInto(LibraryManager.library, GwRelayLib);
