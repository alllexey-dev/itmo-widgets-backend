"""The model behind the service. A provider is a module with `ask(config, text, system, timeout) -> str`; to add one,
write it and name it here and in `config.PROVIDERS`. Everything else asks through `complete`."""
import json
import pathlib
import re

from . import claude, codex
from .errors import Failure

RUNNERS = dict(codex=codex, claude=claude)

PROMPT = (pathlib.Path(__file__).parent / "prompt.txt").read_text(encoding="utf-8")
FENCED = re.compile(r"```(?:json)?\s*(\{.*\})\s*```", re.S)


def complete(config, text, system=None, timeout=None):
    """One answer to `text`, a wrapping code fence dropped. The input travels on stdin, never in argv or a file."""
    answer = RUNNERS[config.provider].ask(config, text, system, timeout or config.model_timeout)
    fenced = FENCED.fullmatch(answer)
    return fenced[1] if fenced else answer


def parse_object(text):
    """The JSON object of an answer; the model may wrap it in a fence or add a line of prose around it."""
    fenced = FENCED.search(text)
    if fenced:
        text = fenced[1]
    elif not text.startswith("{") and "{" in text:
        text = text[text.index("{"):text.rindex("}") + 1]
    try:
        answer = json.loads(text)
    except ValueError:
        raise Failure("model_failed", "bad_json") from None
    if not isinstance(answer, dict):
        raise Failure("model_failed", "bad_json")
    return answer


def run(config, packed_text):
    """The rule of a packed workbook, as the model answered it."""
    return parse_object(complete(config, PROMPT + packed_text))
