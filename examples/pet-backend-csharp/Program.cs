// A toy pet shop REST API that accepts the gateway's signed calls. ASP.NET Core minimal API,
// .NET 8 standard library only.
//
// The same API as examples/pet-backend-go and examples/pet-backend-python. It uses
// examples/signing/csharp/SigVerify.cs to check the signature and to make a repeated idempotency
// key return the stored answer.
using System.Text;
using System.Text.Json;
using Microsoft.AspNetCore.Http.Features;

const int MaxBody = 1 << 20;

var secret = Environment.GetEnvironmentVariable("GAMEWARDEN_SIGNING_SECRET") ?? "";
var keyId = Environment.GetEnvironmentVariable("KEY_ID") is { Length: > 0 } k ? k : "dev-1"; // the gateway's --key-id default
if (secret == "")
{
    Console.Error.WriteLine("set GAMEWARDEN_SIGNING_SECRET");
    return 1;
}

var verifier = new Verifier(new() { [keyId] = Encoding.UTF8.GetBytes(secret) });
var shop = new Shop();

var builder = WebApplication.CreateSlimBuilder(args);
builder.Logging.ClearProviders();
builder.WebHost.ConfigureKestrel(o =>
{
    o.AddServerHeader = false;
    o.Limits.MaxRequestBodySize = MaxBody;
});
var app = builder.Build();
var addr = Environment.GetEnvironmentVariable("BACKEND_ADDR") is { Length: > 0 } a ? a : "127.0.0.1:9090";
app.Urls.Clear();
app.Urls.Add($"http://{addr}");

app.Run(async ctx =>
{
    var req = ctx.Request;
    // The signature covers the exact bytes sent, so read the body raw before anything parses it.
    using var buf = new MemoryStream();
    await req.Body.CopyToAsync(buf);
    var body = buf.ToArray();
    // The path exactly as sent, query included and not decoded.
    var target = ctx.Features.Get<IHttpRequestFeature>()?.RawTarget ?? req.Path + req.QueryString;
    var headers = req.Headers.ToDictionary(h => h.Key, h => h.Value.ToString());

    Caller caller;
    try
    {
        // 1. signature and timestamp
        caller = verifier.Check(req.Method, target, headers, body);
    }
    catch (Rejected)
    {
        await Send(ctx, Answer.Text(401, "unauthorized"), false); // say nothing about why
        return;
    }

    Func<Answer>? handler = (req.Method, req.Path.Value) switch
    {
        ("GET", "/api/v1/shop") => shop.Summary,
        ("POST", "/api/v1/pets/feed") => () => shop.Feed(body),
        ("POST", "/api/v1/pets/adopt") => () => shop.Adopt(body),
        ("GET", string p) when p.StartsWith("/api/v1/pets/") => () => shop.GetPet(p[(p.LastIndexOf('/') + 1)..]),
        _ => null,
    };
    if (handler is null)
    {
        await Send(ctx, Answer.Text(404, "not_found"), false);
        return;
    }

    // 2. run the action once per idempotency key; a repeat gets the stored answer
    var (answer, replayed) = verifier.Once(caller.KeyId, caller.IdempotencyKey, () =>
    {
        lock (shop)
        {
            try { return handler(); }
            catch (Refuse r) { return Answer.Text(r.Status, r.Message); }
        }
    });
    await Send(ctx, answer, replayed);
});

Console.WriteLine($"pet shop listening on {addr}");
app.Run();
return 0;

static async Task Send(HttpContext ctx, Answer answer, bool replayed)
{
    var data = Encoding.UTF8.GetBytes(answer.Body);
    ctx.Response.StatusCode = answer.Status;
    // Refusals are short plain text, results are JSON.
    ctx.Response.ContentType = answer.Json ? "application/json" : "text/plain; charset=utf-8";
    if (replayed) ctx.Response.Headers["X-Idempotent-Replay"] = "true";
    ctx.Response.ContentLength = data.Length;
    await ctx.Response.Body.WriteAsync(data);
}

/// <summary>A status and either a plain text refusal or a JSON result.</summary>
record Answer(int Status, string Body, bool Json)
{
    public static Answer Text(int status, string text) => new(status, text, false);
    public static Answer Of(int status, object value) => new(status, JsonSerializer.Serialize(value), true);
}

/// <summary>An expected 4xx. The gateway shows the text to the agent: a code and a hint.</summary>
class Refuse(int status, string text) : Exception(text)
{
    public int Status { get; } = status;
}

class Pet(string name, string species, int hunger)
{
    public string Name { get; } = name;
    public string Species { get; } = species;
    public int Hunger { get; set; } = hunger;
    public object View() => new { name = Name, species = Species, hunger = Hunger };
}

/// <summary>The shop's state, in memory. Callers hold the lock on the Shop.</summary>
class Shop
{
    static readonly Dictionary<string, int> Prices = new() { ["kibble"] = 1, ["fish"] = 2 };
    int coins = 100;
    readonly List<Pet> pets = [new Pet("rex", "dog", 80)]; // a list keeps the adoption order

    Pet? Find(string name) => pets.Find(p => p.Name == name);

    public Answer Summary() => Answer.Of(200, new { coins, pets = pets.Select(p => p.Name) });

    public Answer GetPet(string name) =>
        Find(name) is { } pet ? Answer.Of(200, pet.View()) : throw new Refuse(404, "no_such_pet: you do not own that pet");

    public Answer Feed(byte[] body)
    {
        const string hint = "bad_request: send pet, food and amount";
        var data = Parse(body, hint);
        if (!(Str(data, "pet") is { } petName && Str(data, "food") is { } food && Int(data, "amount") is { } amount))
            throw new Refuse(400, hint);
        if (!Prices.TryGetValue(food, out var price) || amount < 1)
            throw new Refuse(400, "bad_request: food must be kibble or fish");
        var pet = Find(petName) ?? throw new Refuse(404, "no_such_pet: you do not own that pet");
        var cost = (decimal)price * amount; // decimal, so a huge amount cannot overflow
        if (coins < cost) throw new Refuse(422, $"not_enough_coins: need {cost}, have {coins}");
        coins -= (int)cost;
        pet.Hunger = (int)Math.Max(0, pet.Hunger - 10 * amount);
        return Answer.Of(200, new { pet = pet.Name, hunger = pet.Hunger, coins });
    }

    public Answer Adopt(byte[] body)
    {
        const string hint = "bad_request: send name and species";
        var data = Parse(body, hint);
        if (!(Str(data, "name") is { Length: > 0 } name && Str(data, "species") is { Length: > 0 } species))
            throw new Refuse(400, hint);
        if (Find(name) is not null) throw new Refuse(409, "name_taken: pick another name");
        if (coins < 50) throw new Refuse(422, $"not_enough_coins: need 50, have {coins}");
        coins -= 50;
        pets.Add(new Pet(name, species, 50));
        return Answer.Of(201, new { adopted = name, coins });
    }

    static JsonElement Parse(byte[] body, string hint)
    {
        try
        {
            var root = JsonDocument.Parse(body).RootElement;
            if (root.ValueKind == JsonValueKind.Object) return root;
        }
        catch (JsonException) { }
        throw new Refuse(400, hint);
    }

    static string? Str(JsonElement o, string name) =>
        o.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.String ? v.GetString() : null;

    static long? Int(JsonElement o, string name) =>
        o.TryGetProperty(name, out var v) && v.ValueKind == JsonValueKind.Number && v.TryGetInt64(out var n) ? n : null;
}
