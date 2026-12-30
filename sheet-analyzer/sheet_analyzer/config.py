import dataclasses
import os
import pathlib

PROVIDERS = ("codex", "claude")
DEFAULT_SOCKET = "/srv/data/sheet-analyzer/run/analyzer.sock"


@dataclasses.dataclass(frozen=True)
class Config:
    socket_path: str = DEFAULT_SOCKET
    provider: str = "codex"
    claude: str = str(pathlib.Path.home() / ".local/bin/claude")
    budget_usd: str = "5"
    codex: str = str(pathlib.Path.home() / ".local/bin/codex")
    codex_home: str = str(pathlib.Path.home() / ".local/share/sheet-analyzer-codex")
    model: str = "gpt-6.1-terra"
    effort: str = "low"
    proxy: str = "http://127.0.0.1:3183"  # empty: no proxy variables for the CLI
    model_timeout: int = 420
    max_input_bytes: int = 1_600_000  # the largest experiment input that fit the model context was 1.47 MB
    # Codex refuses more than 1048576 characters, the prompt included. A larger workbook goes with fewer students.
    max_input_chars: int = 1_000_000
    io_timeout: int = 10
    # A `complete` runs this long at most and waits this long for the one before it; Backend waits for both.
    complete_timeout: int = 180
    complete_wait: int = 200
    max_complete_bytes: int = 512_000

    @classmethod
    def from_env(cls, env=None):
        env = os.environ if env is None else env
        provider = env.get("SHEET_ANALYZER_PROVIDER", "codex")
        if provider not in PROVIDERS:
            raise ValueError("SHEET_ANALYZER_PROVIDER must be " + " or ".join(PROVIDERS))
        base = cls()
        if provider == "claude":
            base = cls(provider=provider, model="claude-sonnet-5-5", proxy="http://127.0.0.1:3181")
        return cls(
            socket_path=env.get("SHEET_ANALYZER_SOCKET", base.socket_path),
            provider=provider,
            claude=env.get("SHEET_ANALYZER_CLAUDE", base.claude),
            budget_usd=env.get("SHEET_ANALYZER_BUDGET_USD", base.budget_usd),
            codex=env.get("SHEET_ANALYZER_CODEX", base.codex),
            codex_home=env.get("SHEET_ANALYZER_CODEX_HOME", base.codex_home),
            model=env.get("SHEET_ANALYZER_MODEL", base.model),
            effort=env.get("SHEET_ANALYZER_EFFORT", base.effort),
            proxy=env.get("SHEET_ANALYZER_PROXY", base.proxy),
            model_timeout=int(env.get("SHEET_ANALYZER_MODEL_TIMEOUT", base.model_timeout)),
            max_input_bytes=int(env.get("SHEET_ANALYZER_MAX_INPUT_BYTES", base.max_input_bytes)),
            max_input_chars=int(env.get("SHEET_ANALYZER_MAX_INPUT_CHARS", base.max_input_chars)),
        )
