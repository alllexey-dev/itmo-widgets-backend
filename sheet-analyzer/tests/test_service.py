import json
import os
import socket
import stat
import tempfile
import threading
import unittest
from unittest import mock

from sheet_analyzer import server
from sheet_analyzer import service as service_module
from sheet_analyzer.config import Config
from sheet_analyzer.errors import Failure
from sheet_analyzer.service import Service
from tests import fixtures
from tests.test_validate import answer, current_route, official_route

SHEET_ID = "1AbCdEfGhIjKlMnOpQrStUvWxYz_-0123456789"


def model_answer(config, text):
    """Fake model: answers from what it was given, like the real one only sees the packed text."""
    from sheet_analyzer import workbook

    packed = workbook.Packed(book=json.loads(text), text=text, gids={}, identity_columns={})
    result = answer(packed, current_route(packed), official_route(packed))
    result["workbook_key"] = packed.book["workbook_key"]
    return result


def service(**overrides):
    deps = dict(export_xlsx=lambda sheet_id: fixtures.roster_xlsx(), tab_list=lambda sheet_id: fixtures.TABS, run_model=model_answer)
    deps.update(overrides)
    return Service(Config(), **deps)


def request(op="analyze", **extra):
    return dict(version=1, op=op, sheet_id=SHEET_ID, **extra)


class ServiceTests(unittest.TestCase):
    def test_analyze_returns_fingerprint_and_rule(self):
        response = service().handle(request())
        self.assertEqual(response["status"], "ok")
        self.assertEqual(response["version"], 1)
        self.assertRegex(response["fingerprint"], "^[0-9a-f]{64}$")
        self.assertEqual([r["purpose"] for r in response["rule"]["routes"]], ["current_accumulated", "official_total"])

    def test_fingerprint_changes_with_the_analyzer_revision(self):
        before = service().handle(request("fingerprint"))["fingerprint"]
        with mock.patch.object(service_module, "RULES_REVISION", service_module.RULES_REVISION + 1):
            after = service().handle(request("fingerprint"))["fingerprint"]
        self.assertNotEqual(before, after)

    def test_fingerprint_matches_analyze_and_has_no_rule(self):
        analyzed = service().handle(request())
        fingerprinted = service().handle(request("fingerprint"))
        self.assertEqual(fingerprinted, dict(version=1, status="ok", fingerprint=analyzed["fingerprint"]))

    def test_model_sees_no_names_or_isu(self):
        seen = []
        service(run_model=lambda config, text: seen.append(text) or model_answer(config, text)).handle(request())
        for original in ("Тестов", "Пробная", "Образцов", "100001", "100003"):
            self.assertNotIn(original, seen[0])

    def test_download_failure_is_a_status(self):
        def closed(sheet_id):
            raise Failure("closed", "http_403")
        self.assertEqual(service(export_xlsx=closed).handle(request()), dict(version=1, status="closed", code="http_403"))

    def test_bad_requests(self):
        cases = {
            "bad_version": dict(version=2, op="analyze", sheet_id=SHEET_ID),
            "bad_op": dict(version=1, op="delete", sheet_id=SHEET_ID),
            "bad_sheet_id": dict(version=1, op="analyze", sheet_id="../../x"),
        }
        for code, body in cases.items():
            with self.subTest(code):
                self.assertEqual(service().handle(body), dict(version=1, status="rejected", code=code))
        self.assertEqual(service().handle([1])["code"], "bad_version")

    def test_complete_answers_with_the_text_and_the_model(self):
        seen = []

        def complete(config, text, system, timeout):
            seen.append((text, system, timeout))
            return '{"a": 1}'

        svc = service(complete=complete)
        response = svc.handle(dict(version=1, op="complete", system="Rules", input="Reviews"))
        self.assertEqual(response, dict(version=1, status="ok", model=Config().model, text='{"a": 1}'))
        self.assertEqual(seen, [("Reviews", "Rules", Config().complete_timeout)])

    def test_complete_refuses_a_broken_or_huge_request_without_a_call(self):
        svc = service(complete=lambda *args: self.fail("called"))
        for extra in ({}, dict(system="s"), dict(system="s", input=" "), dict(system=None, input="x"), dict(system="s", input=1)):
            self.assertEqual(svc.handle(dict(version=1, op="complete", **extra)),
                             dict(version=1, status="rejected", code="bad_request"))
        self.assertEqual(svc.handle(dict(version=1, op="complete", system="", input="x" * 512_001)),
                         dict(version=1, status="too_large", code="input_too_large"))

    def test_a_second_complete_waits_its_turn_and_logs_carry_no_text(self):
        running, release = threading.Event(), threading.Event()

        def complete(config, text, system, timeout):
            if text == "first secret":
                running.set()
                release.wait(5)
            return text + " answer"

        svc = service(complete=complete)
        answers = {}
        ask = lambda text: answers.__setitem__(text, svc.handle(dict(version=1, op="complete", system="", input=text)))
        with self.assertLogs("sheet_analyzer", "INFO") as logs:
            threads = [threading.Thread(target=ask, args=(text,)) for text in ("first secret", "second secret")]
            threads[0].start()
            running.wait(5)
            threads[1].start()
            self.assertNotIn("second secret", answers)
            release.set()
            for thread in threads:
                thread.join(5)
        self.assertEqual([answers[t]["text"] for t in ("first secret", "second secret")],
                         ["first secret answer", "second secret answer"])
        self.assertNotIn("secret", "\n".join(logs.output))

    def test_a_large_workbook_goes_with_fewer_students_and_is_checked_whole(self):
        students = fixtures.STUDENTS + [(200000 + n, f"Тестов{chr(1072 + n // 32 % 32)}{chr(1072 + n % 32)} Пример", n % 10, n % 7, None, None) for n in range(400)]
        data = fixtures.roster_xlsx(students)
        seen = []
        whole = Service(Config(), export_xlsx=lambda _: data, tab_list=lambda _: fixtures.TABS,
                        run_model=lambda config, text: seen.append(text) or model_answer(config, text))
        expected = whole.handle(request())
        self.assertEqual(expected["status"], "ok")

        limit = len(service_module.model.PROMPT) + len(seen[0]) // 3
        small = Service(Config(max_input_chars=limit), export_xlsx=lambda _: data, tab_list=lambda _: fixtures.TABS,
                        run_model=lambda config, text: seen.append(text) or model_answer(config, text))
        self.assertEqual(small.handle(request()), expected)
        self.assertLessEqual(len(service_module.model.PROMPT) + len(seen[1]), limit)
        roster = json.loads(seen[1])["sheets"][0]
        self.assertEqual(roster["rows"][0], json.loads(seen[0])["sheets"][0]["rows"][0])
        self.assertTrue(roster["omitted_student_rows"])

    def test_input_over_the_limit_is_too_large(self):
        svc = service()
        svc.config = Config(max_input_bytes=100)
        self.assertEqual(svc.handle(request()), dict(version=1, status="too_large", code="input_too_large"))

    def test_unexpected_error_is_internal_without_details_in_response_or_logs(self):
        def boom(config, text):
            raise RuntimeError("Тестов Тест Тестович 100001")
        with self.assertLogs("sheet_analyzer", "INFO") as logs:
            response = service(run_model=boom).handle(request())
        self.assertEqual(response, dict(version=1, status="rejected", code="internal"))
        self.assertNotIn("Тестов", "\n".join(logs.output))
        self.assertNotIn("100001", "\n".join(logs.output))

    def test_logs_carry_no_sheet_data(self):
        with self.assertLogs("sheet_analyzer", "INFO") as logs:
            service().handle(request())
        text = "\n".join(logs.output)
        for forbidden in ("Тестов", "100001", "student_", "ДЗ", "Ведомость", SHEET_ID):
            self.assertNotIn(forbidden, text)
        self.assertIn("status=ok", text)


