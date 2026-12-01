// dart test. Checks the shared vector, then every way a request must be refused.
import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:sigverify/sigverify.dart';
import 'package:test/test.dart';

final Map<String, dynamic> v = jsonDecode(File('../vector.json').readAsStringSync());
final int ts = v['timestamp'];
final List<int> body = utf8.encode(v['body']);

Map<String, String> headers([Map<String, String> change = const {}]) => {
  'X-AG-Key-Id': v['key_id'],
  'X-AG-Timestamp': '$ts',
  'X-AG-Player': v['player'],
  'X-AG-Idempotency-Key': v['idempotency_key'],
  'X-AG-Signature': v['signature'],
  ...change,
};

Verifier verifier([int? at]) => Verifier({v['key_id']: v['secret']}, now: () => at ?? ts);

void main() {
  test('matches the published vector', () {
    final s = signedString(ts, v['key_id'], v['method'], v['path'], v['player'], v['idempotency_key'], body);
    expect(s, v['signed_string']);
    final sig = sign(v['secret'], ts, v['key_id'], v['method'], v['path'], v['player'], v['idempotency_key'], body);
    expect(sig, v['signature']);
  });

  test('accepts the vector', () {
    final c = verifier().check(v['method'], v['path'], headers(), body);
    expect(c.player, 'player-7');
    expect(c.keyId, 'dev-1');
    expect(c.idempotencyKey, 'idem-0001');
  });

  test('matches header names without case', () {
    for (final f in [(String k) => k.toLowerCase(), (String k) => k.toUpperCase()]) {
      final h = {for (final e in headers().entries) f(e.key): e.value};
      expect(verifier().check(v['method'], v['path'], h, body).player, 'player-7');
    }
  });

  group('rejects', () {
    final String path = v['path'];
    final tampered = utf8.encode((v['body'] as String).replaceFirst('2', '9'));
    final cases = <String, (Map<String, String>, List<int>, String, int)>{
      'tampered signature': (headers({'X-AG-Signature': '0' * 64}), body, path, ts),
      'short signature': (headers({'X-AG-Signature': 'abcd'}), body, path, ts),
      'tampered player': (headers({'X-AG-Player': 'mallory'}), body, path, ts),
      'tampered body': (headers(), tampered, path, ts),
      'tampered path': (headers(), body, '/api/v1/pets/feed?src=other', ts),
      'unknown key': (headers({'X-AG-Key-Id': 'nope'}), body, path, ts),
      'missing header': (headers({'X-AG-Idempotency-Key': ''}), body, path, ts),
      'bad timestamp': (headers({'X-AG-Timestamp': 'soon'}), body, path, ts),
      'six minutes late': (headers(), body, path, ts + 360),
      'six minutes early': (headers(), body, path, ts - 360),
    };
    cases.forEach((name, c) {
      final (h, b, p, at) = c;
      test(name, () {
        expect(() => verifier(at).check(v['method'], p, h, b), throwsA(isA<Rejected>()));
      });
    });
  });

  test('a replayed idempotency key returns the stored result', () async {
    final vf = verifier();
    var calls = 0;
    int run() => ++calls;
    expect(await vf.once('dev-1', 'idem-0001', run), (1, false), reason: 'the first call runs');
    expect(await vf.once('dev-1', 'idem-0001', run), (1, true), reason: 'the repeat is the stored answer');
    expect(calls, 1, reason: 'the action ran once');
  });

  test('a concurrent repeat waits for the first answer', () async {
    final vf = verifier();
    final release = Completer<void>();
    var calls = 0;
    Future<String> slow() async {
      calls++;
      await release.future;
      return 'done';
    }

    final first = vf.once('dev-1', 'idem-0002', slow);
    final second = vf.once('dev-1', 'idem-0002', slow);
    await Future<void>.delayed(Duration.zero);
    release.complete();
    expect(await first, ('done', false));
    expect(await second, ('done', true), reason: 'the repeat waited and got the stored answer');
    expect(calls, 1, reason: 'the action ran once');
  });

  test('a failed action can be retried', () async {
    final vf = verifier();
    await expectLater(vf.once<String>('k', 'i1', () => throw StateError('backend down')), throwsStateError);
    expect(await vf.once('k', 'i1', () => 'ok'), ('ok', false), reason: 'the retry runs');
  });
}
