//! A toy pet shop REST API that accepts the gateway's signed calls.
//!
//! The same API as examples/pet-backend-python. It uses the verifier crate in
//! examples/signing/rust to check the signature and to make a repeated idempotency key return
//! the stored answer. tiny_http serves the requests; the small JSON bodies are read and written
//! by hand, so there are no other crates.

use std::collections::HashMap;
use std::convert::Infallible;
use std::io::Read;
use std::sync::{Arc, Mutex};
use std::thread;

use sigverify::Verifier;
use tiny_http::{Header, Request, Response, Server};

const MAX_BODY: u64 = 1 << 20;
const WORKERS: usize = 4;

/// One answer: a status and a body. Results are JSON, refusals are short plain text.
#[derive(Clone)]
struct Answer {
    status: u16,
    body: String,
    json: bool,
}

/// An expected 4xx. The gateway shows the text to the agent: a code and a hint.
fn refuse(status: u16, text: impl Into<String>) -> Answer {
    Answer {
        status,
        body: text.into(),
        json: false,
    }
}

fn ok(status: u16, body: String) -> Answer {
    Answer {
        status,
        body,
        json: true,
    }
}

struct Pet {
    name: String,
    species: String,
    hunger: i64,
}

struct Shop {
    coins: i64,
    pets: Vec<Pet>, // in the order they arrived, like the Python dict
}

impl Shop {
    fn pet(&mut self, name: &str) -> Option<&mut Pet> {
        self.pets.iter_mut().find(|p| p.name == name)
    }

    fn shop(&mut self) -> Answer {
        let names: Vec<String> = self.pets.iter().map(|p| str_json(&p.name)).collect();
        ok(
            200,
            format!(
                "{{\"coins\":{},\"pets\":[{}]}}",
                self.coins,
                names.join(",")
            ),
        )
    }

    fn get_pet(&mut self, name: &str) -> Answer {
        match self.pet(name) {
            Some(p) => ok(
                200,
                format!(
                    "{{\"name\":{},\"species\":{},\"hunger\":{}}}",
                    str_json(&p.name),
                    str_json(&p.species),
                    p.hunger
                ),
            ),
            None => refuse(404, "no_such_pet: you do not own that pet"),
        }
    }

    fn feed(&mut self, body: &[u8]) -> Answer {
        let hint = "bad_request: send pet, food and amount";
        let Some(data) = parse_object(body) else {
            return refuse(400, hint);
        };
        let (Some(Value::Str(pet_name)), Some(Value::Str(food)), Some(Value::Int(amount))) =
            (data.get("pet"), data.get("food"), data.get("amount"))
        else {
            return refuse(400, hint);
        };
        let price = match food.as_str() {
            "kibble" => 1,
            "fish" => 2,
            _ => return refuse(400, "bad_request: food must be kibble or fish"),
        };
        if *amount < 1 {
            return refuse(400, "bad_request: food must be kibble or fish");
        }
        let coins = self.coins;
        let Some(pet) = self.pet(pet_name) else {
            return refuse(404, "no_such_pet: you do not own that pet");
        };
        let cost = price * amount; // amount has at most 18 digits, so this fits
        if coins < cost {
            return refuse(422, format!("not_enough_coins: need {cost}, have {coins}"));
        }
        pet.hunger = (pet.hunger - amount.saturating_mul(10)).max(0);
        let (name, hunger) = (str_json(&pet.name), pet.hunger);
        self.coins -= cost;
        ok(
            200,
            format!(
                "{{\"pet\":{name},\"hunger\":{hunger},\"coins\":{}}}",
                self.coins
            ),
        )
    }

    fn adopt(&mut self, body: &[u8]) -> Answer {
        let hint = "bad_request: send name and species";
        let Some(data) = parse_object(body) else {
            return refuse(400, hint);
        };
        let (Some(Value::Str(name)), Some(Value::Str(species))) =
            (data.get("name"), data.get("species"))
        else {
            return refuse(400, hint);
        };
        if name.is_empty() || species.is_empty() {
            return refuse(400, hint);
        }
        if self.pet(name).is_some() {
            return refuse(409, "name_taken: pick another name");
        }
        if self.coins < 50 {
            return refuse(
                422,
                format!("not_enough_coins: need 50, have {}", self.coins),
            );
        }
        self.coins -= 50;
        self.pets.push(Pet {
            name: name.clone(),
            species: species.clone(),
            hunger: 50,
        });
        ok(
            201,
            format!(
                "{{\"adopted\":{},\"coins\":{}}}",
                str_json(name),
                self.coins
            ),
        )
    }
}

enum Route {
    Shop,
    GetPet(String),
    Feed,
    Adopt,
}

