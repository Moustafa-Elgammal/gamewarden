// A tiny test runner with no libraries: java exits nonzero on a failure.
//   javac -d /tmp/out SigVerify.java SigVerifyTest.java && java -cp /tmp/out SigVerifyTest
import java.nio.charset.StandardCharsets;
import java.nio.file.Files;
import java.nio.file.Path;
import java.util.HashMap;
import java.util.Map;
import java.util.function.Consumer;
import java.util.regex.Matcher;
import java.util.regex.Pattern;

public final class SigVerifyTest {
    static int failed = 0, total = 0;

    interface Body { void run() throws Exception; }

    static void check(String name, Body test) {
        total++;
        try { test.run(); System.out.println("ok   " + name); }
        catch (Throwable e) { failed++; System.out.println("FAIL " + name + ": " + e); }
    }

    static void must(boolean cond, String msg) { if (!cond) throw new AssertionError(msg); }

    static void mustReject(Body b) throws Exception {
        try { b.run(); } catch (SigVerify.Rejected e) { return; }
        throw new AssertionError("was accepted");
    }

    /** Reads the flat string and number fields of vector.json (enough for this file, no library). */
    static Map<String, String> readVector(Path p) throws Exception {
        String json = Files.readString(p);
        var out = new HashMap<String, String>();
        Matcher m = Pattern.compile("\"(\\w+)\":\\s*(?:\"((?:[^\"\\\\]|\\\\.)*)\"|(\\d+))").matcher(json);
        while (m.find()) {
            String s = m.group(2);
            out.put(m.group(1), s == null ? m.group(3) : s.replace("\\n", "\n").replace("\\\"", "\"").replace("\\\\", "\\"));
        }
        return out;
    }

    public static void main(String[] args) throws Exception {
        Map<String, String> v = readVector(Path.of(args.length > 0 ? args[0] : "../vector.json"));
        long ts = Long.parseLong(v.get("timestamp"));
        byte[] secret = v.get("secret").getBytes(StandardCharsets.UTF_8);
        byte[] body = v.get("body").getBytes(StandardCharsets.UTF_8);
        String keyId = v.get("key_id"), method = v.get("method"), path = v.get("path");

        java.util.function.Function<Consumer<Map<String, String>>, Map<String, String>> headers = change -> {
            var h = new HashMap<String, String>(Map.of(
                "X-AG-Key-Id", keyId, "X-AG-Timestamp", Long.toString(ts), "X-AG-Player", v.get("player"),
                "X-AG-Idempotency-Key", v.get("idempotency_key"), "X-AG-Signature", v.get("signature")));
            change.accept(h);
            return h;
        };
        java.util.function.LongFunction<SigVerify> verifier = now -> new SigVerify(Map.of(keyId, secret), () -> now);

        check("matches the published vector", () -> {
            must(SigVerify.signedString(ts, keyId, method, path, v.get("player"), v.get("idempotency_key"), body).equals(v.get("signed_string")), "signed string");
            must(SigVerify.sign(secret, ts, keyId, method, path, v.get("player"), v.get("idempotency_key"), body).equals(v.get("signature")), "signature");
        });
        check("accepts the vector", () ->
            must(verifier.apply(ts).check(method, path, headers.apply(h -> {}), body).player().equals("player-7"), "player"));

        byte[] tampered = v.get("body").replaceFirst("2", "9").getBytes(StandardCharsets.UTF_8);
        record Case(String name, Consumer<Map<String, String>> change, byte[] body, String path, long now) {}
        Case[] cases = {
            new Case("tampered signature", h -> h.put("X-AG-Signature", "0".repeat(64)), body, path, ts),
            new Case("short signature", h -> h.put("X-AG-Signature", "abcd"), body, path, ts),
            new Case("tampered player", h -> h.put("X-AG-Player", "mallory"), body, path, ts),
            new Case("tampered body", h -> {}, tampered, path, ts),
            new Case("tampered path", h -> {}, body, "/api/v1/pets/feed?src=other", ts),
            new Case("unknown key", h -> h.put("X-AG-Key-Id", "nope"), body, path, ts),
            new Case("missing header", h -> h.put("X-AG-Idempotency-Key", ""), body, path, ts),
            new Case("bad timestamp", h -> h.put("X-AG-Timestamp", "soon"), body, path, ts),
            new Case("six minutes late", h -> {}, body, path, ts + 360),
            new Case("six minutes early", h -> {}, body, path, ts - 360),
        };
        for (Case c : cases) {
            check("rejects " + c.name(), () -> mustReject(() -> verifier.apply(c.now()).check(method, c.path(), headers.apply(c.change()), c.body())));
        }

        check("a replayed idempotency key returns the stored result", () -> {
            var sv = verifier.apply(ts);
            int[] calls = {0};
            var first = sv.once(keyId, v.get("idempotency_key"), () -> ++calls[0]);
            var second = sv.once(keyId, v.get("idempotency_key"), () -> ++calls[0]);
            must(first.value() == 1 && !first.replayed(), "first runs");
            must(second.value() == 1 && second.replayed(), "second is the stored answer");
            must(calls[0] == 1, "ran once");
        });
        check("a failed action can be retried", () -> {
            var sv = verifier.apply(ts);
            try {
                sv.once("k", "i1", () -> { throw new IllegalStateException("backend down"); });
                throw new AssertionError("no error");
            } catch (IllegalStateException expected) { }
            var r = sv.once("k", "i1", () -> "ok");
            must(r.value().equals("ok") && !r.replayed(), "the retry runs");
        });

        System.out.println(failed == 0 ? "\nALL " + total + " TESTS PASSED" : "\n" + failed + " of " + total + " FAILED");
        System.exit(failed == 0 ? 0 : 1);
    }
}
