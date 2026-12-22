"""The Codex CLI: a dedicated auth home, no saved session, no tools."""
import json
import os

from .errors import Failure
from .runner import execute, reason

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


def ask(config, text, system, timeout):
    """The final message, which Codex writes to stdout. The instructions, if any, go before the input."""
    text = f"{system}\n\n{text}" if system else text
    stdout, stderr, code = execute(command(config), environment(config), text, timeout)
    if code:
        raise Failure("model_failed", reason(stderr))
    return stdout.strip()
