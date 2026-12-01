// A toy pet shop REST API that accepts the gateway's signed calls. dart:io only.
//
// The same API as examples/pet-backend-python. It uses examples/signing/dart/lib/sigverify.dart
// (a path dependency, unchanged) to check the signature and to make a repeated idempotency key
// return the stored answer.
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:sigverify/sigverify.dart';

const maxBody = 1 << 20;

/// An expected 4xx. The gateway shows the text to the agent: a code and a hint.
class Refuse implements Exception {
  final int status;
  final String text;
  Refuse(this.status, this.text);
}

/// One answer: a status and either plain text (a refusal) or a JSON value (a result).
typedef Answer = (int, Object);

final state = <String, dynamic>{
  'coins': 100,
  'pets': <String, Map<String, dynamic>>{
    'rex': {'name': 'rex', 'species': 'dog', 'hunger': 80},
  },
};
Map<String, Map<String, dynamic>> get pets => state['pets'] as Map<String, Map<String, dynamic>>;
int get coins => state['coins'] as int;

Answer shop(List<int> body, String? name) => (200, {'coins': coins, 'pets': pets.keys.toList()});

Answer getPet(List<int> body, String? name) {
  final pet = pets[name];
  if (pet == null) throw Refuse(404, 'no_such_pet: you do not own that pet');
  return (200, pet);
}

/// The JSON object in the body, or null when the body is not one.
Map<String, dynamic>? object(List<int> body) {
  try {
    final data = jsonDecode(utf8.decode(body));
    return data is Map<String, dynamic> ? data : null;
  } on FormatException {
    return null;
  }
}

/// A whole number as Python's int() reads it from JSON: 2, 2.0 or "2".
int? whole(Object? v) => switch (v) {
  int n => n,
  double d when d.isFinite => d.truncate(),
  String s => int.tryParse(s.trim()),
  _ => null,
};

Answer feed(List<int> body, String? name) {
  final data = object(body);
  final petName = data?['pet'], food = data?['food'], amount = whole(data?['amount']);
  if (petName is! String || food is! String || amount == null) {
    throw Refuse(400, 'bad_request: send pet, food and amount');
  }
  final price = const {'kibble': 1, 'fish': 2}[food];
  if (price == null || amount < 1) throw Refuse(400, 'bad_request: food must be kibble or fish');
  final pet = pets[petName];
  if (pet == null) throw Refuse(404, 'no_such_pet: you do not own that pet');
  final cost = price * amount;
  if (coins < cost) throw Refuse(422, 'not_enough_coins: need $cost, have $coins');
  state['coins'] = coins - cost;
  final hunger = (pet['hunger'] as int) - 10 * amount;
  pet['hunger'] = hunger < 0 ? 0 : hunger;
  return (200, {'pet': pet['name'], 'hunger': pet['hunger'], 'coins': coins});
}

Answer adopt(List<int> body, String? _) {
  final data = object(body);
  final name = data?['name'], species = data?['species'];
  if (name is! String || species is! String || name.isEmpty || species.isEmpty) {
    throw Refuse(400, 'bad_request: send name and species');
  }
  if (pets.containsKey(name)) throw Refuse(409, 'name_taken: pick another name');
  if (coins < 50) throw Refuse(422, 'not_enough_coins: need 50, have $coins');
  state['coins'] = coins - 50;
  pets[name] = {'name': name, 'species': species, 'hunger': 50};
  return (201, {'adopted': name, 'coins': coins});
}

const routes = <String, Answer Function(List<int>, String?)>{
  'GET /api/v1/shop': shop,
  'POST /api/v1/pets/feed': feed,
  'POST /api/v1/pets/adopt': adopt,
};

Future<void> send(HttpRequest req, int status, Object payload, {bool replay = false}) async {
  final res = req.response..statusCode = status;
  // Refusals are short plain text, results are JSON.
  final text = payload is String;
  final data = utf8.encode(text ? payload : jsonEncode(payload));
  res.headers.contentType = text ? ContentType('text', 'plain', charset: 'utf-8') : ContentType('application', 'json');
  if (replay) res.headers.set('X-Idempotent-Replay', 'true');
  res.contentLength = data.length;
  res.add(data);
  await res.close();
}

/// The raw body bytes, or null when it is larger than maxBody.
Future<List<int>?> readBody(HttpRequest req) async {
  final body = BytesBuilder(copy: false);
  await for (final chunk in req) {
    body.add(chunk);
    if (body.length > maxBody) return null;
  }
  return body.takeBytes();
}

Future<void> serve(Verifier verifier, HttpRequest req) async {
  final body = await readBody(req);
  if (body == null) return send(req, 413, 'body_too_large');

  // dart:io keeps no raw request line: req.uri is the request target parsed by Uri.parse. It
  // gives back what the gateway sends byte for byte (Go's PathEscape and QueryEscape: upper case
  // hex, unreserved characters left alone). A target it would rewrite, such as a "." or ".."
  // segment or lower case hex, no longer matches its signature and gets 401: it fails closed.
  final target = req.uri.toString();
  final headers = <String, String>{};
  req.headers.forEach((name, values) => headers[name] = values.join(', '));
  final Caller caller;
  try {
    // 1. signature and timestamp, over the path exactly as sent (query included)
    caller = verifier.check(req.method, target, headers, body);
  } on Rejected {
    return send(req, 401, 'unauthorized'); // say nothing about why
  }

  final path = req.uri.path;
  String? name;
  var handler = routes['${req.method} $path'];
  if (handler == null && req.method == 'GET' && path.startsWith('/api/v1/pets/')) {
    handler = getPet;
    name = Uri.decodeComponent(path.substring(path.lastIndexOf('/') + 1));
  }
  if (handler == null) return send(req, 404, 'not_found');
  final run = handler;

  // 2. run the action once per idempotency key; a repeat gets the stored answer. Dart runs one
  // handler at a time, so the actions need no lock.
  final ((status, payload), replayed) = await verifier.once<Answer>(caller.keyId, caller.idempotencyKey, () {
    try {
      return run(body, name);
    } on Refuse catch (r) {
      return (r.status, r.text);
    }
  });
  await send(req, status, payload, replay: replayed);
}

Future<void> main() async {
  final secret = Platform.environment['GAMEWARDEN_SIGNING_SECRET'] ?? '';
  final keyId = Platform.environment['KEY_ID'] ?? 'dev-1'; // the gateway's --key-id default
  if (secret.isEmpty) {
    stderr.writeln('set GAMEWARDEN_SIGNING_SECRET');
    exit(2);
  }
  final verifier = Verifier({keyId: secret});

  final addr = Platform.environment['BACKEND_ADDR'] ?? '127.0.0.1:9090';
  final i = addr.lastIndexOf(':');
  final server = await HttpServer.bind(addr.substring(0, i), int.parse(addr.substring(i + 1)));
  server.defaultResponseHeaders.clear(); // browser headers; this API answers the gateway only
  print('pet shop listening on ${server.address.address} ${server.port}');
  await for (final req in server) {
    serve(verifier, req)
        .catchError((Object e) {
          stderr.writeln('pet shop: ${req.method} ${req.uri}: $e');
          return send(req, 500, 'internal_error').catchError((_) {});
        })
        .whenComplete(() => stderr.writeln('pet shop: ${req.method} ${req.uri} ${req.response.statusCode}'));
  }
}
