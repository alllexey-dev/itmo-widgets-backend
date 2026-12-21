//! A single-threaded, in-process HTTP/2 responder. The certificates and
//! synthetic authorization are only fixtures, never valid for My ITMO.

use super::pipe::{Phase, Policy};
use super::{Exchange, Step, Target};
use bytes::Bytes;
use rustls::pki_types::pem::PemObject;
use rustls::pki_types::{CertificateDer, PrivateKeyDer};
use rustls::{ServerConfig, ServerConnection};
use std::io::{ErrorKind, Read, Write};
use std::sync::Arc;
use std::time::Duration;
use tls_attest::handoff::{Receipt, SiteTrust};
use tls_attest::http2::Request;
use tls_attest::protocol::{ClientOutcome, ClientSession};
use tokio::io::{AsyncReadExt, AsyncWriteExt, DuplexStream};

const DAY: &str = "/api/sport/personal/calendar?date_start=2026-10-04&date_end=2026-10-04";
const OTHER_DAY: &str = "/api/sport/personal/calendar?date_start=2026-10-03&date_end=2026-10-03";
const CALENDAR: &str = include_str!("calendar.json");
// Only the length of the fake issuer's signature is relevant to this
// in-memory origin. No signature from the Go child enters this process.
const HIDDEN: usize = 342;

fn fixture_login() -> String {
    format!(
        "Bearer {}{}",
        include_str!("fixture-prefix"),
        "x".repeat(HIDDEN)
    )
}

pub(super) fn trust() -> SiteTrust {
    let root =
        CertificateDer::from_pem_slice(include_bytes!("../../testdata/ecdsa/root.pem")).unwrap();
    SiteTrust {
        roots: vec![tls_attest::trust_anchor(&root).unwrap()],
        now: 1_800_000_000,
    }
}

#[allow(deprecated)]
fn server() -> ServerConnection {
    let chain = vec![
        CertificateDer::from_pem_slice(include_bytes!("../../testdata/ecdsa/leaf.pem")).unwrap(),
        CertificateDer::from_pem_slice(include_bytes!("../../testdata/ecdsa/intermediate.pem"))
            .unwrap(),
    ];
    let key =
        PrivateKeyDer::from_pem_slice(include_bytes!("../../testdata/ecdsa/leaf.key")).unwrap();
    let provider = rustls::crypto::ring::default_provider();
    let mut config = ServerConfig::builder_with_provider(Arc::new(provider))
        .with_protocol_versions(&[&rustls::version::TLS13])
        .unwrap()
        .with_no_client_auth()
        .with_single_cert(chain, key)
        .unwrap();
    config.alpn_protocols = vec![b"h2".to_vec()];
    ServerConnection::new(Arc::new(config)).unwrap()
}

async fn respond(socket: DuplexStream, calendar: Option<Bytes>) {
    let mut conn = h2::server::handshake(socket).await.unwrap();
    while let Some(Ok((request, mut send))) = conn.accept().await {
        let allowed = calendar.is_some()
            && request.method() == http::Method::GET
            && request.uri().authority().map(|a| a.as_str()) == Some("example.com")
            && request.uri().path_and_query().map(|p| p.as_str()) == Some(DAY)
            && request
                .headers()
                .get("authorization")
                .is_some_and(|v| v == fixture_login().as_str());
        let response = http::Response::builder()
            .status(if allowed { 200 } else { 401 })
            .header("content-type", "application/json")
            .body(())
            .unwrap();
        let mut body = send.send_response(response, false).unwrap();
        let data = if allowed {
            calendar.clone().unwrap()
        } else {
            Bytes::from_static(b"{}")
        };
        body.send_data(data, true).unwrap();
    }
}

async fn reply(tls: &mut ServerConnection, h2: &mut DuplexStream, mut input: &[u8]) -> Vec<u8> {
    while !input.is_empty() {
        tls.read_tls(&mut input).unwrap();
        tls.process_new_packets().unwrap();
    }
    let mut inbound = Vec::new();
    if let Err(e) = tls.reader().read_to_end(&mut inbound) {
        assert_eq!(e.kind(), ErrorKind::WouldBlock);
    }
    h2.write_all(&inbound).await.unwrap();
    let mut buf = vec![0; 65536];
    while let Ok(Ok(n)) = tokio::time::timeout(Duration::from_millis(5), h2.read(&mut buf)).await {
        if n == 0 {
            break;
        }
        tls.writer().write_all(&buf[..n]).unwrap();
    }
    let mut out = Vec::new();
    while tls.wants_write() {
        tls.write_tls(&mut out).unwrap();
    }
    out
}

