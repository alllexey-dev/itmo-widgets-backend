"""Runs a model CLI once: the input goes on stdin from an empty temp cwd, nothing is kept afterwards."""
import os
import signal
import subprocess
import tempfile

from .errors import Failure

# What a CLI says when it could not answer -> our code. The text itself never leaves this module.
REASONS = (
    ("cli_limit", ("usage limit", "rate limit", "quota")),
    ("cli_auth", ("not logged in", "log in again", "401 unauthorized", "refresh token")),
    ("cli_context", ("context window", "context_length_exceeded", "input is too long",
                     "exceeds the maximum length")),
)


def reason(text):
    text = text.lower()
    return next((code for code, marks in REASONS if any(mark in text for mark in marks)), "cli_error")


def execute(command, env, text, timeout):
    """(stdout, stderr, exit code) of the CLI; a missing binary and a timeout are failures."""
    with tempfile.TemporaryDirectory(prefix="sheet-analyzer-cwd-") as cwd:
        try:
            process = subprocess.Popen(
                command, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                cwd=cwd, env=env, start_new_session=True,
            )
        except OSError:
            raise Failure("model_failed", "cli_missing") from None
        try:
            stdout, stderr = process.communicate(text.encode("utf-8"), timeout=timeout)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(process.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            process.communicate()
            raise Failure("model_failed", "timeout") from None
    return stdout.decode("utf-8", "replace"), stderr.decode("utf-8", "replace"), process.returncode
