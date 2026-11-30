// cargo test. Checks the shared vector, then every way a request must be refused.
use std::collections::HashMap;
use std::sync::atomic::{AtomicUsize, Ordering};

use sigverify::{sign, signed_string, Verifier};

/// Reads the flat string and number fields of vector.json (enough for this file, no library).
fn read_vector() -> HashMap<String, String> {
    let path = concat!(env!("CARGO_MANIFEST_DIR"), "/../vector.json");
    let json = std::fs::read_to_string(path).expect("read vector.json");
    let mut out = HashMap::new();
    for line in json.lines() {
        let line = line.trim().trim_end_matches(',');
        let Some((name, value)) = line.split_once("\":") else { continue };
        let name = name.trim_start_matches('"');
        let value = value.trim();
        let value = match value.strip_prefix('"').and_then(|v| v.strip_suffix('"')) {
            Some(s) => s.replace("\\n", "\n").replace("\\\"", "\"").replace("\\\\", "\\"),
            None => value.to_string(),
        };
        out.insert(name.to_string(), value);
    }
    out
}

struct Fixture {
    v: HashMap<String, String>,
    ts: i64,
}

impl Fixture {
    fn new() -> Self {
        let v = read_vector();
        let ts = v["timestamp"].parse().unwrap();
        Fixture { v, ts }
    }

    fn headers(&self) -> Vec<(String, String)> {
        vec![
            ("X-AG-Key-Id".into(), self.v["key_id"].clone()),
            ("X-AG-Timestamp".into(), self.ts.to_string()),
            ("X-AG-Player".into(), self.v["player"].clone()),
            ("X-AG-Idempotency-Key".into(), self.v["idempotency_key"].clone()),
            ("X-AG-Signature".into(), self.v["signature"].clone()),
        ]
    }

    fn headers_with(&self, name: &str, value: &str) -> Vec<(String, String)> {
        let mut h = self.headers();
        h.iter_mut().find(|(k, _)| k == name).unwrap().1 = value.to_string();
        h
    }

    fn verifier(&self, now: i64) -> Verifier {
        Verifier::with_clock([(self.v["key_id"].clone(), self.v["secret"].clone())], move || now)
    }
}

#[test]
fn matches_the_published_vector() {
    let f = Fixture::new();
    let v = &f.v;
    let body = v["body"].as_bytes();
    let s = signed_string(f.ts, &v["key_id"], &v["method"], &v["path"], &v["player"], &v["idempotency_key"], body);
    assert_eq!(s, v["signed_string"]);
    let sig = sign(v["secret"].as_bytes(), f.ts, &v["key_id"], &v["method"], &v["path"], &v["player"], &v["idempotency_key"], body);
    assert_eq!(sig, v["signature"]);
}

#[test]
fn accepts_the_vector() {
    let f = Fixture::new();
    let c = f.verifier(f.ts).check(&f.v["method"], &f.v["path"], f.headers(), f.v["body"].as_bytes()).unwrap();
    assert_eq!(c.player, "player-7");
    assert_eq!(c.key_id, "dev-1");
    assert_eq!(c.idempotency_key, "idem-0001");
}

#[test]
fn matches_header_names_without_case() {
    let f = Fixture::new();
    let lower: Vec<_> = f.headers().into_iter().map(|(k, v)| (k.to_lowercase(), v)).collect();
    let upper: Vec<_> = f.headers().into_iter().map(|(k, v)| (k.to_uppercase(), v)).collect();
    let verifier = f.verifier(f.ts);
    assert!(verifier.check(&f.v["method"], &f.v["path"], lower, f.v["body"].as_bytes()).is_ok());
    assert!(verifier.check(&f.v["method"], &f.v["path"], upper, f.v["body"].as_bytes()).is_ok());
}

#[test]
fn rejects_tampered_requests() {
    let f = Fixture::new();
    let body = f.v["body"].as_bytes().to_vec();
    let tampered = f.v["body"].replacen('2', "9", 1).into_bytes();
    let path = f.v["path"].clone();
    let other_path = "/api/v1/pets/feed?src=other".to_string();
    let zeros = "0".repeat(64);
    let cases: Vec<(&str, Vec<(String, String)>, &[u8], &str, i64)> = vec![
        ("tampered signature", f.headers_with("X-AG-Signature", &zeros), &body, &path, f.ts),
        ("short signature", f.headers_with("X-AG-Signature", "abcd"), &body, &path, f.ts),
        ("odd length signature", f.headers_with("X-AG-Signature", "abc"), &body, &path, f.ts),
        ("tampered player", f.headers_with("X-AG-Player", "mallory"), &body, &path, f.ts),
        ("tampered body", f.headers(), &tampered, &path, f.ts),
        ("tampered path", f.headers(), &body, &other_path, f.ts),
        ("unknown key", f.headers_with("X-AG-Key-Id", "nope"), &body, &path, f.ts),
        ("missing header", f.headers_with("X-AG-Idempotency-Key", ""), &body, &path, f.ts),
        ("bad timestamp", f.headers_with("X-AG-Timestamp", "soon"), &body, &path, f.ts),
        ("six minutes late", f.headers(), &body, &path, f.ts + 360),
        ("six minutes early", f.headers(), &body, &path, f.ts - 360),
    ];
    for (name, headers, body, path, now) in cases {
        let got = f.verifier(now).check(&f.v["method"], path, headers, body);
        assert!(got.is_err(), "{name}: was accepted");
    }
}

#[test]
fn a_replayed_idempotency_key_returns_the_stored_result() {
    let f = Fixture::new();
    let v = f.verifier(f.ts);
    let calls = AtomicUsize::new(0);
    let run = || Ok::<_, String>(calls.fetch_add(1, Ordering::SeqCst) + 1);
    let first = v.once("dev-1", "idem-0001", run).unwrap();
    let second = v.once("dev-1", "idem-0001", run).unwrap();
    assert_eq!(first, (1, false), "the first call runs");
    assert_eq!(second, (1, true), "the repeat is the stored answer");
    assert_eq!(calls.load(Ordering::SeqCst), 1, "the action ran once");
}

#[test]
fn a_failed_action_can_be_retried() {
    let f = Fixture::new();
    let v = f.verifier(f.ts);
    let failed = v.once("k", "i1", || Err::<String, _>("backend down"));
    assert_eq!(failed, Err("backend down"));
    let retry = v.once("k", "i1", || Ok::<_, &str>("ok".to_string())).unwrap();
    assert_eq!(retry, ("ok".to_string(), false), "the retry runs");
}
