//! Verify the gateway's signed calls. Copy this file into your backend.
//!
//! Rust's standard library has no HMAC, so this uses two crates: `hmac` and `sha2`.
//!
//! ```text
//! let v = sigverify::Verifier::new([("dev-1", "dev-secret")]);
//! let caller = v.check(method, path_and_query, &headers, &body)?; // Err(Rejected): answer 401
//! let (result, replayed) = v.once(&caller.key_id, &caller.idempotency_key, || do_the_action())?;
//! ```

use std::any::Any;
use std::collections::HashMap;
use std::fmt;
use std::sync::{Arc, Condvar, Mutex};
use std::time::{SystemTime, UNIX_EPOCH};

use hmac::{Hmac, KeyInit, Mac};
use sha2::{Digest, Sha256};

/// Seconds a timestamp may be off from the clock, in both directions.
pub const MAX_SKEW: i64 = 300;

const REQUIRED: [&str; 5] = [
    "x-ag-key-id",
    "x-ag-timestamp",
    "x-ag-player",
    "x-ag-idempotency-key",
    "x-ag-signature",
];

/// The request is not from the gateway. Answer 401 and say nothing more.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Rejected(pub &'static str);

impl fmt::Display for Rejected {
    fn fmt(&self, f: &mut fmt::Formatter<'_>) -> fmt::Result {
        f.write_str(self.0)
    }
}

impl std::error::Error for Rejected {}

/// Who sent the call. The player is authenticated once `check` returns it.
#[derive(Debug, Clone, PartialEq, Eq)]
pub struct Caller {
    pub player: String,
    pub key_id: String,
    pub idempotency_key: String,
}

fn hex(bytes: &[u8]) -> String {
    const DIGITS: &[u8; 16] = b"0123456789abcdef";
    let mut s = String::with_capacity(bytes.len() * 2);
    for b in bytes {
        s.push(DIGITS[(b >> 4) as usize] as char);
        s.push(DIGITS[(b & 15) as usize] as char);
    }
    s
}

fn unhex(s: &str) -> Option<Vec<u8>> {
    fn nibble(c: u8) -> Option<u8> {
        match c {
            b'0'..=b'9' => Some(c - b'0'),
            b'a'..=b'f' => Some(c - b'a' + 10),
            b'A'..=b'F' => Some(c - b'A' + 10),
            _ => None,
        }
    }
    let s = s.as_bytes();
    if s.len() % 2 != 0 {
        return None;
    }
    s.chunks(2)
        .map(|p| Some(nibble(p[0])? << 4 | nibble(p[1])?))
        .collect()
}

fn mac(secret: &[u8], signed: &str) -> Hmac<Sha256> {
    let mut m = Hmac::<Sha256>::new_from_slice(secret).expect("HMAC takes a key of any length");
    m.update(signed.as_bytes());
    m
}

/// The eight lines the signature covers.
pub fn signed_string(ts: i64, key_id: &str, method: &str, path: &str, player: &str, idem: &str, body: &[u8]) -> String {
    let digest = hex(&Sha256::digest(body));
    let ts = ts.to_string();
    ["v1", &ts, key_id, &method.to_uppercase(), path, player, idem, &digest].join("\n")
}

/// The hex signature the gateway sends in `X-AG-Signature`.
pub fn sign(secret: &[u8], ts: i64, key_id: &str, method: &str, path: &str, player: &str, idem: &str, body: &[u8]) -> String {
    let signed = signed_string(ts, key_id, method, path, player, idem, body);
    hex(&mac(secret, &signed).finalize().into_bytes())
}

enum Slot {
    Running,
    Done(Arc<dyn Any + Send + Sync>),
    Failed,
}

struct Entry {
    expires: i64,
    slot: Arc<(Mutex<Slot>, Condvar)>,
}

pub struct Verifier {
    secrets: HashMap<String, Vec<u8>>, // key id -> secret. Keep two during a rotation.
    now: Box<dyn Fn() -> i64 + Send + Sync>, // unix seconds
    results: Mutex<HashMap<String, Entry>>,
}

impl Verifier {
    pub fn new<K: Into<String>, S: AsRef<[u8]>>(secrets: impl IntoIterator<Item = (K, S)>) -> Self {
        Self::with_clock(secrets, || {
            SystemTime::now().duration_since(UNIX_EPOCH).map_or(0, |d| d.as_secs() as i64)
        })
    }

