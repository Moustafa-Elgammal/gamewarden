<?php
// A toy pet shop REST API that accepts the gateway's signed calls. PHP 8.4 with PDO SQLite, no
// packages. Run it with PHP's built-in web server:  php -S 127.0.0.1:9090 server.php
//
// The same API as examples/pet-backend-go and examples/pet-backend-python. It uses
// examples/signing/php/SigVerify.php to check the signature. PHP starts fresh for every request,
// so the shop and the stored answers for repeated idempotency keys live in SQLite.

declare(strict_types=1);

require __DIR__ . '/SigVerify.php';

/** An expected 4xx. The gateway shows the text to the agent: a code and a hint. */
final class Refuse extends Exception
{
    public function __construct(public readonly int $status, string $text)
    {
        parent::__construct($text);
    }
}

/** Stored answers in SQLite. claim() is atomic: the key is the table's primary key. */
final class SqliteStore implements IdempotencyStore
{
    public function __construct(private PDO $db) {}

    public function claim(string $key, int $ttl): bool
    {
        $this->db->prepare('DELETE FROM idem WHERE key = ? AND expires < ? AND answer IS NOT NULL')->execute([$key, time()]);
        $st = $this->db->prepare('INSERT OR IGNORE INTO idem (key, expires) VALUES (?, ?)');
        $st->execute([$key, time() + $ttl]);
        return $st->rowCount() === 1;
    }

    public function get(string $key): ?array
    {
        $st = $this->db->prepare('SELECT answer FROM idem WHERE key = ?');
        $st->execute([$key]);
        $answer = $st->fetchColumn();
        return is_string($answer) ? json_decode($answer, true, 16, JSON_THROW_ON_ERROR) : null;
    }

    public function put(string $key, array $answer, int $ttl): void
    {
        $this->db->prepare('UPDATE idem SET answer = ?, expires = ? WHERE key = ?')
            ->execute([json_encode($answer, JSON_THROW_ON_ERROR), time() + $ttl, $key]);
    }

    public function release(string $key): void
    {
        $this->db->prepare('DELETE FROM idem WHERE key = ?')->execute([$key]);
    }
}

function open_db(): PDO
{
    $db = new PDO('sqlite:' . (getenv('PET_DB') ?: '/tmp/petshop.sqlite'));
    $db->setAttribute(PDO::ATTR_ERRMODE, PDO::ERRMODE_EXCEPTION);
    $db->exec('PRAGMA busy_timeout = 5000');
    $db->exec('CREATE TABLE IF NOT EXISTS shop (id INTEGER PRIMARY KEY CHECK (id = 1), coins INTEGER NOT NULL)');
    $db->exec('CREATE TABLE IF NOT EXISTS pets (name TEXT PRIMARY KEY, species TEXT NOT NULL, hunger INTEGER NOT NULL, seq INTEGER NOT NULL)');
    $db->exec('CREATE TABLE IF NOT EXISTS idem (key TEXT PRIMARY KEY, expires INTEGER NOT NULL, answer TEXT)');
    $db->exec("INSERT OR IGNORE INTO shop (id, coins) VALUES (1, 100)");
    $db->exec("INSERT OR IGNORE INTO pets (name, species, hunger, seq) VALUES ('rex', 'dog', 80, 1)");
    return $db;
}

function coins(PDO $db): int
{
    return (int) $db->query('SELECT coins FROM shop WHERE id = 1')->fetchColumn();
}

function pet(PDO $db, string $name): ?array
{
    $st = $db->prepare('SELECT name, species, hunger FROM pets WHERE name = ?');
    $st->execute([$name]);
    $row = $st->fetch(PDO::FETCH_ASSOC);
    return $row === false ? null : ['name' => $row['name'], 'species' => $row['species'], 'hunger' => (int) $row['hunger']];
}

function body_object(string $body, string $hint): array
{
    $data = json_decode($body, true, 8);
    if (!is_array($data) || array_is_list($data) && $data !== []) {
        throw new Refuse(400, $hint);
    }
    return $data;
}

function shop(PDO $db): array
{
    $names = $db->query('SELECT name FROM pets ORDER BY seq')->fetchAll(PDO::FETCH_COLUMN);
    return [200, ['coins' => coins($db), 'pets' => $names]];
}

function get_pet(PDO $db, string $name): array
{
    $pet = pet($db, $name) ?? throw new Refuse(404, 'no_such_pet: you do not own that pet');
    return [200, $pet];
}

