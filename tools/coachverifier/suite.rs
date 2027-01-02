// Only this test suite contains the mock site's certificate, private key
// and calendar. The standalone fixture worker only needs the test root.
include!("verifier.rs");

mod fixture;
mod pipe;
mod verifier_test;
