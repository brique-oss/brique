# Copyright 2026 Nicolas Cassan
# Licensed under the Apache License, Version 2.0.

"""The transitions of the preparation of constraint.prepare (capacity/constraint.prepare_step.json): begin, formalized, validated, evaluated.

Deterministic and stateless: every decision comes from the event and the state given back by the plan; nothing is kept here, no
LLM is asked, no Matter is written. The result is a constraint_problem_preparation in one pilot message for the sender of the task.
"""
from __future__ import annotations

import json
from typing import Any, Dict, List, Optional

FORMALIZER_STATUSES = ("formalized", "insufficient_information", "ambiguous", "unsupported")
EVALUATOR_STATUSES = ("accepted", "correction_required", "blocked")
BLOCKERS = (("missing_information", "insufficient_information"), ("ambiguity", "ambiguous"), ("schema_limitation", "unsupported"))
TASK_FIELDS = ("problem", "objective", "knowledge", "evaluation", "max_corrections")
MAX_CORRECTIONS = 5


class Refusal(ValueError):
    """An input the preparation cannot take: a malformed task, an unknown event, an inconsistent model output."""


def _text(value: Any) -> bool:
    return isinstance(value, str) and bool(value.strip())


# ---------------------------------------------------------------- #begin
def task_of(message: Any) -> Dict[str, Any]:
    if not isinstance(message, dict):
        raise Refusal("message is required: the task message { from, content }")
    content = message.get("content")
    if isinstance(content, str):
        try:
            content = json.loads(content)
        except ValueError as exc:
            raise Refusal("the task is a constraint_problem_task object, or that object as JSON text") from exc
    if not isinstance(content, dict):
        raise Refusal("the task is a constraint_problem_task object")
    unknown = sorted(set(content) - set(TASK_FIELDS))
    if unknown:
        raise Refusal(f"unknown task fields: {', '.join(unknown)}")
    if not _text(content.get("problem")) or not _text(content.get("objective")):
        raise Refusal("problem and objective are nonempty strings")
    knowledge = content.get("knowledge", {})
    knowledge = {} if knowledge is None else knowledge
    if not isinstance(knowledge, dict):
        raise Refusal("knowledge is an object")
    evaluation = content.get("evaluation", False)                  # off by default: the decision of 29 November 2026
    evaluation = False if evaluation is None else evaluation
    if not isinstance(evaluation, bool):
        raise Refusal("evaluation is a boolean")
    corrections = content.get("max_corrections", 2)
    corrections = 2 if corrections is None else corrections
    if isinstance(corrections, bool) or not isinstance(corrections, int) or not 0 <= corrections <= MAX_CORRECTIONS:
        raise Refusal(f"max_corrections is an integer from 0 to {MAX_CORRECTIONS}")
    return {"problem": content["problem"], "objective": content["objective"], "knowledge": knowledge, "evaluation": evaluation,
            "max_corrections": corrections}


def begin(message: Any) -> Dict[str, Any]:
    task = task_of(message)
    reply_to = message.get("from") if isinstance(message.get("from"), str) and message.get("from") else "user"
    state = {"task": task, "reply_to": reply_to, "attempt": 0, "previous_candidate": None, "diagnostics": [],
             "candidate": None, "validation": None, "evaluation": None}
    return _formalize(state)


# ---------------------------------------------------------------- the phases
def _source(state: Dict[str, Any]) -> Dict[str, Any]:
    task = state["task"]
    return {"problem": task["problem"], "objective": task["objective"], "knowledge": task["knowledge"]}


def _formalize(state: Dict[str, Any]) -> Dict[str, Any]:
    data = dict(_source(state), attempt=state["attempt"], previous_candidate=state["previous_candidate"], diagnostics=state["diagnostics"])
    return _step("formalize", state, formalize_data=data)


def _step(phase: str, state: Dict[str, Any], *, formalize_data=None, evaluate_data=None, candidate=None, messages=None) -> Dict[str, Any]:
    return {"phase": phase, "state": state, "formalize_data": formalize_data or {}, "evaluate_data": evaluate_data or {},
            "candidate": candidate, "messages": messages or []}


def _done(state: Dict[str, Any], status: str, *, formalization: Any, issues: List[Any], evaluation: Dict[str, Any]) -> Dict[str, Any]:
    result = {"status": status, "formalization": formalization, "validation": state["validation"], "evaluation": evaluation,
              "corrections": state["attempt"], "issues": issues}
    return _step("done", state, messages=[{"to": state["reply_to"], "kind": "user", "content": result}])


def _not_performed() -> Dict[str, Any]:
    return {"performed": False, "status": "not_performed", "issues": []}