class SocketTests(unittest.TestCase):
    def setUp(self):
        self.dir = tempfile.mkdtemp(prefix="sa-")
        self.path = os.path.join(self.dir, "a.sock")
        self.release = threading.Event()
        self.started = threading.Event()

        def slow_model(config, text):
            self.started.set()
            self.release.wait(10)
            return model_answer(config, text)

        config = Config(socket_path=self.path, io_timeout=2)
        self.server = server.Server(config, service(run_model=slow_model))
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    def tearDown(self):
        self.release.set()
        self.server.shutdown()
        self.server.server_close()
        os.rmdir(self.dir)

    def call(self, payload):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as client:
            client.settimeout(10)
            client.connect(self.path)
            client.sendall(payload)
            data = b""
            while not data.endswith(b"\n"):
                chunk = client.recv(65536)
                if not chunk:
                    break
                data += chunk
        self.assertTrue(data.endswith(b"\n"))
        self.assertEqual(data.count(b"\n"), 1)
        return json.loads(data)

    def test_socket_mode_is_0660(self):
        self.assertTrue(stat.S_ISSOCK(os.stat(self.path).st_mode))
        self.assertEqual(stat.S_IMODE(os.stat(self.path).st_mode), 0o660)

    def test_one_line_each_way(self):
        self.release.set()
        response = self.call(json.dumps(request("fingerprint")).encode() + b"\n")
        self.assertEqual(response["status"], "ok")
        self.assertNotIn("rule", response)

    def test_framing_errors(self):
        self.assertEqual(self.call(b"{not json\n"), dict(version=1, status="rejected", code="bad_request"))
        self.assertEqual(self.call(b"\xff\xfe\n"), dict(version=1, status="rejected", code="bad_request"))
        self.assertEqual(self.call(b"x" * (server.MAX_REQUEST_BYTES + 1) + b"\n"), dict(version=1, status="rejected", code="request_too_large"))

    def test_silent_client_times_out_without_a_crash(self):
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as client:
            client.settimeout(10)
            client.connect(self.path)
            self.assertEqual(client.recv(10), b"")  # server closes after io_timeout
        self.release.set()
        self.assertEqual(self.call(json.dumps(request("fingerprint")).encode() + b"\n")["status"], "ok")

    def test_second_concurrent_analyze_is_busy(self):
        results = []
        first = threading.Thread(target=lambda: results.append(self.call(json.dumps(request()).encode() + b"\n")))
        first.start()
        self.assertTrue(self.started.wait(10))
        self.assertEqual(self.call(json.dumps(request()).encode() + b"\n"), dict(version=1, status="busy", code="busy"))
        self.release.set()
        first.join(10)
        self.assertEqual(results[0]["status"], "ok")

    def test_stale_socket_file_is_replaced(self):
        self.server.server_close()
        with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as stale:
            stale.bind(self.path)
        replacement = server.Server(Config(socket_path=self.path), service())
        replacement.server_close()


if __name__ == "__main__":
    unittest.main()
