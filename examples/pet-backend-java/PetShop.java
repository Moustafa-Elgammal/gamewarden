// A toy pet shop REST API that accepts the gateway's signed calls. Java 21 standard library only.
//
// The same API as examples/pet-backend-go and examples/pet-backend-python. It uses
// examples/signing/java/SigVerify.java to check the signature and to make a repeated idempotency
// key return the stored answer.
import com.sun.net.httpserver.HttpExchange;
import com.sun.net.httpserver.HttpServer;
import java.io.IOException;
import java.io.InputStream;
import java.net.InetSocketAddress;
import java.nio.charset.StandardCharsets;
import java.util.ArrayList;
import java.util.HashMap;
import java.util.LinkedHashMap;
import java.util.List;
import java.util.Map;
import java.util.concurrent.Executors;

public final class PetShop {
    static final int MAX_BODY = 1 << 20;

    /** An expected 4xx. The gateway shows the text to the agent: a code and a hint. */
    static final class Refuse extends Exception {
        final int status;
        Refuse(int status, String text) { super(text); this.status = status; }
    }

    /** A status and either a plain text refusal or a JSON result. */
    record Answer(int status, String body, boolean json) {}

    static final class Pet {
        final String name, species;
        int hunger;
        Pet(String name, String species, int hunger) { this.name = name; this.species = species; this.hunger = hunger; }
        String json() { return "{\"name\":" + str(name) + ",\"species\":" + str(species) + ",\"hunger\":" + hunger + "}"; }
    }

    static final Object lock = new Object();
    static int coins = 100;
    static final Map<String, Pet> pets = new LinkedHashMap<>(Map.of("rex", new Pet("rex", "dog", 80)));

    static Answer shop() {
        var names = new ArrayList<String>();
        for (String n : pets.keySet()) names.add(str(n));
        return new Answer(200, "{\"coins\":" + coins + ",\"pets\":[" + String.join(",", names) + "]}", true);
    }

    static Answer getPet(String name) throws Refuse {
        Pet pet = pets.get(name);
        if (pet == null) throw new Refuse(404, "no_such_pet: you do not own that pet");
        return new Answer(200, pet.json(), true);
    }

    static Answer feed(byte[] body) throws Refuse {
        String hint = "bad_request: send pet, food and amount";
        Map<String, Object> data = parseObject(body, hint);
        if (!(data.get("pet") instanceof String petName) || !(data.get("food") instanceof String food)
                || !(data.get("amount") instanceof Long amount)) {
            throw new Refuse(400, hint);
        }
        Integer price = Map.of("kibble", 1, "fish", 2).get(food);
        if (price == null || amount < 1) throw new Refuse(400, "bad_request: food must be kibble or fish");
        Pet pet = pets.get(petName);
        if (pet == null) throw new Refuse(404, "no_such_pet: you do not own that pet");
        long cost = price * amount;
        if (coins < cost) throw new Refuse(422, "not_enough_coins: need " + cost + ", have " + coins);
        coins -= (int) cost;
        pet.hunger = (int) Math.max(0, pet.hunger - 10 * amount);
        return new Answer(200, "{\"pet\":" + str(pet.name) + ",\"hunger\":" + pet.hunger + ",\"coins\":" + coins + "}", true);
    }

    static Answer adopt(byte[] body) throws Refuse {
        String hint = "bad_request: send name and species";
        Map<String, Object> data = parseObject(body, hint);
        if (!(data.get("name") instanceof String name) || !(data.get("species") instanceof String species)
                || name.isEmpty() || species.isEmpty()) {
            throw new Refuse(400, hint);
        }
        if (pets.containsKey(name)) throw new Refuse(409, "name_taken: pick another name");
        if (coins < 50) throw new Refuse(422, "not_enough_coins: need 50, have " + coins);
        coins -= 50;
        pets.put(name, new Pet(name, species, 50));
        return new Answer(201, "{\"adopted\":" + str(name) + ",\"coins\":" + coins + "}", true);
    }

    static void handle(HttpExchange ex, SigVerify verifier) throws IOException {
        String method = ex.getRequestMethod();
        String rawPath = ex.getRequestURI().getRawPath();
        String query = ex.getRequestURI().getRawQuery();
        String pathAndQuery = query == null ? rawPath : rawPath + "?" + query; // exactly as sent
        byte[] body = readBody(ex.getRequestBody());
        if (body == null) { send(ex, new Answer(413, "too_large", false), false); return; }

        var headers = new HashMap<String, String>();
        ex.getRequestHeaders().forEach((k, v) -> headers.put(k, v.isEmpty() ? "" : v.get(0)));
        SigVerify.Caller caller;
        try {
            // 1. signature and timestamp, over the path exactly as sent (query included)
            caller = verifier.check(method, pathAndQuery, headers, body);
        } catch (SigVerify.Rejected e) {
            send(ex, new Answer(401, "unauthorized", false), false); // say nothing about why
            return;
        }

        Route route = switch (method + " " + rawPath) {
            case "GET /api/v1/shop" -> PetShop::shop;
            case "POST /api/v1/pets/feed" -> () -> feed(body);
            case "POST /api/v1/pets/adopt" -> () -> adopt(body);
            default -> method.equals("GET") && rawPath.startsWith("/api/v1/pets/")
                    ? () -> getPet(rawPath.substring(rawPath.lastIndexOf('/') + 1))
                    : null;
        };
        if (route == null) { send(ex, new Answer(404, "not_found", false), false); return; }

        // 2. run the action once per idempotency key; a repeat gets the stored answer
        try {
            SigVerify.Once<Answer> r = verifier.once(caller.keyId(), caller.idempotencyKey(), () -> {
                synchronized (lock) {
                    try { return route.run(); }
                    catch (Refuse e) { return new Answer(e.status, e.getMessage(), false); }
                }
            });
            send(ex, r.value(), r.replayed());
        } catch (Exception e) {
            System.err.println("pet shop: " + e.getClass().getSimpleName());
            send(ex, new Answer(500, "internal_error", false), false);
        }
    }

