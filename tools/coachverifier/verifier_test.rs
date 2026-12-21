use super::*;
use tls_attest::handoff::SiteTrust;
use tls_attest::http2::Request;
use tls_attest::protocol::ClientSession;

const HOST: &str = "my.itmo.ru";
const PATH: &str = "/api/sport/personal/calendar?date_start=2026-10-04&date_end=2026-10-04";
const AUTH: (&str, &str) = ("authorization", "Bearer aaa.bbb.SIGNATURE");
const HIDDEN: usize = "SIGNATURE".len();

// Only create a local proposal. No bytes go to a site or a remote verifier.
fn start(
    host: &str,
    path: &str,
    headers: &[(&str, &str)],
    hidden: usize,
) -> (ClientSession, Vec<u8>) {
    let request = Request {
        method: "GET",
        authority: host,
        path,
        headers,
    };
    ClientSession::start(
        &request,
        hidden,
        Receipt::Ping,
        SiteTrust {
            roots: mozilla_roots().to_vec(),
            now: 1_800_000_000,
        },
    )
    .unwrap()
}

#[test]
fn incomplete_exchange_cannot_confirm_or_retry() {
    let (mut client, hello) = start(HOST, PATH, &[AUTH], HIDDEN);
    let (mut exchange, initial) = Exchange::open(&hello, Some(Receipt::Ping), |view| {
        assert!(view.path == PATH && view.authority == HOST && view.method == "GET");
        assert!(view.hidden == HIDDEN && view.prefix == "Bearer aaa.bbb.");
        Some(Box::new(|_, _, _| {
            panic!("called the booking rule without a complete response")
        }))
    })
    .expect("synthetic proposal");
    assert!(!initial.is_empty());
    let close = client.site_closed().unwrap().to_verifier.remove(0);
    assert!(exchange.receive(&close).is_none());
    assert!(exchange.receive(&hello).is_none());
}

#[test]
fn no_default_receipt_or_caller_approval() {
    let (_, hello) = start(HOST, PATH, &[AUTH], HIDDEN);
    for mode in [None, Some(Receipt::KeyUpdate)] {
        assert!(Exchange::open(&hello, mode, |_| panic!("no approved receipt")).is_none());
    }
    assert!(Exchange::open(&hello, Some(Receipt::Ping), |_| None).is_none());
}

#[test]
fn a_calendar_is_not_a_verifier_message() {
    let calendar = include_bytes!("calendar.json");
    assert!(
        Exchange::open(calendar, Some(Receipt::Ping), |_| panic!(
            "accepted a calendar as a proposal"
        ))
        .is_none()
    );
    let (_, hello) = start(HOST, PATH, &[AUTH], HIDDEN);
    let (mut exchange, _) = Exchange::open(&hello, Some(Receipt::Ping), |_| {
        Some(Box::new(|_, _, _| {
            panic!("unverified bytes reached the policy")
        }))
    })
    .unwrap();
    assert!(exchange.receive(calendar).is_none());
}

#[test]
fn only_the_minimal_calendar_request_reaches_admission() {
    let extra = [("cookie", "test-only"), AUTH];
    for (_, hello) in [
        start("example.com", PATH, &[AUTH], HIDDEN),
        start(HOST, "/api/sport/personal/calendar", &[AUTH], HIDDEN),
        start(
            HOST,
            &PATH.replace("end=2026-10-04", "end=2026-10-05"),
            &[AUTH],
            HIDDEN,
        ),
        start(HOST, PATH, &extra, HIDDEN),
        start(HOST, PATH, &[AUTH], HIDDEN - 1),
        start(HOST, PATH, &[AUTH], AUTH.1.len() - "Bearer ".len()),
    ] {
        assert!(
            Exchange::open(&hello, Some(Receipt::Ping), |_| panic!(
                "unexpected proposal"
            ))
            .is_none()
        );
    }
}

#[test]
fn only_a_complete_json_body_is_eligible_for_the_booking_rule() {
    let mut r = Response {
        status: 200,
        headers: vec![("content-type".into(), b"application/json".to_vec())],
        body: b"{}".to_vec(),
        trailers: Vec::new(),
    };
    assert!(calendar(&r));
    for name in [
        "age",
        "content-range",
        "content-encoding",
        "set-cookie",
        "content-type",
    ] {
        r.headers.push((name.into(), b"synthetic".to_vec()));
        assert!(!calendar(&r));
        r.headers.pop();
    }
    r.status = 206;
    assert!(!calendar(&r));
    r.status = 200;
    r.body.resize(MAX_CALENDAR + 1, 0);
    assert!(!calendar(&r));
    r.body.clear();
    assert!(!calendar(&r));
}
