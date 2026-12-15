import json
import os
import pathlib
import sys
import tempfile
import textwrap
import unittest
from unittest import mock

from sheet_analyzer import model
from sheet_analyzer.config import Config
from sheet_analyzer.errors import Failure

FAKE_CODEX = textwrap.dedent("""\
    #!{python}
    import json, os, sys, time
    mode, raw = sys.stdin.read().rsplit("\\n", 1)
    record = dict(argv=sys.argv[1:], cwd=os.getcwd(), cwd_files=os.listdir("."), stdin=mode,
                  https_proxy=os.environ.get("HTTPS_PROXY"), codex_home=os.environ.get("CODEX_HOME"),
                  telemetry=os.environ.get("CODEX_DISABLE_TELEMETRY"))
    print(json.dumps(record), file=sys.stderr)
    if raw == "sleep":
        time.sleep(30)
    elif raw == "error":
        print('{{"workbook_key": "k1", "routes": []}}')
        sys.exit(1)
    elif raw == "garbage":
        print("not json")
    elif raw == "array":
        print("[1, 2]")
    elif raw == "fenced":
        print('```json\\n{{"workbook_key": "k1", "routes": []}}\\n```')
    else:
        print(json.dumps(record))
""")


class CommandTests(unittest.TestCase):
    def test_isolation_flags(self):
        command = model.command(Config(codex="/home/u/bin/codex"))
        self.assertEqual(command[:2], ["/home/u/bin/codex", "exec"])
        self.assertEqual(command[-1], "-")
        for flag in ("--skip-git-repo-check", "--ephemeral", "--ignore-user-config", "--ignore-rules"):
            self.assertIn(flag, command)
        for setting in (
            'approval_policy="never"', 'web_search="disabled"', "project_doc_max_bytes=0",
            'default_permissions="sheet_analyzer"', 'permissions.sheet_analyzer.filesystem={":workspace_roots"="read"}',
            "permissions.sheet_analyzer.network.enabled=false",
        ):
            self.assertIn(setting, command)
        for feature in (
            "shell_tool", "view_image", "apps", "plugins", "hooks", "image_generation", "multi_agent", "code_mode",
        ):
            self.assertEqual(command[command.index(feature) - 1], "--disable")

    def test_codex_is_default_and_unknown_provider_is_rejected(self):
        config = Config.from_env({})
        self.assertEqual(config.provider, "codex")
        self.assertEqual(config.model, "gpt-6.1-terra")
        self.assertEqual(config.effort, "low")
        with self.assertRaisesRegex(ValueError, "SHEET_ANALYZER_PROVIDER"):
            Config.from_env({"SHEET_ANALYZER_PROVIDER": "other"})

    def test_cli_home_model_and_effort_are_configurable(self):
        config = Config.from_env(dict(
            SHEET_ANALYZER_CODEX="/bin/custom-codex", SHEET_ANALYZER_CODEX_HOME="/private/auth",
            SHEET_ANALYZER_MODEL="m", SHEET_ANALYZER_EFFORT="medium",
        ))
        command = model.command(config)
        self.assertEqual(command[0], "/bin/custom-codex")
        self.assertEqual(command[command.index("--model") + 1], "m")
        self.assertIn('model_reasoning_effort="medium"', command)
        self.assertEqual(model.environment(config, {})["CODEX_HOME"], "/private/auth")

    def test_environment_uses_explicit_proxy_and_does_not_inherit_credentials_or_bypasses(self):
        base = dict(HOME="/home/u", CODEX_HOME="/other", CODEX_API_KEY="secret", OPENAI_API_KEY="secret",
                    SSH_AUTH_SOCK="/socket", https_proxy="other", WSS_PROXY="other", NO_PROXY="chatgpt.com")
        env = model.environment(Config(), base)
        for key in ("HTTP_PROXY", "HTTPS_PROXY", "WS_PROXY", "WSS_PROXY"):
            self.assertEqual(env[key], "http://127.0.0.1:3183")
            self.assertNotIn(key, model.environment(Config(proxy=""), base))
        for key in ("CODEX_API_KEY", "OPENAI_API_KEY", "SSH_AUTH_SOCK", "https_proxy", "NO_PROXY"):
            self.assertNotIn(key, env)
        self.assertNotEqual(env["CODEX_HOME"], base["CODEX_HOME"])
        self.assertEqual(env["HOME"], "/home/u")

    def test_prompt_is_the_clean_experiment_prompt(self):
        self.assertTrue(model.PROMPT.startswith("You describe how an app can READ a student's points"))
        self.assertTrue(model.PROMPT.endswith("WORKBOOK JSON follows:\n"))


class RunTests(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.TemporaryDirectory()
        self.addCleanup(self.dir.cleanup)
        self.binary = pathlib.Path(self.dir.name) / "codex"
        self.binary.write_text(FAKE_CODEX.format(python=sys.executable))
        self.binary.chmod(0o755)
        self.config = Config(codex=str(self.binary), codex_home=self.dir.name, model_timeout=5)

    def test_input_goes_on_stdin_from_an_empty_temp_cwd(self):
        with mock.patch.dict(os.environ, CODEX_HOME="/unrelated", HTTPS_PROXY="http://unrelated"):
            record = model.run(self.config, '{"workbook_key":"k1"}\nrecord')
        self.assertEqual(record["argv"], model.command(self.config)[1:])
        self.assertEqual(record["stdin"], model.PROMPT + '{"workbook_key":"k1"}')
        self.assertEqual(record["cwd_files"], [])
        self.assertFalse(os.path.exists(record["cwd"]))
        self.assertEqual(record["https_proxy"], "http://127.0.0.1:3183")
        self.assertEqual(record["codex_home"], self.dir.name)
        self.assertEqual(record["telemetry"], "1")

    def test_fenced_answer(self):
        self.assertEqual(model.run(self.config, "{}\nfenced"), {"workbook_key": "k1", "routes": []})

    def assertFailure(self, mode, code, config=None):
        with self.assertRaises(Failure) as error:
            model.run(config or self.config, f"{{}}\n{mode}")
        self.assertEqual((error.exception.status, error.exception.code), ("model_failed", code))

    def test_nonzero_cli_exit_even_with_valid_json(self):
        self.assertFailure("error", "cli_error")

    def test_garbage_output(self):
        self.assertFailure("garbage", "bad_json")

    def test_non_object_answer(self):
        self.assertFailure("array", "bad_json")

    def test_timeout_kills_the_cli(self):
        self.assertFailure("sleep", "timeout", Config(codex=str(self.binary), model_timeout=1))

    def test_missing_binary(self):
        self.assertFailure("record", "cli_missing", Config(codex=str(self.binary) + "-missing"))


if __name__ == "__main__":
    unittest.main()
