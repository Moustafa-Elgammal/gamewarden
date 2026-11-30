<?php
// A tiny test runner with no libraries: php exits nonzero on a failure.
//   php test.php
declare(strict_types=1);

require __DIR__ . '/SigVerify.php';

$V = json_decode(file_get_contents(__DIR__ . '/../vector.json'), true, 8, JSON_THROW_ON_ERROR);
$failed = 0;
$total = 0;

function check(string $name, callable $test): void
{
    global $failed, $total;
    $total++;
    try {
        $test();
        echo "ok   $name\n";
    } catch (Throwable $e) {
        $failed++;
        echo "FAIL $name: " . $e->getMessage() . "\n";
    }
}

function must(bool $cond, string $msg = 'assertion failed'): void
{
    if (!$cond) {
        throw new RuntimeException($msg);
    }
}

function mustReject(callable $f): void
{
    try {
        $f();
    } catch (Rejected) {
        return;
    }
    throw new RuntimeException('was accepted');
}

$headers = static fn (array $over = []): array => array_merge([
    'X-AG-Key-Id' => $V['key_id'], 'X-AG-Timestamp' => (string) $V['timestamp'], 'X-AG-Player' => $V['player'],
    'X-AG-Idempotency-Key' => $V['idempotency_key'], 'X-AG-Signature' => $V['signature'],
], $over);
$verifier = static fn (?int $now = null): SigVerify => new SigVerify([$V['key_id'] => $V['secret']], new MemoryStore(), static fn (): int => $now ?? $V['timestamp']);
$ts = $V['timestamp'];

check('matches the published vector', function () use ($V, $ts) {
    must(SigVerify::signedString($ts, $V['key_id'], $V['method'], $V['path'], $V['player'], $V['idempotency_key'], $V['body']) === $V['signed_string'], 'signed string');
    must(SigVerify::sign($V['secret'], $ts, $V['key_id'], $V['method'], $V['path'], $V['player'], $V['idempotency_key'], $V['body']) === $V['signature'], 'signature');
});
check('accepts the vector', function () use ($V, $verifier, $headers) {
    must($verifier()->check($V['method'], $V['path'], $headers(), $V['body'])['player'] === 'player-7');
});
check('header names match without case', function () use ($V, $verifier, $headers) {
    $lower = array_change_key_case($headers(), CASE_LOWER);
    must($verifier()->check($V['method'], $V['path'], $lower, $V['body'])['player'] === 'player-7');
});

$tampered = preg_replace('/2/', '9', $V['body'], 1);
$cases = [
    ['tampered signature', ['X-AG-Signature' => str_repeat('0', 64)], $V['body'], $V['path'], $ts],
    ['short signature', ['X-AG-Signature' => 'abcd'], $V['body'], $V['path'], $ts],
    ['tampered player', ['X-AG-Player' => 'mallory'], $V['body'], $V['path'], $ts],
    ['tampered body', [], $tampered, $V['path'], $ts],
    ['tampered path', [], $V['body'], '/api/v1/pets/feed?src=other', $ts],
    ['unknown key', ['X-AG-Key-Id' => 'nope'], $V['body'], $V['path'], $ts],
    ['missing header', ['X-AG-Idempotency-Key' => ''], $V['body'], $V['path'], $ts],
    ['bad timestamp', ['X-AG-Timestamp' => 'soon'], $V['body'], $V['path'], $ts],
    ['six minutes late', [], $V['body'], $V['path'], $ts + 360],
    ['six minutes early', [], $V['body'], $V['path'], $ts - 360],
];
foreach ($cases as [$name, $over, $body, $path, $now]) {
    check("rejects $name", function () use ($V, $verifier, $headers, $over, $body, $path, $now) {
        mustReject(fn () => $verifier($now)->check($V['method'], $path, $headers($over), $body));
    });
}

check('a replayed idempotency key returns the stored result', function () use ($V, $verifier) {
    $v = $verifier();
    $calls = 0;
    $action = function () use (&$calls) { return ['run' => ++$calls]; };
    must($v->once($V['key_id'], $V['idempotency_key'], $action) === [['run' => 1], false], 'first runs');
    must($v->once($V['key_id'], $V['idempotency_key'], $action) === [['run' => 1], true], 'second is the stored answer');
    must($calls === 1, 'ran once');
});
check('a failed action can be retried', function () use ($verifier) {
    $v = $verifier();
    try {
        $v->once('k', 'i1', function () { throw new RuntimeException('backend down'); });
        must(false, 'no error');
    } catch (RuntimeException $e) {
        must($e->getMessage() === 'backend down', 'the action error comes through');
    }
    must($v->once('k', 'i1', fn () => 'ok') === ['ok', false], 'the retry runs');
});

echo $failed === 0 ? "\nALL $total TESTS PASSED\n" : "\n$failed of $total FAILED\n";
exit($failed === 0 ? 0 : 1);
