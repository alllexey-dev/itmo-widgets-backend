//! Test-only parent of a single Go policy process. The only channels are
//! inherited pipes. Never transmit a token, signature, prefix or caller ID.

use super::{Check, Visible};
use sha2::{Digest, Sha256};
use std::io::{Read, Write};
use std::process::{Child, Command, Stdio};

#[derive(Clone, Copy, PartialEq, Debug)]
pub(super) enum Phase {
    Started,
    Refused,
    Admitted,
    Evaluated,
}

pub(super) struct Policy {
    child: Child,
    phase: Phase,
}

impl Policy {
    pub(super) fn spawn(case: &str) -> Self {
        let child = Command::new(concat!(env!("CARGO_MANIFEST_DIR"), "/coach.test"))
            .args(["-test.run=^TestOfflinePolicy$", "-test.timeout=15s"])
            .env_clear()
            .env("GOMAXPROCS", "1")
            .env("COACH_FIXTURE_CASE", case)
            .stdin(Stdio::piped())
            .stdout(Stdio::piped())
            .stderr(Stdio::null())
            .spawn()
            .unwrap();
        Self {
            child,
            phase: Phase::Started,
        }
    }

    fn request(&mut self, view: Visible<'_>) {
        let tx = self.child.stdin.as_mut().unwrap();
        for field in [view.method, view.authority, view.path] {
            tx.write_all(&u16::try_from(field.len()).unwrap().to_be_bytes())
                .unwrap();
            tx.write_all(field.as_bytes()).unwrap();
        }
        tx.write_all(&Sha256::digest(view.prefix.as_bytes()))
            .unwrap();
        tx.write_all(&u16::try_from(view.hidden).unwrap().to_be_bytes())
            .unwrap();
    }

    fn approved(&mut self) -> bool {
        let mut flag = [0u8];
        self.child
            .stdout
            .as_mut()
            .unwrap()
            .read_exact(&mut flag)
            .unwrap();
        assert!(flag[0] <= 1);
        flag[0] == 1
    }

    pub(super) fn admit(&mut self, view: Visible<'_>) -> Option<Check<'_>> {
        self.request(view);
        if !self.approved() {
            self.phase = Phase::Refused;
            return None;
        }
        self.phase = Phase::Admitted;
        // Only Exchange::receive can call this closure after into_outcome.
        // Send the bytes checked by the verifier, not a calendar fixture ID.
        Some(Box::new(move |request, status, body| {
            self.request(request);
            let tx = self.child.stdin.as_mut().unwrap();
            tx.write_all(&status.to_be_bytes()).unwrap();
            tx.write_all(&u32::try_from(body.len()).unwrap().to_be_bytes())
                .unwrap();
            tx.write_all(body).unwrap();
            self.phase = Phase::Evaluated;
            self.approved()
        }))
    }

    pub(super) fn finish(mut self) -> Phase {
        drop(self.child.stdin.take());
        // A denied HTTP response never reaches the completion callback.
        if self.phase == Phase::Admitted {
            assert!(!self.approved());
        }
        assert!(self.child.wait().unwrap().success());
        self.phase
    }
}

impl Drop for Policy {
    fn drop(&mut self) {
        // Also reap the test process on an early assertion failure.
        drop(self.child.stdin.take());
        let _ = self.child.wait();
    }
}
