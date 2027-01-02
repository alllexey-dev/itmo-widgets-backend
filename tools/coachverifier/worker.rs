//! One verifier per request. Only the trusted host writes stdin. The phone
//! cannot emit an admission, a successful decision or a verified response.

use super::{Check, Exchange, MAX_MESSAGE, Receipt, Step, Target, Visible};
use sha2::{Digest, Sha256};
use std::io::{self, Read, Write};

fn message() -> Option<Vec<u8>> {
    let mut input = io::stdin().lock();
    let mut size = [0; 4];
    input.read_exact(&mut size).ok()?;
    let n = u32::from_be_bytes(size) as usize;
    if !(1..=MAX_MESSAGE).contains(&n) {
        return None;
    }
    let mut bytes = vec![0; n];
    input.read_exact(&mut bytes).ok()?;
    Some(bytes)
}

fn policy(request: Visible<'_>, outcome: Option<(u16, &[u8])>) -> Option<()> {
    let mut output = io::stdout().lock();
    output
        .write_all(if outcome.is_some() { b"C" } else { b"A" })
        .ok()?;
    for field in [request.method, request.authority, request.path] {
        let n = u16::try_from(field.len()).ok()?;
        output.write_all(&n.to_be_bytes()).ok()?;
        output.write_all(field.as_bytes()).ok()?;
    }
    output
        .write_all(&Sha256::digest(request.prefix.as_bytes()))
        .ok()?;
    let hidden = u16::try_from(request.hidden).ok()?;
    output.write_all(&hidden.to_be_bytes()).ok()?;
    if let Some((status, body)) = outcome {
        let n = u32::try_from(body.len()).ok()?;
        output.write_all(&status.to_be_bytes()).ok()?;
        output.write_all(&n.to_be_bytes()).ok()?;
        output.write_all(body).ok()?;
    }
    output.flush().ok()?;
    let mut allowed = [0];
    io::stdin().read_exact(&mut allowed).ok()?;
    (allowed == [1]).then_some(())
}

fn admit(request: Visible<'_>) -> Option<Check<'static>> {
    policy(request, None)?;
    Some(Box::new(|request, status, body| {
        policy(request, Some((status, body))).is_some()
    }))
}

fn batch(code: u8, replies: Vec<Vec<u8>>) -> Option<()> {
    let mut output = io::stdout().lock();
    let count = u16::try_from(replies.len()).ok()?;
    output.write_all(&[code]).ok()?;
    output.write_all(&count.to_be_bytes()).ok()?;
    for reply in replies {
        let n = u32::try_from(reply.len()).ok()?;
        output.write_all(&n.to_be_bytes()).ok()?;
        output.write_all(&reply).ok()?;
    }
    output.flush().ok()
}

pub(super) fn run(target: Target, receipt: Receipt) -> Option<()> {
    let (mut exchange, initial) = Exchange::begin(&message()?, Some(receipt), target, admit)?;
    batch(1, initial)?;
    loop {
        match exchange.receive(&message()?)? {
            Step::Continue(frames) => batch(1, frames)?,
            Step::Confirmed(frames) => return batch(2, frames),
        }
    }
}