async fn drive(policy: &mut Policy, path: &str, calendar: Option<Bytes>) -> bool {
    let login = fixture_login();
    let request = Request {
        method: "GET",
        authority: "example.com",
        path,
        headers: &[("authorization", &login)],
    };
    let (mut client, hello) =
        ClientSession::start(&request, HIDDEN, Receipt::Ping, trust()).unwrap();
    // The local certificate cannot serve as evidence for the real host.
    assert!(Exchange::open(&hello, Some(Receipt::Ping), |_| panic!("wrong authority")).is_none());
    let Some((mut verifier, mut replies)) = Exchange::begin(
        &hello,
        Some(Receipt::Ping),
        Target::Local,
        move |proposal| policy.admit(proposal),
    ) else {
        return false;
    };
    let mut tls = server();
    let (mut pipe, other) = tokio::io::duplex(1 << 20);
    let task = tokio::spawn(respond(other, calendar));
    for _ in 0..16 {
        let mut to_site = Vec::new();
        let mut to_verifier = Vec::new();
        for bytes in replies.drain(..) {
            let step = client.from_verifier(&bytes).unwrap();
            to_site.extend(step.to_site);
            to_verifier.extend(step.to_verifier);
        }
        let answer = reply(&mut tls, &mut pipe, &to_site).await;
        to_verifier.extend(client.from_site(&answer).unwrap().to_verifier);
        for bytes in to_verifier {
            match verifier.receive(&bytes) {
                Some(Step::Continue(messages)) => replies.extend(messages),
                Some(Step::Confirmed(messages)) => {
                    assert!(verifier.receive(&bytes).is_none());
                    for message in messages {
                        client.from_verifier(&message).unwrap();
                    }
                    drop(pipe);
                    task.await.unwrap();
                    return matches!(client.outcome(), Some(ClientOutcome::Accepted(None)));
                }
                None => {
                    drop(pipe);
                    task.await.unwrap();
                    return false;
                }
            }
        }
    }
    panic!("fixture did not finish")
}

async fn check(case: &str, path: &str, body: Option<Bytes>, phase: Phase, want: bool) {
    let mut policy = Policy::spawn(case);
    let got = drive(&mut policy, path, body).await;
    assert_eq!(policy.finish(), phase, "wrong stage: {case}");
    assert_eq!(got, want, "wrong decision: {case}");
}

#[test]
fn live_verifier_and_go_policy_agree_on_the_completed_calendar() {
    tokio::runtime::Builder::new_current_thread()
        .enable_time()
        .build()
        .unwrap()
        .block_on(async {
            let calendar = || Some(Bytes::from_static(CALENDAR.as_bytes()));
            check("owner", DAY, calendar(), Phase::Evaluated, true).await;
            check("other-owner", DAY, calendar(), Phase::Refused, false).await;
            check(
                "same-owner-other-session",
                DAY,
                calendar(),
                Phase::Refused,
                false,
            )
            .await;
            check("owner", OTHER_DAY, calendar(), Phase::Refused, false).await;
            check("session-replaced", DAY, calendar(), Phase::Evaluated, false).await;
            check("other-coach", DAY, calendar(), Phase::Evaluated, false).await;
            let other =
                Bytes::from(CALENDAR.replace(r#""teacher_isu":200002"#, r#""teacher_isu":200003"#));
            check("other-coach", DAY, Some(other), Phase::Evaluated, true).await;
            // Same question and login, different verified response bodies.
            for (from, to, want) in [
                (r#""id":11"#, r#""id":42"#, true),
                (r#""signed":true"#, r#""signed":false"#, false),
                (r#""teacher_isu":200002"#, r#""teacher_isu":200004"#, false),
            ] {
                assert!(CALENDAR.contains(from));
                let changed = Bytes::from(CALENDAR.replace(from, to));
                check("owner", DAY, Some(changed), Phase::Evaluated, want).await;
            }
            let empty = Bytes::from_static(
                br#"{"error_code":0,"result":[{"date":"2026-10-04","lessons":[]}]}"#,
            );
            check("owner", DAY, Some(empty), Phase::Evaluated, false).await;
            check("owner", DAY, None, Phase::Admitted, false).await;
        });
}