fn route(method: &str, path_and_query: &str) -> Option<Route> {
    let path = path_and_query.split('?').next().unwrap_or("");
    match (method, path) {
        ("GET", "/api/v1/shop") => Some(Route::Shop),
        ("POST", "/api/v1/pets/feed") => Some(Route::Feed),
        ("POST", "/api/v1/pets/adopt") => Some(Route::Adopt),
        ("GET", p) if p.starts_with("/api/v1/pets/") => Some(Route::GetPet(
            p.rsplit('/').next().unwrap_or("").to_string(),
        )),
        _ => None,
    }
}

fn handle(mut req: Request, verifier: &Verifier, shop: &Mutex<Shop>) {
    let method = req.method().as_str().to_string();
    let path = req.url().to_string(); // the request target exactly as sent, query included
    let headers: Vec<(String, String)> = req
        .headers()
        .iter()
        .map(|h| {
            (
                h.field.as_str().as_str().to_string(),
                h.value.as_str().to_string(),
            )
        })
        .collect();
    let mut body = Vec::new();
    if req
        .as_reader()
        .take(MAX_BODY + 1)
        .read_to_end(&mut body)
        .is_err()
    {
        return send(req, &refuse(400, "bad_request"), false);
    }
    if body.len() as u64 > MAX_BODY {
        return send(req, &refuse(413, "too_large"), false);
    }

    // 1. signature and timestamp, over the path exactly as sent (query included)
    let caller = match verifier.check(&method, &path, headers, &body) {
        Ok(c) => c,
        Err(_) => return send(req, &refuse(401, "unauthorized"), false), // say nothing about why
    };

    let Some(route) = route(&method, &path) else {
        return send(req, &refuse(404, "not_found"), false);
    };

    // 2. run the action once per idempotency key; a repeat gets the stored answer
    let result = verifier.once(&caller.key_id, &caller.idempotency_key, || {
        let mut s = shop.lock().unwrap_or_else(|e| e.into_inner());
        Ok::<_, Infallible>(match &route {
            Route::Shop => s.shop(),
            Route::GetPet(name) => s.get_pet(name),
            Route::Feed => s.feed(&body),
            Route::Adopt => s.adopt(&body),
        })
    });
    let (answer, replayed) = match result {
        Ok(r) => r,
        Err(never) => match never {},
    };
    send(req, &answer, replayed);
}

fn send(req: Request, a: &Answer, replay: bool) {
    let content_type = if a.json {
        "application/json"
    } else {
        "text/plain; charset=utf-8"
    };
    let mut resp = Response::from_data(a.body.as_bytes().to_vec())
        .with_status_code(a.status)
        .with_header(Header::from_bytes("Content-Type", content_type).unwrap());
    if replay {
        resp.add_header(Header::from_bytes("X-Idempotent-Replay", "true").unwrap());
    }
    if let Err(e) = req.respond(resp) {
        eprintln!("pet shop: {e}");
    }
}

// ---- JSON, by hand: flat objects of strings, whole numbers, booleans and null ----

enum Value {
    Str(String),
    Int(i64),
    #[allow(dead_code)]
    Bool(bool),
    Null,
}

/// Parses one flat JSON object. None means the body is not one.
fn parse_object(body: &[u8]) -> Option<HashMap<String, Value>> {
    let s = std::str::from_utf8(body).ok()?;
    let mut p = Parser {
        s: s.as_bytes(),
        i: 0,
    };
    let out = p.object()?;
    p.ws();
    (p.i == p.s.len()).then_some(out)
}

struct Parser<'a> {
    s: &'a [u8],
    i: usize,
}

