// Development-only policy over tls-attest's live verifier. No listener,
// credential input, notary, statement file, or HTTP route. Only the trusted
// host supplies the admission callback, final check and receipt policy.

use std::time::{Duration, Instant, SystemTime, UNIX_EPOCH};

use tls_attest::handoff::Receipt;
use tls_attest::http2::Response;
use tls_attest::mozilla_roots;
use tls_attest::protocol::{AcceptConfig, MAX_MESSAGE, Proposal, VerifierSession};

const MAX_EXCHANGE: usize = 2 << 20;
const MAX_CALENDAR: usize = 1 << 20;
const MAX_AUTH: usize = 16 << 10;

#[derive(Clone, Copy)]
enum Target {
    Itmo,
    #[cfg(test)]
    Local,
}

impl Target {
    fn host(self) -> &'static str {
        match self {
            Self::Itmo => "my.itmo.ru",
            #[cfg(test)]
            Self::Local => "example.com",
        }
    }

    fn trust(self) -> Option<tls_attest::handoff::SiteTrust> {
        match self {
            Self::Itmo => Some(tls_attest::handoff::SiteTrust {
                roots: mozilla_roots().to_vec(),
                now: SystemTime::now().duration_since(UNIX_EPOCH).ok()?.as_secs(),
            }),
            #[cfg(test)]
            Self::Local => {
                use rustls::pki_types::{CertificateDer, pem::PemObject};
                let root =
                    CertificateDer::from_pem_slice(include_bytes!("../../testdata/ecdsa/root.pem"))
                        .ok()?;
                Some(tls_attest::handoff::SiteTrust {
                    roots: vec![tls_attest::trust_anchor(&root).ok()?],
                    now: 1_800_000_000,
                })
            }
        }
    }
}

// Only a borrowed view of the visible request. Do not derive Debug, copy it
// to logs or expose a constructor that accepts a response from the phone.
pub struct Visible<'a> {
    pub method: &'a str,
    pub authority: &'a str,
    pub path: &'a str,
    pub prefix: &'a str,
    pub hidden: usize,
}

fn visible(request: &Proposal, target: Target) -> Option<Visible<'_>> {
    if request.method() != "GET" || request.authority() != target.host() {
        return None;
    }
    let (day, end) = request
        .path()
        .strip_prefix("/api/sport/personal/calendar?date_start=")?
        .split_once("&date_end=")?;
    if day != end
        || day.len() != 10
        || !day.bytes().enumerate().all(|(i, b)| {
            if i == 4 || i == 7 {
                b == b'-'
            } else {
                b.is_ascii_digit()
            }
        })
    {
        return None;
    }
    let [(name, value)] = request.headers() else {
        return None;
    };
    if name != "authorization"
        || request.hidden_len() == 0
        || value.len() + request.hidden_len() > MAX_AUTH
    {
        return None;
    }
    let (header, payload) = value
        .strip_prefix("Bearer ")?
        .strip_suffix('.')?
        .split_once('.')?;
    if [header, payload].iter().any(|part| {
        part.is_empty()
            || !part
                .bytes()
                .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'_')
    }) {
        return None;
    }
    Some(Visible {
        method: request.method(),
        authority: request.authority(),
        path: request.path(),
        prefix: value,
        hidden: request.hidden_len(),
    })
}

fn calendar(response: &Response) -> bool {
    if response.status != 200
        || response.body.is_empty()
        || response.body.len() > MAX_CALENDAR
        || !response.trailers.is_empty()
    {
        return false;
    }
    let mut json = false;
    for (name, value) in &response.headers {
        match name.as_str() {
            "age" | "content-range" | "content-encoding" | "set-cookie" => return false,
            "content-type" => {
                if json
                    || ![
                        b"application/json".as_slice(),
                        b"application/json; charset=utf-8",
                        b"application/json;charset=utf-8",
                    ]
                    .iter()
                    .any(|v| value.eq_ignore_ascii_case(v))
                {
                    return false;
                }
                json = true;
            }
            _ => {}
        }
    }
    json
}

