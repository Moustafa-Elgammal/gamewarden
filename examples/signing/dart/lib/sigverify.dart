// Verify the gateway's signed calls. Copy this file into your backend.
//
// Dart's core libraries have no HMAC, so this uses one package: `crypto`.
//
//   final v = Verifier({'dev-1': 'dev-secret'});
//   final caller = v.check(method, pathAndQuery, headers, body); // throws Rejected: answer 401
//   final (result, replayed) = await v.once(caller.keyId, caller.idempotencyKey, () => doTheAction());
import 'dart:async';
import 'dart:convert';

import 'package:crypto/crypto.dart';

/// Seconds a timestamp may be off from the clock, in both directions.
const maxSkew = 300;

const _required = ['x-ag-key-id', 'x-ag-timestamp', 'x-ag-player', 'x-ag-idempotency-key', 'x-ag-signature'];

/// The request is not from the gateway. Answer 401 and say nothing more.
class Rejected implements Exception {
  final String reason;
  Rejected(this.reason);
  @override
  String toString() => 'Rejected: $reason';
}

/// Who sent the call. The player is authenticated once `check` returns it.
class Caller {
  final String player;
  final String keyId;
  final String idempotencyKey;
  Caller(this.player, this.keyId, this.idempotencyKey);
}

/// The eight lines the signature covers.
String signedString(int ts, String keyId, String method, String path, String player, String idem, List<int> body) {
  final digest = sha256.convert(body).toString();
  return ['v1', '$ts', keyId, method.toUpperCase(), path, player, idem, digest].join('\n');
}

/// The hex signature the gateway sends in `X-AG-Signature`.
String sign(
  String secret,
  int ts,
  String keyId,
  String method,
  String path,
  String player,
  String idem,
  List<int> body,
) {
  final signed = signedString(ts, keyId, method, path, player, idem, body);
  return Hmac(sha256, utf8.encode(secret)).convert(utf8.encode(signed)).toString();
}

/// Constant time: looks at every byte, so the time does not tell how many leading bytes matched.
bool constantTimeEquals(List<int> a, List<int> b) {
  if (a.length != b.length) return false;
  var diff = 0;
  for (var i = 0; i < a.length; i++) {
    diff |= a[i] ^ b[i];
  }
  return diff == 0;
}

class _Entry {
  final int expires;
  final Future<Object?> answer;
  var finished = false;
  _Entry(this.expires, this.answer);
}

class Verifier {
  final Map<String, String> secrets; // key id -> secret. Keep two during a rotation.
  final int Function() now; // unix seconds
  final _results = <String, _Entry>{};

  Verifier(this.secrets, {int Function()? now}) : now = now ?? (() => DateTime.now().millisecondsSinceEpoch ~/ 1000);

  /// Checks one request. `path` is the path and query exactly as sent. Header names are
  /// matched without case.
  Caller check(String method, String path, Map<String, String> headers, List<int> body) {
    final h = {for (final e in headers.entries) e.key.toLowerCase(): e.value};
    String get(String name) => h[name] ?? '';
    if (_required.any((name) => get(name).isEmpty)) throw Rejected('missing header');
    final rawTs = get('x-ag-timestamp');
    if (rawTs.length > 18 || !RegExp(r'^[0-9]+$').hasMatch(rawTs)) throw Rejected('bad timestamp');
    final ts = int.parse(rawTs);
    if ((now() - ts).abs() > maxSkew) throw Rejected('timestamp outside the allowed skew');
    final secret = secrets[get('x-ag-key-id')];
    if (secret == null) throw Rejected('unknown key');
    final want = sign(
      secret,
      ts,
      get('x-ag-key-id'),
      method,
      path,
      get('x-ag-player'),
      get('x-ag-idempotency-key'),
      body,
    );
    // Constant time: == would leak how many leading characters matched.
    if (!constantTimeEquals(utf8.encode(want), utf8.encode(get('x-ag-signature')))) {
      throw Rejected('signature mismatch');
    }
    return Caller(get('x-ag-player'), get('x-ag-key-id'), get('x-ag-idempotency-key'));
  }

  /// Runs `action` once per idempotency key and returns `(value, replayed)`. A repeat, even
  /// one that arrives while the first is still running, gets the stored answer. A failed
  /// action stores nothing, so a retry runs it again. Call it only after `check` succeeded:
  /// the key is trusted only once it is signed.
  Future<(R, bool)> once<R>(String keyId, String idem, FutureOr<R> Function() action) async {
    final key = '$keyId/$idem';
    while (true) {
      final t = now();
      _results.removeWhere((_, e) => e.finished && t > e.expires);
      final seen = _results[key];
      if (seen != null) {
        Object? answer;
        try {
          answer = await seen.answer; // a concurrent first call may still be running
        } catch (_) {
          continue; // the first call failed and left: claim the key again
        }
        return (answer as R, true);
      }
      final done = Completer<Object?>();
      done.future.ignore(); // a failure reaches the caller below, not the zone
      final entry = _Entry(t + 2 * maxSkew, done.future);
      _results[key] = entry;
      try {
        final value = await action();
        entry.finished = true;
        done.complete(value);
        return (value, false);
      } catch (e, st) {
        // It did not finish: let a retry run.
        if (identical(_results[key], entry)) _results.remove(key);
        done.completeError(e, st);
        rethrow;
      }
    }
  }
}