    pub fn with_clock<K: Into<String>, S: AsRef<[u8]>>(
        secrets: impl IntoIterator<Item = (K, S)>,
        now: impl Fn() -> i64 + Send + Sync + 'static,
    ) -> Self {
        Verifier {
            secrets: secrets.into_iter().map(|(k, s)| (k.into(), s.as_ref().to_vec())).collect(),
            now: Box::new(now),
            results: Mutex::new(HashMap::new()),
        }
    }

    /// Checks one request. `path` is the path and query exactly as sent. Header names are
    /// matched without case.
    pub fn check<N: AsRef<str>, V: AsRef<str>>(
        &self,
        method: &str,
        path: &str,
        headers: impl IntoIterator<Item = (N, V)>,
        body: &[u8],
    ) -> Result<Caller, Rejected> {
        let h: HashMap<String, String> = headers
            .into_iter()
            .map(|(k, v)| (k.as_ref().to_ascii_lowercase(), v.as_ref().to_string()))
            .collect();
        let get = |name: &str| h.get(name).map_or("", String::as_str);
        if REQUIRED.iter().any(|name| get(name).is_empty()) {
            return Err(Rejected("missing header"));
        }
        let raw_ts = get("x-ag-timestamp");
        if raw_ts.len() > 18 || !raw_ts.bytes().all(|c| c.is_ascii_digit()) {
            return Err(Rejected("bad timestamp"));
        }
        let ts: i64 = raw_ts.parse().map_err(|_| Rejected("bad timestamp"))?;
        if ((self.now)() - ts).abs() > MAX_SKEW {
            return Err(Rejected("timestamp outside the allowed skew"));
        }
        let secret = self.secrets.get(get("x-ag-key-id")).ok_or(Rejected("unknown key"))?;
        let signed = signed_string(ts, get("x-ag-key-id"), method, path, get("x-ag-player"), get("x-ag-idempotency-key"), body);
        let got = unhex(get("x-ag-signature")).ok_or(Rejected("signature mismatch"))?;
        // Constant time: verify_slice does not stop at the first differing byte, and it
        // refuses a signature of the wrong length.
        mac(secret, &signed).verify_slice(&got).map_err(|_| Rejected("signature mismatch"))?;
        Ok(Caller {
            player: get("x-ag-player").to_string(),
            key_id: get("x-ag-key-id").to_string(),
            idempotency_key: get("x-ag-idempotency-key").to_string(),
        })
    }

    /// Runs `action` once per idempotency key and returns `(value, replayed)`. A repeat, even
    /// one that arrives while the first is still running, gets the stored answer. A failed
    /// action stores nothing, so a retry runs it again. Call it only after `check` succeeded:
    /// the key is trusted only once it is signed.
    pub fn once<R, E>(&self, key_id: &str, idem: &str, action: impl FnOnce() -> Result<R, E>) -> Result<(R, bool), E>
    where
        R: Clone + Send + Sync + 'static,
    {
        let key = format!("{key_id}/{idem}");
        loop {
            let (slot, first) = {
                let mut results = self.results.lock().unwrap();
                let now = (self.now)();
                results.retain(|_, e| now <= e.expires || !matches!(*e.slot.0.lock().unwrap(), Slot::Done(_)));
                match results.get(&key) {
                    Some(e) => (e.slot.clone(), false),
                    None => {
                        let slot = Arc::new((Mutex::new(Slot::Running), Condvar::new()));
                        results.insert(key.clone(), Entry { expires: now + 2 * MAX_SKEW, slot: slot.clone() });
                        (slot, true)
                    }
                }
            };

            if !first {
                let (lock, cond) = &*slot;
                let mut s = lock.lock().unwrap();
                while matches!(*s, Slot::Running) {
                    s = cond.wait(s).unwrap(); // a concurrent first call is still running
                }
                match &*s {
                    Slot::Done(v) => {
                        if let Some(v) = v.downcast_ref::<R>() {
                            return Ok((v.clone(), true));
                        }
                        panic!("idempotency key {key} was used with a different result type");
                    }
                    _ => continue, // the first call failed and left: claim the key again
                }
            }

            let result = action();
            let (lock, cond) = &*slot;
            match &result {
                Ok(v) => *lock.lock().unwrap() = Slot::Done(Arc::new(v.clone())),
                Err(_) => {
                    // It did not finish: let a retry run.
                    self.results.lock().unwrap().remove(&key);
                    *lock.lock().unwrap() = Slot::Failed;
                }
            }
            cond.notify_all();
            return result.map(|v| (v, false));
        }
    }
}