function feed(PDO $db, string $body): array
{
    $hint = 'bad_request: send pet, food and amount';
    $data = body_object($body, $hint);
    $name = $data['pet'] ?? null;
    $food = $data['food'] ?? null;
    $amount = $data['amount'] ?? null;
    if (!is_string($name) || !is_string($food) || !is_int($amount)) {
        throw new Refuse(400, $hint);
    }
    $price = ['kibble' => 1, 'fish' => 2][$food] ?? null;
    if ($price === null || $amount < 1) {
        throw new Refuse(400, 'bad_request: food must be kibble or fish');
    }
    $pet = pet($db, $name) ?? throw new Refuse(404, 'no_such_pet: you do not own that pet');
    $cost = $price * $amount;
    $coins = coins($db);
    if ($coins < $cost) {
        throw new Refuse(422, "not_enough_coins: need $cost, have $coins");
    }
    $hunger = max(0, $pet['hunger'] - 10 * $amount);
    $db->prepare('UPDATE shop SET coins = ? WHERE id = 1')->execute([$coins - $cost]);
    $db->prepare('UPDATE pets SET hunger = ? WHERE name = ?')->execute([$hunger, $name]);
    return [200, ['pet' => $name, 'hunger' => $hunger, 'coins' => $coins - $cost]];
}

function adopt(PDO $db, string $body): array
{
    $hint = 'bad_request: send name and species';
    $data = body_object($body, $hint);
    $name = $data['name'] ?? null;
    $species = $data['species'] ?? null;
    if (!is_string($name) || !is_string($species) || $name === '' || $species === '') {
        throw new Refuse(400, $hint);
    }
    if (pet($db, $name) !== null) {
        throw new Refuse(409, 'name_taken: pick another name');
    }
    $coins = coins($db);
    if ($coins < 50) {
        throw new Refuse(422, "not_enough_coins: need 50, have $coins");
    }
    $db->prepare('UPDATE shop SET coins = ? WHERE id = 1')->execute([$coins - 50]);
    $db->prepare('INSERT INTO pets (name, species, hunger, seq) VALUES (?, ?, 50, (SELECT COALESCE(MAX(seq), 0) + 1 FROM pets))')
        ->execute([$name, $species]);
    return [201, ['adopted' => $name, 'coins' => $coins - 50]];
}

/** Refusals are short plain text, results are JSON. */
function send(int $status, string|array $payload, bool $replay = false): void
{
    $text = is_string($payload);
    http_response_code($status);
    header('Content-Type: ' . ($text ? 'text/plain; charset=utf-8' : 'application/json'));
    if ($replay) {
        header('X-Idempotent-Replay: true');
    }
    echo $text ? $payload : json_encode($payload, JSON_UNESCAPED_SLASHES | JSON_THROW_ON_ERROR);
}

$secret = getenv('GAMEWARDEN_SIGNING_SECRET') ?: '';
$keyId = getenv('KEY_ID') ?: 'dev-1'; // the gateway's --key-id default
if ($secret === '') {
    error_log('pet shop: set GAMEWARDEN_SIGNING_SECRET');
    send(500, 'internal_error');
    return;
}

$method = $_SERVER['REQUEST_METHOD'];
$rawPath = $_SERVER['REQUEST_URI']; // the path and query exactly as sent
$body = file_get_contents('php://input', false, null, 0, 1 << 20) ?: '';

$db = open_db();
$verifier = new SigVerify([$keyId => $secret], new SqliteStore($db));

try {
    // 1. signature and timestamp, over the path exactly as sent (query included)
    $caller = $verifier->check($method, $rawPath, getallheaders(), $body);
} catch (Rejected) {
    send(401, 'unauthorized'); // say nothing about why
    return;
}

$path = strtok($rawPath, '?');
$route = match ("$method $path") {
    'GET /api/v1/shop' => fn () => shop($db),
    'POST /api/v1/pets/feed' => fn () => feed($db, $body),
    'POST /api/v1/pets/adopt' => fn () => adopt($db, $body),
    default => $method === 'GET' && str_starts_with($path, '/api/v1/pets/')
        ? fn () => get_pet($db, substr($path, strrpos($path, '/') + 1))
        : null,
};
if ($route === null) {
    send(404, 'not_found');
    return;
}

// 2. run the action once per idempotency key; a repeat gets the stored answer. The action runs in
// one transaction, so a failure leaves the shop as it was.
[$answer, $replayed] = $verifier->once($caller['key_id'], $caller['idempotency_key'], function () use ($db, $route) {
    $db->exec('BEGIN IMMEDIATE');
    try {
        $answer = $route();
        $db->exec('COMMIT');
        return $answer;
    } catch (Refuse $r) {
        $db->exec('ROLLBACK');
        return [$r->status, $r->getMessage()];
    } catch (Throwable $e) {
        $db->exec('ROLLBACK');
        throw $e;
    }
});
if ($answer === null) {
    send(409, 'in_progress: the same call is still running, try again shortly');
    return;
}
send($answer[0], $answer[1], $replayed);
