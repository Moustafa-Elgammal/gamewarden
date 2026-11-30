// Verify the gateway's signed calls. Java 21 standard library only. Copy this into your backend.
//
//   var v = new SigVerify(Map.of("dev-1", "dev-secret".getBytes(UTF_8)));
//   SigVerify.Caller c = v.check(method, pathAndQuery, headers, bodyBytes); // throws Rejected
//   SigVerify.Once<R> r = v.once(c.keyId(), c.idempotencyKey(), () -> doTheAction());
import java.nio.charset.StandardCharsets;
import java.security.InvalidKeyException;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.util.HexFormat;
import java.util.Locale;
import java.util.Map;
import java.util.concurrent.CompletableFuture;
import java.util.concurrent.ConcurrentHashMap;
import java.util.concurrent.ExecutionException;
import java.util.concurrent.Callable;
import java.util.function.LongSupplier;
import javax.crypto.Mac;
import javax.crypto.spec.SecretKeySpec;

public final class SigVerify {
    public static final long MAX_SKEW = 300; // seconds, both directions
    static final String[] REQUIRED = {"x-ag-key-id", "x-ag-timestamp", "x-ag-player", "x-ag-idempotency-key", "x-ag-signature"};

    /** The request is not from the gateway. Answer 401 and say nothing more. */
    public static final class Rejected extends Exception {
        public Rejected(String why) { super(why); }
    }

    /** Who sent the call. The player is authenticated once check() returns. */
    public record Caller(String player, String keyId, String idempotencyKey) {}

    /** An action's result, and whether it is the stored answer to a repeated key. */
    public record Once<R>(R value, boolean replayed) {}

    record Entry(long expires, CompletableFuture<Object> result) {}

    private final Map<String, byte[]> secrets; // key id -> secret. Keep two during a rotation.
    private final LongSupplier now;             // unix seconds
    private final ConcurrentHashMap<String, Entry> results = new ConcurrentHashMap<>();

    public SigVerify(Map<String, byte[]> secrets) { this(secrets, () -> System.currentTimeMillis() / 1000); }

    public SigVerify(Map<String, byte[]> secrets, LongSupplier now) {
        this.secrets = Map.copyOf(secrets);
        this.now = now;
    }

    public static String signedString(long ts, String keyId, String method, String path, String player, String idem, byte[] body) {
        try {
            String digest = HexFormat.of().formatHex(MessageDigest.getInstance("SHA-256").digest(body));
            return String.join("\n", "v1", Long.toString(ts), keyId, method.toUpperCase(Locale.ROOT), path, player, idem, digest);
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e); // every JVM has SHA-256
        }
    }

    public static String sign(byte[] secret, long ts, String keyId, String method, String path, String player, String idem, byte[] body) {
        try {
            Mac mac = Mac.getInstance("HmacSHA256");
            mac.init(new SecretKeySpec(secret, "HmacSHA256"));
            byte[] sum = mac.doFinal(signedString(ts, keyId, method, path, player, idem, body).getBytes(StandardCharsets.UTF_8));
            return HexFormat.of().formatHex(sum);
        } catch (NoSuchAlgorithmException | InvalidKeyException e) {
            throw new IllegalStateException(e);
        }
    }

    /** Checks one request. Header names are matched without case. */
    public Caller check(String method, String path, Map<String, String> headers, byte[] body) throws Rejected {
        var h = new java.util.HashMap<String, String>();
        headers.forEach((k, v) -> h.put(k.toLowerCase(Locale.ROOT), v == null ? "" : v));
        for (String name : REQUIRED) {
            if (h.getOrDefault(name, "").isEmpty()) throw new Rejected("missing header");
        }
        long ts;
        if (!h.get("x-ag-timestamp").matches("\\d{1,18}")) throw new Rejected("bad timestamp");
        ts = Long.parseLong(h.get("x-ag-timestamp"));
        if (Math.abs(now.getAsLong() - ts) > MAX_SKEW) throw new Rejected("timestamp outside the allowed skew");
        byte[] secret = secrets.get(h.get("x-ag-key-id"));
        if (secret == null) throw new Rejected("unknown key");
        String want = sign(secret, ts, h.get("x-ag-key-id"), method, path, h.get("x-ag-player"), h.get("x-ag-idempotency-key"), body);
        // Constant time: String.equals would leak how many leading characters matched.
        if (!MessageDigest.isEqual(want.getBytes(StandardCharsets.UTF_8), h.get("x-ag-signature").getBytes(StandardCharsets.UTF_8))) {
            throw new Rejected("signature mismatch");
        }
        return new Caller(h.get("x-ag-player"), h.get("x-ag-key-id"), h.get("x-ag-idempotency-key"));
    }

    /**
     * Runs action once per idempotency key. A repeat, even one that arrives while the first is
     * still running, gets the stored answer. Call it only after check() succeeded: the key is
     * trusted only once it is signed.
     */
    @SuppressWarnings("unchecked")
    public <R> Once<R> once(String keyId, String idem, Callable<R> action) throws Exception {
        String k = keyId + "/" + idem;
        long t = now.getAsLong();
        results.entrySet().removeIf(e -> t > e.getValue().expires() && e.getValue().result().isDone());
        var mine = new Entry(t + 2 * MAX_SKEW, new CompletableFuture<>());
        Entry hit = results.putIfAbsent(k, mine);
        if (hit != null) {
            try {
                return new Once<>((R) hit.result().get(), true);
            } catch (ExecutionException e) {
                throw (e.getCause() instanceof Exception c) ? c : e;
            }
        }
        try {
            R value = action.call();
            mine.result().complete(value);
            return new Once<>(value, false);
        } catch (Exception e) {
            results.remove(k, mine); // it did not finish: let a retry run
            mine.result().completeExceptionally(e);
            throw e;
        }
    }
}
