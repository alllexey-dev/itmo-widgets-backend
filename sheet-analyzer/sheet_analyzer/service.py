"""Protocol operations: fingerprint, analyze and complete. Logs carry only statuses, codes, sizes and durations."""
import hashlib
import logging
import threading
import time

from . import download, model, validate, workbook
from .errors import Failure

VERSION = 1
# Bump when a validator change can turn a verdict around; the prompt's own hash is mixed in by itself.
RULES_REVISION = 2
log = logging.getLogger("sheet_analyzer")


def _revision():
    return hashlib.sha256(f"{RULES_REVISION}\n{model.PROMPT}".encode()).hexdigest()


def revised_fingerprint(wb):
    """The workbook structure plus the analyzer's revision, so Backend re-analyses a sheet after a prompt or rule change."""
    return hashlib.sha256(f"{workbook.fingerprint(wb)}\n{_revision()}".encode()).hexdigest()


def failure(status, code):
    return dict(version=VERSION, status=status, code=code)


class Service:
    def __init__(self, config, export_xlsx=download.export_xlsx, tab_list=download.tab_list, run_model=model.run,
                 complete=model.complete):
        self.config = config
        self.export_xlsx = export_xlsx
        self.tab_list = tab_list
        self.run_model = run_model
        self.complete = complete
        # One run per operation at a time. A concurrent sheet operation gets busy instead of queueing; a completion
        # waits its turn, because two environments start their nightly runs at the same minute.
        self.locks = dict(fingerprint=threading.Lock(), analyze=threading.Lock(), complete=threading.Lock())

    def handle(self, request):
        started = time.monotonic()
        op = request.get("op") if isinstance(request, dict) else None
        try:
            response = self._dispatch(request)
        except Failure as error:
            response = failure(error.status, error.code)
        except Exception as error:  # never a stack trace or sheet data on the wire or in logs
            log.error("op=%s internal_error=%s", op if op in self.locks else "-", type(error).__name__)
            response = failure("rejected", "internal")
        log.info("op=%s status=%s code=%s ms=%d", op if op in self.locks else "-", response["status"],
                 response.get("code", "-"), (time.monotonic() - started) * 1000)
        return response

    def _dispatch(self, request):
        if not isinstance(request, dict) or request.get("version") != VERSION:
            raise Failure("rejected", "bad_version")
        op = request.get("op")
        if op not in self.locks:
            raise Failure("rejected", "bad_op")
        if op == "complete":
            return self._complete(request.get("system"), request.get("input"))
        sheet_id = download.check_sheet_id(request.get("sheet_id"))
        lock = self.locks[op]
        if not lock.acquire(blocking=False):
            raise Failure("busy", "busy")
        try:
            return self._fingerprint(sheet_id) if op == "fingerprint" else self._analyze(sheet_id)
        finally:
            lock.release()

    def _complete(self, system, text):
        if not isinstance(system, str) or not isinstance(text, str) or not text.strip():
            raise Failure("rejected", "bad_request")
        size = len(system.encode("utf-8")) + len(text.encode("utf-8"))
        if size > self.config.max_complete_bytes:
            raise Failure("too_large", "input_too_large")
        if not self.locks["complete"].acquire(timeout=self.config.complete_wait):
            raise Failure("busy", "busy")
        try:
            answer = self.complete(self.config, text, system, self.config.complete_timeout)
        finally:
            self.locks["complete"].release()
        log.info("input_bytes=%d answer_bytes=%d", size, len(answer.encode("utf-8")))
        return dict(version=VERSION, status="ok", model=self.config.model, text=answer)

    def _load(self, sheet_id):
        data = self.export_xlsx(sheet_id)
        log.info("xlsx_bytes=%d", len(data))
        return workbook.load(data)

    def _fingerprint(self, sheet_id):
        return dict(version=VERSION, status="ok", fingerprint=revised_fingerprint(self._load(sheet_id)))

    def _fits(self, text):
        return (len(model.PROMPT) + len(text) <= self.config.max_input_chars
                and len(text.encode("utf-8")) <= self.config.max_input_bytes)

    def _analyze(self, sheet_id):
        wb = self._load(sheet_id)
        tabs = self.tab_list(sheet_id)
        fingerprint = revised_fingerprint(wb)
        packed = workbook.pack(wb, tabs, hashlib.sha256(sheet_id.encode()).hexdigest()[:12])
        del wb
        size = len(packed.text.encode("utf-8"))
        text, left_out = workbook.excerpt(packed, self._fits)
        log.info("tabs=%d sheets=%d input_bytes=%d sent_bytes=%d students_left_out=%d", len(tabs),
                 len(packed.book["sheets"]), size, len(text.encode("utf-8")), left_out)
        started = time.monotonic()
        answer = self.run_model(self.config, text)
        log.info("model_ms=%d answer_routes=%d", (time.monotonic() - started) * 1000,
                 len(answer.get("routes") or []) if isinstance(answer.get("routes"), list) else 0)
        # Against the whole workbook, whatever part of it the model saw.
        rule = validate.build_rule(answer, packed)
        log.info("valid_routes=%d", len(rule["routes"]))
        return dict(version=VERSION, status="ok", fingerprint=fingerprint, rule=rule)