    interface Route { Answer run() throws Refuse; }

    static void send(HttpExchange ex, Answer a, boolean replay) throws IOException {
        byte[] data = a.body().getBytes(StandardCharsets.UTF_8);
        ex.getResponseHeaders().set("Content-Type", a.json() ? "application/json" : "text/plain; charset=utf-8");
        if (replay) ex.getResponseHeaders().set("X-Idempotent-Replay", "true");
        ex.sendResponseHeaders(a.status(), data.length);
        try (var out = ex.getResponseBody()) { out.write(data); }
    }

    static byte[] readBody(InputStream in) throws IOException {
        byte[] data = in.readNBytes(MAX_BODY + 1);
        return data.length > MAX_BODY ? null : data;
    }

    static String str(String s) {
        var b = new StringBuilder("\"");
        for (char c : s.toCharArray()) {
            switch (c) {
                case '"' -> b.append("\\\"");
                case '\\' -> b.append("\\\\");
                default -> { if (c < 0x20) b.append(String.format("\\u%04x", (int) c)); else b.append(c); }
            }
        }
        return b.append('"').toString();
    }

    /**
     * Reads a flat JSON object of strings, whole numbers, booleans and null: enough for this API,
     * with no library. Anything else is a 400 with the hint.
     */
    static Map<String, Object> parseObject(byte[] body, String hint) throws Refuse {
        var p = new Parser(new String(body, StandardCharsets.UTF_8), hint);
        Map<String, Object> out = p.object();
        p.ws();
        if (p.i != p.s.length()) throw new Refuse(400, hint);
        return out;
    }

    static final class Parser {
        final String s, hint;
        int i;
        Parser(String s, String hint) { this.s = s; this.hint = hint; }

        Refuse bad() { return new Refuse(400, hint); }
        void ws() { while (i < s.length() && " \t\r\n".indexOf(s.charAt(i)) >= 0) i++; }
        void expect(char c) throws Refuse { ws(); if (i >= s.length() || s.charAt(i) != c) throw bad(); i++; }

        Map<String, Object> object() throws Refuse {
            var m = new HashMap<String, Object>();
            expect('{');
            ws();
            if (i < s.length() && s.charAt(i) == '}') { i++; return m; }
            while (true) {
                ws();
                String k = string();
                expect(':');
                m.put(k, value());
                ws();
                if (i < s.length() && s.charAt(i) == ',') { i++; continue; }
                expect('}');
                return m;
            }
        }

        Object value() throws Refuse {
            ws();
            if (i >= s.length()) throw bad();
            char c = s.charAt(i);
            if (c == '"') return string();
            for (String lit : List.of("true", "false", "null")) {
                if (s.startsWith(lit, i)) { i += lit.length(); return lit.equals("null") ? null : Boolean.valueOf(lit); }
            }
            int start = i;
            if (c == '-') i++;
            while (i < s.length() && Character.isDigit(s.charAt(i))) i++;
            if (i == start || (i == start + 1 && c == '-') || i - start > 18) throw bad(); // whole numbers only
            if (i < s.length() && ".eE".indexOf(s.charAt(i)) >= 0) throw bad();
            return Long.parseLong(s.substring(start, i));
        }

        String string() throws Refuse {
            if (i >= s.length() || s.charAt(i) != '"') throw bad();
            i++;
            var b = new StringBuilder();
            while (i < s.length()) {
                char c = s.charAt(i++);
                if (c == '"') return b.toString();
                if (c != '\\') { b.append(c); continue; }
                if (i >= s.length()) throw bad();
                char e = s.charAt(i++);
                switch (e) {
                    case '"', '\\', '/' -> b.append(e);
                    case 'b' -> b.append('\b');
                    case 'f' -> b.append('\f');
                    case 'n' -> b.append('\n');
                    case 'r' -> b.append('\r');
                    case 't' -> b.append('\t');
                    case 'u' -> {
                        if (i + 4 > s.length()) throw bad();
                        try { b.append((char) Integer.parseInt(s.substring(i, i + 4), 16)); }
                        catch (NumberFormatException x) { throw bad(); }
                        i += 4;
                    }
                    default -> throw bad();
                }
            }
            throw bad();
        }
    }

    public static void main(String[] args) throws IOException {
        String secret = System.getenv().getOrDefault("GAMEWARDEN_SIGNING_SECRET", "");
        String keyId = System.getenv().getOrDefault("KEY_ID", "dev-1"); // the gateway's --key-id default
        if (secret.isEmpty()) { System.err.println("set GAMEWARDEN_SIGNING_SECRET"); System.exit(1); }
        var verifier = new SigVerify(Map.of(keyId, secret.getBytes(StandardCharsets.UTF_8)));

        String addr = System.getenv().getOrDefault("BACKEND_ADDR", "127.0.0.1:9090");
        int cut = addr.lastIndexOf(':');
        var server = HttpServer.create(new InetSocketAddress(addr.substring(0, cut), Integer.parseInt(addr.substring(cut + 1))), 0);
        server.createContext("/", ex -> {
            try { handle(ex, verifier); } finally { ex.close(); }
        });
        server.setExecutor(Executors.newFixedThreadPool(8));
        server.start();
        System.out.println("pet shop listening on " + addr);
    }
}