// Admission must match the exact credential prefix and hidden length from
// the authenticated request, not claims decoded from the proposal. Bind
// the final check to that same caller, coach and day at admission time.
pub type Check<'a> = Box<dyn FnOnce(Visible<'_>, u16, &[u8]) -> bool + 'a>;

pub struct Exchange<'a> {
    active: Option<(VerifierSession, Check<'a>)>,
    target: Target,
    started: Instant,
    remaining: usize,
    messages: usize,
}

pub enum Step {
    Continue(Vec<Vec<u8>>),
    Confirmed(Vec<Vec<u8>>),
}

impl<'a> Exchange<'a> {
    pub fn open(
        hello: &[u8],
        allowed: Option<Receipt>,
        admit: impl FnOnce(Visible<'_>) -> Option<Check<'a>>,
    ) -> Option<(Self, Vec<Vec<u8>>)> {
        Self::begin(hello, allowed, Target::Itmo, admit)
    }

    fn begin(
        hello: &[u8],
        allowed: Option<Receipt>,
        target: Target,
        admit: impl FnOnce(Visible<'_>) -> Option<Check<'a>>,
    ) -> Option<(Self, Vec<Vec<u8>>)> {
        let started = Instant::now();
        let selected = allowed?;
        if hello.len() > MAX_MESSAGE {
            return None;
        }
        let request = Proposal::open(hello).ok()?;
        if request.receipt() != selected {
            return None;
        }
        let check = admit(visible(&request, target)?)?;
        let trust = target.trust()?;
        let config = AcceptConfig {
            roots: trust.roots,
            now: trust.now,
            notary: None,
            allowed_receipts: vec![selected],
        };
        let (session, initial) = request.accept(config).ok()?;
        Some((
            Self {
                active: Some((session, check)),
                target,
                started,
                remaining: MAX_EXCHANGE - hello.len(),
                messages: 512,
            },
            initial,
        ))
    }

    // A failure consumes the verifier. Neither the caller nor a second
    // message can re-use a failed or completed exchange.
    pub fn receive(&mut self, message: &[u8]) -> Option<Step> {
        let (mut session, check) = self.active.take()?;
        self.messages = self.messages.checked_sub(1)?;
        self.remaining = self.remaining.checked_sub(message.len())?;
        if self.started.elapsed() >= Duration::from_secs(30) || message.len() > MAX_MESSAGE {
            return None;
        }
        let replies = session.receive(message).ok()?;
        if !session.is_complete() {
            self.active = Some((session, check));
            return Some(Step::Continue(replies));
        }
        // Do not release terminal messages before checking the actual outcome.
        // There is no entry point that takes a client-supplied response.
        let mut outcome = session.into_outcome().ok()?;
        let accepted = outcome.attestation.is_none()
            && calendar(&outcome.response)
            && visible(&outcome.request, self.target).is_some_and(|request| {
                check(request, outcome.response.status, &outcome.response.body)
            });
        outcome.response.body.fill(0);
        accepted.then_some(Step::Confirmed(replies))
    }
}

mod worker;

// The standalone test executable has its own fixture trust, not a runtime
// switch or a CLI option in the regular worker.
fn main() -> std::process::ExitCode {
    std::panic::set_hook(Box::new(|_| {}));
    let receipt = match std::env::args().nth(1).as_deref() {
        Some("key-update") => Receipt::KeyUpdate,
        Some("ping") => Receipt::Ping,
        _ => return std::process::ExitCode::FAILURE,
    };
    #[cfg(not(test))]
    let target = Target::Itmo;
    #[cfg(test)]
    let target = Target::Local;
    match worker::run(target, receipt) {
        Some(()) => std::process::ExitCode::SUCCESS,
        None => std::process::ExitCode::FAILURE,
    }
}