def _correct(state: Dict[str, Any], diagnostics: List[Any], evaluation: Dict[str, Any]) -> Dict[str, Any]:
    """Another attempt with these diagnostics, or correction_limit when the budget is used."""
    if state["attempt"] >= state["task"]["max_corrections"]:
        return _done(state, "correction_limit", formalization=None, issues=diagnostics, evaluation=evaluation)
    revised = dict(state, attempt=state["attempt"] + 1, previous_candidate=state["candidate"], diagnostics=diagnostics,
                   candidate=None, validation=None, evaluation=None)           # a judgement never outlives its candidate
    return _formalize(revised)


# ---------------------------------------------------------------- #formalized
def canonical(candidate: Any) -> Any:
    """The candidate without an explicit null objectives or property: the canonical solver input omits what is absent (reasoning_z3.md 1.2)."""
    if isinstance(candidate, dict):
        candidate = {k: v for k, v in candidate.items() if not (k in ("objectives", "property") and v is None)}
    return candidate


# ---------------------------------------------------------------- #formalized
def formalized(state: Dict[str, Any], output: Any) -> Dict[str, Any]:
    if not isinstance(output, dict) or output.get("status") not in FORMALIZER_STATUSES:
        raise Refusal("the formalizer output has no known status")
    issues = output.get("issues") or []
    if not isinstance(issues, list):
        raise Refusal("the formalizer issues are a list")
    if output["status"] != "formalized":
        if not issues:
            raise Refusal(f"the formalizer reports {output['status']} without any issue")
        return _done(dict(state, candidate=None), output["status"], formalization=None, issues=issues, evaluation=_not_performed())
    text = output.get("candidate_json")
    if not isinstance(text, str) or not text.strip():
        raise Refusal("the formalizer reports formalized without a candidate")
    try:
        candidate = canonical(json.loads(text))
    except ValueError as exc:                                         # correctable: the formalizer is told exactly what is wrong
        current = dict(state, candidate=None, validation=None, evaluation=None)
        diagnostic = {"code": "invalid_candidate_json", "path": "", "message": f"candidate_json is not valid JSON: {exc}"}
        return _correct(current, [diagnostic], _not_performed())
    return _step("validate", dict(state, candidate=candidate, validation=None, evaluation=None), candidate=candidate)


# ---------------------------------------------------------------- #validated
def validated(state: Dict[str, Any], validation: Any) -> Dict[str, Any]:
    if not isinstance(validation, dict) or not isinstance(validation.get("valid"), bool):
        raise Refusal("validation is the report of logic.validate { valid, errors }")
    state = dict(state, validation={"valid": validation["valid"], "errors": list(validation.get("errors") or [])})
    if not validation["valid"]:
        return _correct(state, state["validation"]["errors"], _not_performed())
    if not state["task"]["evaluation"]:
        skipped = {"performed": False, "status": "skipped", "issues": []}
        return _done(state, "ready", formalization=state["candidate"], issues=[], evaluation=skipped)
    data = dict(_source(state), attempt=state["attempt"], candidate=state["candidate"])
    return _step("evaluate", state, evaluate_data=data)


# ---------------------------------------------------------------- #evaluated
def _blocked_status(issues: List[Any]) -> Optional[str]:
    kinds = {i.get("kind") for i in issues if isinstance(i, dict)}
    for kind, status in BLOCKERS:
        if kind in kinds:
            return status
    return None


def evaluated(state: Dict[str, Any], output: Any) -> Dict[str, Any]:
    if not isinstance(output, dict) or output.get("status") not in EVALUATOR_STATUSES:
        raise Refusal("the evaluator output has no known status")
    issues = output.get("issues")
    if not isinstance(issues, list):
        raise Refusal("the evaluator issues are a list")
    status = output["status"]
    judgement = {"performed": True, "status": status, "issues": issues}
    if status == "accepted":
        if issues:
            raise Refusal("the evaluator accepts a candidate while reporting issues")
        state = dict(state, evaluation=judgement)
        return _done(state, "ready", formalization=state["candidate"], issues=[], evaluation=judgement)
    if not issues:
        raise Refusal(f"the evaluator reports {status} without any issue")
    state = dict(state, evaluation=judgement)
    if status == "blocked":
        final = _blocked_status(issues)
        if final is None:
            raise Refusal("the evaluator blocks without a missing_information, ambiguity or schema_limitation issue")
        return _done(state, final, formalization=None, issues=issues, evaluation=judgement)
    return _correct(state, issues, judgement)


def advance(event: Any, *, message: Any = None, state: Any = None, output: Any = None, validation: Any = None) -> Dict[str, Any]:
    # <brique:section id="#begin">
    if event == "begin":
        return begin(message)
    if not isinstance(state, dict) or not isinstance(state.get("task"), dict):
        raise Refusal("state is required: the state returned by the previous step")
    # <brique:section id="#formalized">
    if event == "formalized":
        return formalized(state, output)
    # <brique:section id="#validated">
    if event == "validated":
        return validated(state, validation)
    # <brique:section id="#evaluated">
    if event == "evaluated":
        return evaluated(state, output)
    # <brique:section id="#refuse">
    raise Refusal(f"unknown event {event!r}: begin, formalized, validated or evaluated")
