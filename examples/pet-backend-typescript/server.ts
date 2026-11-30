// A toy pet shop REST API that accepts the gateway's signed calls. Node 22 standard library only,
// run with --experimental-strip-types (no build step).
//
// The same API as examples/pet-backend-go and examples/pet-backend-python. It uses
// examples/signing/typescript/sigverify.ts to check the signature and to make a repeated
// idempotency key return the stored answer.
import { createServer, type IncomingMessage, type ServerResponse } from "node:http";
import { Rejected, Verifier } from "./sigverify.ts";

const SECRET = process.env.GAMEWARDEN_SIGNING_SECRET ?? "";
const KEY_ID = process.env.KEY_ID ?? "dev-1"; // the gateway's --key-id default
if (!SECRET) {
  console.error("set GAMEWARDEN_SIGNING_SECRET");
  process.exit(1);
}
const MAX_BODY = 1 << 20;

const verifier = new Verifier({ [KEY_ID]: Buffer.from(SECRET) });

type Pet = { name: string; species: string; hunger: number };
const state: { coins: number; pets: Map<string, Pet> } = {
  coins: 100,
  pets: new Map([["rex", { name: "rex", species: "dog", hunger: 80 }]]),
};

/** An expected 4xx. The gateway shows the text to the agent: a code and a hint. */
class Refuse extends Error {
  status: number;
  text: string;
  constructor(status: number, text: string) {
    super(text);
    this.status = status;
    this.text = text;
  }
}

type Answer = [status: number, payload: unknown];
type Route = (body: Buffer, name: string) => Answer;

function parse(body: Buffer, hint: string): Record<string, unknown> {
  try {
    const data = JSON.parse(body.toString("utf8"));
    if (data && typeof data === "object" && !Array.isArray(data)) return data;
  } catch {
    // fall through
  }
  throw new Refuse(400, hint);
}

const shop: Route = () => [200, { coins: state.coins, pets: [...state.pets.keys()] }];

const getPet: Route = (_body, name) => {
  const pet = state.pets.get(name);
  if (!pet) throw new Refuse(404, "no_such_pet: you do not own that pet");
  return [200, pet];
};

const feed: Route = (body) => {
  const hint = "bad_request: send pet, food and amount";
  const data = parse(body, hint);
  const { pet: petName, food, amount } = data;
  if (typeof petName !== "string" || typeof food !== "string" || !Number.isInteger(amount)) throw new Refuse(400, hint);
  const price = ({ kibble: 1, fish: 2 } as Record<string, number>)[food];
  if (price === undefined || (amount as number) < 1) throw new Refuse(400, "bad_request: food must be kibble or fish");
  const pet = state.pets.get(petName);
  if (!pet) throw new Refuse(404, "no_such_pet: you do not own that pet");
  const cost = price * (amount as number);
  if (state.coins < cost) throw new Refuse(422, `not_enough_coins: need ${cost}, have ${state.coins}`);
  state.coins -= cost;
  pet.hunger = Math.max(0, pet.hunger - 10 * (amount as number));
  return [200, { pet: pet.name, hunger: pet.hunger, coins: state.coins }];
};

const adopt: Route = (body) => {
  const hint = "bad_request: send name and species";
  const { name, species } = parse(body, hint);
  if (typeof name !== "string" || typeof species !== "string" || !name || !species) throw new Refuse(400, hint);
  if (state.pets.has(name)) throw new Refuse(409, "name_taken: pick another name");
  if (state.coins < 50) throw new Refuse(422, `not_enough_coins: need 50, have ${state.coins}`);
  state.coins -= 50;
  state.pets.set(name, { name, species, hunger: 50 });
  return [201, { adopted: name, coins: state.coins }];
};

const ROUTES: Record<string, Route> = {
  "GET /api/v1/shop": shop,
  "POST /api/v1/pets/feed": feed,
  "POST /api/v1/pets/adopt": adopt,
};

function send(res: ServerResponse, status: number, payload: unknown, replay = false): void {
  // Refusals are short plain text, results are JSON.
  const text = typeof payload === "string";
  const data = Buffer.from(text ? (payload as string) : JSON.stringify(payload));
  res.statusCode = status;
  res.setHeader("Content-Type", text ? "text/plain; charset=utf-8" : "application/json");
  if (replay) res.setHeader("X-Idempotent-Replay", "true");
  res.setHeader("Content-Length", data.length);
  res.end(data);
}

async function readBody(req: IncomingMessage): Promise<Buffer | null> {
  const chunks: Buffer[] = [];
  let size = 0;
  for await (const chunk of req) {
    size += chunk.length;
    if (size > MAX_BODY) return null;
    chunks.push(chunk);
  }
  return Buffer.concat(chunks);
}

async function serve(req: IncomingMessage, res: ServerResponse): Promise<void> {
  const method = req.method ?? "GET";
  const rawPath = req.url ?? "/"; // the path and query exactly as sent
  const body = await readBody(req);
  if (body === null) return send(res, 413, "too_large");

  let caller;
  try {
    // 1. signature and timestamp, over the path exactly as sent (query included)
    caller = verifier.check(method, rawPath, req.headers, body);
  } catch (err) {
    if (err instanceof Rejected) return send(res, 401, "unauthorized"); // say nothing about why
    throw err;
  }

  const path = rawPath.split("?", 1)[0];
  let route = ROUTES[`${method} ${path}`];
  let name = "";
  if (!route && method === "GET" && path.startsWith("/api/v1/pets/")) {
    route = getPet;
    name = path.slice(path.lastIndexOf("/") + 1);
  }
  if (!route) return send(res, 404, "not_found");

  // 2. run the action once per idempotency key; a repeat gets the stored answer. Node runs one
  // handler at a time, so the state needs no lock.
  const [[status, payload], replayed] = await verifier.once(caller.keyId, caller.idempotencyKey, (): Answer => {
    try {
      return route(body, name);
    } catch (err) {
      if (err instanceof Refuse) return [err.status, err.text];
      throw err;
    }
  });
  send(res, status, payload, replayed);
}

const addr = process.env.BACKEND_ADDR ?? "127.0.0.1:9090";
const cut = addr.lastIndexOf(":");
const host = addr.slice(0, cut);
const port = Number(addr.slice(cut + 1));

createServer((req, res) => {
  serve(req, res).catch((err) => {
    console.error("pet shop:", err instanceof Error ? err.name : "error");
    if (!res.headersSent) send(res, 500, "internal_error");
  });
}).listen(port, host, () => console.log("pet shop listening on", host, port));
