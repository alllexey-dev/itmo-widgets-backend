"""Selects the model runner; Codex uses a dedicated auth home and no saved session."""
import json
import os
import pathlib
import re
import signal
import subprocess
import tempfile

from . import claude
from .errors import Failure

PROMPT = (pathlib.Path(__file__).parent / "prompt.txt").read_text(encoding="utf-8")
FENCED = re.compile(r"```(?:json)?\s*(\{.*\})\s*```", re.S)
DISABLED_FEATURES = (
    "shell_tool", "view_image", "apps", "plugins", "hooks", "image_generation",
    "multi_agent", "multi_agent_v2", "tool_suggest", "code_mode", "code_mode_only", "memories",
)


def command(config):
    flags = [arg for feature in DISABLED_FEATURES for arg in ("--disable", feature)]
    return [
        config.codex, "exec", "--skip-git-repo-check", "--ephemeral", "--ignore-user-config", "--ignore-rules",
        "--color", "never", "--model", config.model,
        "-c", 'default_permissions="sheet_analyzer"',
        "-c", 'permissions.sheet_analyzer.filesystem={":workspace_roots"="read"}',
        "-c", "permissions.sheet_analyzer.network.enabled=false",
        "-c", 'approval_policy="never"', "-c", 'web_search="disabled"', "-c", "project_doc_max_bytes=0",
        "-c", 'cli_auth_credentials_store="file"', "-c", f"model_reasoning_effort={json.dumps(config.effort)}",
        *flags, "-",
    ]


def environment(config, base=None):
    base = os.environ if base is None else base
    env = {key: base[key] for key in ("HOME", "PATH", "LANG", "LC_ALL", "LC_CTYPE") if key in base}
    env.update(CODEX_HOME=config.codex_home, CODEX_DISABLE_TELEMETRY="1", RUST_LOG="off")
    if config.proxy:
        env.update(HTTPS_PROXY=config.proxy, HTTP_PROXY=config.proxy, WSS_PROXY=config.proxy, WS_PROXY=config.proxy)
    return env


def parse_answer(stdout):
    """Codex writes its final message to stdout; accept a bare or fenced JSON object."""
    text = stdout.strip()
    fenced = FENCED.fullmatch(text)
    if fenced:
        text = fenced[1]
    try:
        answer = json.loads(text)
    except ValueError:
        raise Failure("model_failed", "bad_json") from None
    if not isinstance(answer, dict):
        raise Failure("model_failed", "bad_json")
    return answer


def run(config, packed_text):
    """Sends the prompt and packed workbook via stdin, never through argv or a file."""
    if config.provider == "claude":
        return claude.run(config, packed_text)
    with tempfile.TemporaryDirectory(prefix="sheet-analyzer-cwd-") as cwd:
        try:
            process = subprocess.Popen(
                command(config), stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL,
                cwd=cwd, env=environment(config), start_new_session=True,
            )
        except OSError:
            raise Failure("model_failed", "cli_missing") from None
        try:
            stdout, _ = process.communicate((PROMPT + packed_text).encode("utf-8"), timeout=config.model_timeout)
        except subprocess.TimeoutExpired:
            try:
                os.killpg(process.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            process.communicate()
            raise Failure("model_failed", "timeout") from None
        if process.returncode:
            raise Failure("model_failed", "cli_error")
    return parse_answer(stdout.decode("utf-8", "replace"))