impl Parser<'_> {
    fn ws(&mut self) {
        while self.i < self.s.len() && b" \t\r\n".contains(&self.s[self.i]) {
            self.i += 1;
        }
    }

    fn peek(&self) -> Option<u8> {
        self.s.get(self.i).copied()
    }

    fn expect(&mut self, c: u8) -> Option<()> {
        self.ws();
        (self.peek()? == c).then(|| self.i += 1)
    }

    fn object(&mut self) -> Option<HashMap<String, Value>> {
        let mut m = HashMap::new();
        self.expect(b'{')?;
        self.ws();
        if self.peek() == Some(b'}') {
            self.i += 1;
            return Some(m);
        }
        loop {
            self.ws();
            let k = self.string()?;
            self.expect(b':')?;
            let v = self.value()?;
            m.insert(k, v);
            self.ws();
            if self.peek() == Some(b',') {
                self.i += 1;
                continue;
            }
            self.expect(b'}')?;
            return Some(m);
        }
    }

    fn value(&mut self) -> Option<Value> {
        self.ws();
        let c = self.peek()?;
        if c == b'"' {
            return self.string().map(Value::Str);
        }
        for (lit, v) in [
            ("true", Value::Bool(true)),
            ("false", Value::Bool(false)),
            ("null", Value::Null),
        ] {
            if self.s[self.i..].starts_with(lit.as_bytes()) {
                self.i += lit.len();
                return Some(v);
            }
        }
        let start = self.i;
        if c == b'-' {
            self.i += 1;
        }
        while self.peek().is_some_and(|c| c.is_ascii_digit()) {
            self.i += 1;
        }
        let digits = self.i - start - usize::from(c == b'-');
        if digits == 0 || digits > 18 {
            return None; // whole numbers only, small enough for an i64
        }
        if self.peek().is_some_and(|c| b".eE".contains(&c)) {
            return None;
        }
        std::str::from_utf8(&self.s[start..self.i])
            .ok()?
            .parse()
            .ok()
            .map(Value::Int)
    }

    fn hex4(&mut self) -> Option<u32> {
        let h = self.s.get(self.i..self.i + 4)?;
        self.i += 4;
        u32::from_str_radix(std::str::from_utf8(h).ok()?, 16).ok()
    }

    fn string(&mut self) -> Option<String> {
        if self.peek()? != b'"' {
            return None;
        }
        self.i += 1;
        let mut out = String::new();
        loop {
            // Copy the plain run up to the next quote or backslash. The input is valid UTF-8,
            // and both stop bytes are ASCII, so the run is valid UTF-8 too.
            let start = self.i;
            while self
                .peek()
                .is_some_and(|c| c != b'"' && c != b'\\' && c >= 0x20)
            {
                self.i += 1;
            }
            out.push_str(std::str::from_utf8(&self.s[start..self.i]).ok()?);
            match self.peek()? {
                b'"' => {
                    self.i += 1;
                    return Some(out);
                }
                b'\\' => {
                    self.i += 1;
                    let e = self.peek()?;
                    self.i += 1;
                    match e {
                        b'"' | b'\\' | b'/' => out.push(e as char),
                        b'b' => out.push('\u{8}'),
                        b'f' => out.push('\u{c}'),
                        b'n' => out.push('\n'),
                        b'r' => out.push('\r'),
                        b't' => out.push('\t'),
                        b'u' => {
                            let mut cp = self.hex4()?;
                            if (0xD800..0xDC00).contains(&cp) {
                                // a surrogate pair: the low half must follow
                                if self.s.get(self.i..self.i + 2)? != b"\\u" {
                                    return None;
                                }
                                self.i += 2;
                                let lo = self.hex4()?;
                                if !(0xDC00..0xE000).contains(&lo) {
                                    return None;
                                }
                                cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00);
                            }
                            out.push(char::from_u32(cp)?);
                        }
                        _ => return None,
                    }
                }
                _ => return None, // a raw control character
            }
        }
    }
}

/// A JSON string, ASCII only like Python's json.dumps.
fn str_json(s: &str) -> String {
    let mut out = String::with_capacity(s.len() + 2);
    out.push('"');
    for c in s.chars() {
        match c {
            '"' => out.push_str("\\\""),
            '\\' => out.push_str("\\\\"),
            '\n' => out.push_str("\\n"),
            '\r' => out.push_str("\\r"),
            '\t' => out.push_str("\\t"),
            '\u{8}' => out.push_str("\\b"),
            '\u{c}' => out.push_str("\\f"),
            ' '..='~' => out.push(c),
            _ => {
                let mut buf = [0u16; 2];
                for u in c.encode_utf16(&mut buf) {
                    out.push_str(&format!("\\u{u:04x}"));
                }
            }
        }
    }
    out.push('"');
    out
}

fn main() {
    let secret = std::env::var("GAMEWARDEN_SIGNING_SECRET").unwrap_or_default();
    if secret.is_empty() {
        eprintln!("set GAMEWARDEN_SIGNING_SECRET");
        std::process::exit(1);
    }
    let key_id = std::env::var("KEY_ID").unwrap_or_else(|_| "dev-1".into()); // the gateway's --key-id default
    let addr = std::env::var("BACKEND_ADDR").unwrap_or_else(|_| "127.0.0.1:9090".into());

    let verifier = Arc::new(Verifier::new([(key_id, secret)]));
    let shop = Arc::new(Mutex::new(Shop {
        coins: 100,
        pets: vec![Pet {
            name: "rex".into(),
            species: "dog".into(),
            hunger: 80,
        }],
    }));
    let server = Arc::new(Server::http(&addr).unwrap_or_else(|e| {
        eprintln!("pet shop: listen on {addr}: {e}");
        std::process::exit(1);
    }));
    println!("pet shop listening on {addr}");

    let workers: Vec<_> = (0..WORKERS)
        .map(|_| {
            let (server, verifier, shop) = (server.clone(), verifier.clone(), shop.clone());
            thread::spawn(move || {
                for req in server.incoming_requests() {
                    handle(req, &verifier, &shop);
                }
            })
        })
        .collect();
    for w in workers {
        let _ = w.join();
    }
}
