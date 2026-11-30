<?php
// Verify the gateway's signed calls. PHP 8.2+ standard library only. Copy this into your backend.
//
//   $v = new SigVerify(['dev-1' => 'dev-secret'], $store);
//   $caller = $v->check($_SERVER['REQUEST_METHOD'], $_SERVER['REQUEST_URI'], getallheaders(), file_get_contents('php://input'));
//   [$result, $replayed] = $v->once($caller['key_id'], $caller['idempotency_key'], fn () => doTheAction());
//
// PHP usually starts fresh for every request, so stored answers for repeated idempotency keys
// must live outside the process: implement IdempotencyStore with your database, Redis or APCu.
// MemoryStore is for tests and long-running servers only.

declare(strict_types=1);

/** The request is not from the gateway. Answer 401 and say nothing more. */
final class Rejected extends Exception {}

/** Where stored answers live. claim() must be atomic: only one caller may get true for a key. */
interface IdempotencyStore
{
    /** Takes the key for this request, or returns false if another request already has it. */
    public function claim(string $key, int $ttl): bool;
    /** The stored answer, or null while the first request still runs. */
    public function get(string $key): ?array;
    public function put(string $key, array $answer, int $ttl): void;
    /** Frees a key whose action failed, so a retry can run. */
    public function release(string $key): void;
}

final class MemoryStore implements IdempotencyStore
{
    private array $claims = [];
    private array $answers = [];

    public function claim(string $key, int $ttl): bool
    {
        if (isset($this->claims[$key])) {
            return false;
        }
        $this->claims[$key] = true;
        return true;
    }

    public function get(string $key): ?array { return $this->answers[$key] ?? null; }

    public function put(string $key, array $answer, int $ttl): void { $this->answers[$key] = $answer; }

    public function release(string $key): void { unset($this->claims[$key], $this->answers[$key]); }
}

final class SigVerify
{
    public const MAX_SKEW = 300; // seconds, both directions
    private const REQUIRED = ['x-ag-key-id', 'x-ag-timestamp', 'x-ag-player', 'x-ag-idempotency-key', 'x-ag-signature'];

    /** @var callable(): int */
    private $now;

    /**
     * @param array<string,string> $secrets key id => secret. Keep two during a rotation.
     */
    public function __construct(private array $secrets, private IdempotencyStore $store = new MemoryStore(), ?callable $now = null)
    {
        $this->now = $now ?? static fn (): int => time();
    }

    public static function signedString(int $ts, string $keyId, string $method, string $path, string $player, string $idem, string $body): string
    {
        return implode("\n", ['v1', (string) $ts, $keyId, strtoupper($method), $path, $player, $idem, hash('sha256', $body)]);
    }

    public static function sign(string $secret, int $ts, string $keyId, string $method, string $path, string $player, string $idem, string $body): string
    {
        return hash_hmac('sha256', self::signedString($ts, $keyId, $method, $path, $player, $idem, $body), $secret);
    }

    /**
     * Checks one request. $path is the path and query exactly as sent. Header names are matched
     * without case.
     *
     * @return array{player:string,key_id:string,idempotency_key:string}
     * @throws Rejected
     */
    public function check(string $method, string $path, array $headers, string $body): array
    {
        $h = [];
        foreach ($headers as $k => $v) {
            $h[strtolower((string) $k)] = is_array($v) ? (string) ($v[0] ?? '') : (string) $v;
        }
        foreach (self::REQUIRED as $name) {
            if (($h[$name] ?? '') === '') {
                throw new Rejected('missing header');
            }
        }
        if (!preg_match('/^\d{1,18}$/', $h['x-ag-timestamp'])) {
            throw new Rejected('bad timestamp');
        }
        $ts = (int) $h['x-ag-timestamp'];
        if (abs(($this->now)() - $ts) > self::MAX_SKEW) {
            throw new Rejected('timestamp outside the allowed skew');
        }
        $secret = $this->secrets[$h['x-ag-key-id']] ?? null;
        if ($secret === null) {
            throw new Rejected('unknown key');
        }
        $want = self::sign($secret, $ts, $h['x-ag-key-id'], $method, $path, $h['x-ag-player'], $h['x-ag-idempotency-key'], $body);
        // Constant time: === would leak how many leading characters matched.
        if (!hash_equals($want, $h['x-ag-signature'])) {
            throw new Rejected('signature mismatch');
        }
        return ['player' => $h['x-ag-player'], 'key_id' => $h['x-ag-key-id'], 'idempotency_key' => $h['x-ag-idempotency-key']];
    }

    /**
     * Runs $action once per idempotency key. A repeat gets the stored answer and true. A repeat
     * that arrives while the first still runs gets null: answer 409 so the gateway retries later.
     * Call it only after check() succeeded: the key is trusted only once it is signed.
     *
     * @return array{0:mixed,1:bool}
     */
    public function once(string $keyId, string $idem, callable $action): array
    {
        $key = $keyId . '/' . $idem;
        $ttl = 2 * self::MAX_SKEW;
        if (!$this->store->claim($key, $ttl)) {
            $stored = $this->store->get($key);
            return [$stored === null ? null : $stored['value'], true];
        }
        try {
            $value = $action();
        } catch (Throwable $e) {
            $this->store->release($key); // it did not finish: let a retry run
            throw $e;
        }
        $this->store->put($key, ['value' => $value], $ttl);
        return [$value, false];
    }
}
