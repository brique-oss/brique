"""Python unittest execution with per-test observations and bounded cleanup."""
from __future__ import annotations

import contextlib
import io
import sys
import time
import unittest
from dataclasses import dataclass
from pathlib import Path
from typing import Any


class RecordingResult(unittest.TestResult):
    def __init__(self) -> None:
        super().__init__()
        self.records: dict[str, dict[str, Any]] = {}
        self.started: dict[str, float] = {}

    @staticmethod
    def _id(test: unittest.case.TestCase) -> str:
        return test.id()

    def startTest(self, test):
        super().startTest(test)
        key = self._id(test)
        self.started[key] = time.monotonic()
        self.records[key] = {"test_id": key, "status": "running", "duration_ms": 0}

    def stopTest(self, test):
        key = self._id(test)
        record = self.records.setdefault(key, {"test_id": key, "status": "unknown"})
        record["duration_ms"] = round((time.monotonic() - self.started.pop(key, time.monotonic())) * 1000, 3)
        super().stopTest(test)

    def addSuccess(self, test):
        super().addSuccess(test)
        self.records[self._id(test)]["status"] = "passed"

    def addFailure(self, test, err):
        super().addFailure(test, err)
        self.records[self._id(test)].update(status="failed", detail=self._exc_info_to_string(err, test))

    def addError(self, test, err):
        super().addError(test, err)
        self.records[self._id(test)].update(status="error", detail=self._exc_info_to_string(err, test))

    def addSubTest(self, test, subtest, err):
        super().addSubTest(test, subtest, err)
        if err is not None:
            record = self.records[self._id(test)]
            status = "failed" if issubclass(err[0], test.failureException) else "error"
            if record["status"] != "error":
                record["status"] = status
            detail = f"{subtest.id()}\n{self._exc_info_to_string(err, test)}"
            record["detail"] = (record.get("detail", "") + "\n" + detail).strip()

    def addSkip(self, test, reason):
        super().addSkip(test, reason)
        self.records[self._id(test)].update(status="skipped", detail=reason)

    def addExpectedFailure(self, test, err):
        super().addExpectedFailure(test, err)
        self.records[self._id(test)].update(status="expected_failure", detail=self._exc_info_to_string(err, test))

    def addUnexpectedSuccess(self, test):
        super().addUnexpectedSuccess(test)
        self.records[self._id(test)]["status"] = "unexpected_success"


@dataclass
class Execution:
    tests: list[dict[str, Any]]
    errors: list[dict[str, Any]]
    output: str = ""


def run_tests(roots: list[Path], pattern: str = "test*.py") -> Execution:
    """Run each discovered root in-process; caller runs this function in a worker thread."""
    records: list[dict[str, Any]] = []
    errors: list[dict[str, Any]] = []
    captured = io.StringIO()
    for root in roots:
        before_modules = set(sys.modules)
        # A contractual ``test/`` directory is intentionally not a Python
        # package. Make the directory itself the discovery/import root so
        # unittest does not require an architectural ``__init__.py`` merely
        # to execute Context-owned tests.
        import_root = root
        sys.path.insert(0, str(import_root))
        try:
            with contextlib.redirect_stdout(captured), contextlib.redirect_stderr(captured):
                suite = unittest.defaultTestLoader.discover(str(root), pattern=pattern, top_level_dir=str(import_root))
                result = RecordingResult()
                suite.run(result)
            records.extend(result.records.values())
            for record in result.records.values():
                if record["status"] == "error" and record["test_id"].startswith("unittest.loader._FailedTest."):
                    errors.append({"kind": "test_discovery", "path": str(root), "message": record.get("detail", "test module import failed")})
            if not result.testsRun:
                errors.append({"kind": "test_execution", "path": str(root), "message": "no tests were executed"})
        except BaseException as exc:
            errors.append({"kind": "test_execution", "path": str(root), "message": f"{type(exc).__name__}: {exc}"})
        finally:
            if sys.path and sys.path[0] == str(import_root):
                sys.path.pop(0)
            # Test modules are owner-controlled executable code. Remove only modules
            # imported by this run so another validation observes current files.
            for name in set(sys.modules) - before_modules:
                module = sys.modules.get(name)
                source = str(getattr(module, "__file__", "") or "")
                if source.startswith(str(import_root)):
                    sys.modules.pop(name, None)
    return Execution(records, errors, captured.getvalue()[-16000:])


def associated_results(test_ids: set[str], records: list[dict[str, Any]]) -> list[dict[str, Any]]:
    """Relate static ids to unittest ids while retaining one record per declared test."""
    result: list[dict[str, Any]] = []
    for test_id in sorted(test_ids):
        candidates = [record for record in records if record["test_id"].endswith(test_id)]
        if len(candidates) == 1:
            result.append({**candidates[0], "declared_test_id": test_id})
        elif not candidates:
            result.append({"test_id": test_id, "declared_test_id": test_id, "status": "not_executed", "duration_ms": 0})
        else:
            result.append({
                "test_id": test_id,
                "declared_test_id": test_id,
                "status": "ambiguous",
                "matches": [item["test_id"] for item in candidates],
                "duration_ms": 0,
            })
    return result
