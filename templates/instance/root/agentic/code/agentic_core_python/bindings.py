from __future__ import annotations

import functools
import importlib.util
import sys
import json
from pathlib import Path
from capacity_errors import typed
from typing import Any

THIS_DIR = Path(__file__).resolve().parent
AGENTIC_DIR = THIS_DIR.parents[1]
# The capacities of the subcontext memory are served by this same wrapper; their code lives in the subcontext's own tree.
MEMORY_CODE = "../../memory/code/agentic_core_python"
# The capacities of the subcontext requirement too.
REQUIREMENT_CODE = "../../requirement/code/agentic_core_python"


def _load(rel_path: str, symbol: str):
    p = THIS_DIR / rel_path
    spec = importlib.util.spec_from_file_location(p.stem, p)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return getattr(module, symbol)


diagnostic = _load("diagnostic.py", "install")
diagnostic()          # kill -USR1 <pid of the wrapper> writes what every task awaits (see diagnostic.py)

continuity_create = _load("../../continuity/code/agentic_core_python/continuity_create.py", "continuity_create")
continuity_delete = _load("../../continuity/code/agentic_core_python/continuity_delete.py", "continuity_delete")
continuity_project = _load("../../continuity/code/agentic_core_python/continuity_project.py", "continuity_project")
continuity_stranded = _load("../../continuity/code/agentic_core_python/continuity_stranded.py", "continuity_stranded")
continuity_succeed = _load("../../continuity/code/agentic_core_python/continuity_succeed.py", "continuity_succeed")
input_answer = _load("../../input/code/agentic_core_python/input_answer.py", "input_answer")
input_request = _load("../../input/code/agentic_core_python/input_request.py", "input_request")
mailbox_send = _load("../../mailbox/code/agentic_core_python/mailbox_send.py", "mailbox_send")
mailbox_read = _load("../../mailbox/code/agentic_core_python/mailbox_read.py", "mailbox_read")
mailbox_ack = _load("../../mailbox/code/agentic_core_python/mailbox_ack.py", "mailbox_ack")
mailbox_release = _load("../../mailbox/code/agentic_core_python/mailbox_release.py", "mailbox_release")
memory_memorize = _load(MEMORY_CODE + "/memory_memorize.py", "memory_memorize")
memory_perceive = _load(MEMORY_CODE + "/memory_perceive.py", "memory_perceive")
memory_prepare = _load(MEMORY_CODE + "/memory_prepare.py", "memory_prepare")
memory_read = _load(MEMORY_CODE + "/memory_read.py", "memory_read")
requirement_emit = _load(REQUIREMENT_CODE + "/requirement_emit.py", "requirement_emit")
requirement_perceive = _load(REQUIREMENT_CODE + "/requirement_perceive.py", "requirement_perceive")
requirement_prepare = _load(REQUIREMENT_CODE + "/requirement_prepare.py", "requirement_prepare")
requirement_read = _load(REQUIREMENT_CODE + "/requirement_read.py", "requirement_read")
requirement_resolve = _load(REQUIREMENT_CODE + "/requirement_resolve.py", "requirement_resolve")
prompt_compose = _load("../../prompt/code/agentic_core_python/prompt_compose.py", "prompt_compose")
decision_normalize = _load("../../decision/code/agentic_core_python/decision_normalize.py", "decision_normalize")
decision_validate = _load("../../decision/code/agentic_core_python/decision_validate.py", "decision_validate")
pilot_activate = _load("../../runtime/code/agentic_core_python/pilot_activate.py", "pilot_activate")
pilot_infer = _load("../../cognition/code/agentic_core_python/pilot_infer.py", "pilot_infer")
pilot_launch = _load("../../runtime/code/agentic_core_python/pilot_launch.py", "pilot_launch")
reading_mark = _load("../../continuity/code/agentic_core_python/reading_mark.py", "reading_mark")
liveness_answer = _load("../../runtime/code/agentic_core_python/liveness_answer.py", "liveness_answer")
memory_candidate_validate = _load("../../memory/code/agentic_core_python/memory_candidate_validate.py", "memory_candidate_validate")
memory_document_compose = _load("../../memory/code/agentic_core_python/memory_document_compose.py", "memory_document_compose")
requirement_candidate_validate = _load("../../requirement/code/agentic_core_python/requirement_candidate_validate.py", "requirement_candidate_validate")
requirement_document_compose = _load("../../requirement/code/agentic_core_python/requirement_document_compose.py", "requirement_document_compose")
projection_select = _load("../../continuity/code/agentic_core_python/projection_select.py", "projection_select")
continuity_materialize = _load("../../continuity/code/agentic_core_python/continuity_materialize.py", "continuity_materialize")
mailbox_route = _load("../../mailbox/code/agentic_core_python/mailbox_route.py", "mailbox_route")
mailbox_wake = _load("../../mailbox/code/agentic_core_python/mailbox_wake.py", "mailbox_wake")
continuity_unlink = _load("../../continuity/code/agentic_core_python/continuity_unlink.py", "continuity_unlink")
continuity_remove_owned = _load("../../continuity/code/agentic_core_python/continuity_remove_owned.py", "continuity_remove_owned")
control_drain = _load("../../runtime/code/agentic_core_python/control_drain.py", "control_drain")
decision_apply = _load("../../decision/code/agentic_core_python/decision_apply.py", "decision_apply")
request_compose = _load("../../cognition/code/agentic_core_python/request_compose.py", "request_compose")
inference_decide = _load("../../cognition/code/agentic_core_python/inference_decide.py", "inference_decide")
memory_evocation_perceive = _load("../../memory/code/agentic_core_python/memory_evocation_perceive.py", "memory_evocation_perceive")
memory_evocation_record = _load("../../memory/code/agentic_core_python/memory_evocation_record.py", "memory_evocation_record")
pilot_run = _load("../../runtime/code/agentic_core_python/pilot_run.py", "pilot_run")
vocabulary_collect = _load("../../cognition/code/agentic_core_python/vocabulary_collect.py", "vocabulary_collect")
pilot_step = _load("../../runtime/code/agentic_core_python/pilot_step.py", "pilot_step")
# Each wrapper answers for its own runs under a name of its own: the other one asks it before taking a continuity over.
LIVENESS = tuple(f"liveness.{name}" for name in ("agentic_core_python", "agentic_core_rust"))


def served_here(context: str, name: str, wrapper: str) -> bool:
    """A capacity is bound in the wrapper its descriptor names (brique.wrapper): agentic_core_python and agentic_core_rust each serve the
    capacities given to them, so that the runtime knows which calls stay in this process (a large parameter as @object) and which go to the
    other wrapper (@file). A change of mapping takes effect when the wrappers restart."""
    path = AGENTIC_DIR / context / "capacity" / f"{name}.json"
    try:
        with open(path, encoding="utf-8") as handle:
            brique = json.load(handle).get("brique") or {}
    except (OSError, ValueError):
        return False
    return not wrapper or brique.get("wrapper") == wrapper


def build_bindings(runtime) -> dict[str, Any]:
    bind = lambda capacity, rt: typed(capacity, rt)   # noqa: E731
    wrapper = str(getattr(runtime, "wrapper_name", "") or "")
    capacities = {
        ("runtime", "pilot.step"): bind(pilot_step, runtime),
        ("cognition", "vocabulary.collect"): bind(vocabulary_collect, runtime),
        ("runtime", "pilot.run"): bind(pilot_run, runtime),
        ("memory", "memory.evocation.record"): bind(memory_evocation_record, runtime),
        ("memory", "memory.evocation.perceive"): bind(memory_evocation_perceive, runtime),
        ("cognition", "inference.decide"): bind(inference_decide, runtime),
        ("cognition", "request.compose"): bind(request_compose, runtime),
        ("decision", "decision.apply"): bind(decision_apply, runtime),
        ("runtime", "control.drain"): bind(control_drain, runtime),
        ("continuity", "continuity.remove_owned"): bind(continuity_remove_owned, runtime),
        ("continuity", "continuity.unlink"): bind(continuity_unlink, runtime),
        ("mailbox", "mailbox.wake"): bind(mailbox_wake, runtime),
        ("mailbox", "mailbox.route"): bind(mailbox_route, runtime),
        ("continuity", "continuity.materialize"): bind(continuity_materialize, runtime),
        ("continuity", "projection.select"): bind(projection_select, runtime),
        ("requirement", "requirement.document.compose"): bind(requirement_document_compose, runtime),
        ("requirement", "requirement.candidate.validate"): bind(requirement_candidate_validate, runtime),
        ("memory", "memory.document.compose"): bind(memory_document_compose, runtime),
        ("memory", "memory.candidate.validate"): bind(memory_candidate_validate, runtime),
        ("continuity", "continuity.create"): bind(continuity_create, runtime),
        ("continuity", "continuity.delete"): bind(continuity_delete, runtime),
        ("continuity", "continuity.project"): bind(continuity_project, runtime),
        ("continuity", "continuity.succeed"): bind(continuity_succeed, runtime),
        ("continuity", "continuity.stranded"): bind(continuity_stranded, runtime),
        ("input", "input.answer"): bind(input_answer, runtime),
        ("input", "input.request"): bind(input_request, runtime),
        ("mailbox", "mailbox.send"): bind(mailbox_send, runtime),
        ("mailbox", "mailbox.read"): bind(mailbox_read, runtime),
        ("mailbox", "mailbox.ack"): bind(mailbox_ack, runtime),
        ("mailbox", "mailbox.release"): bind(mailbox_release, runtime),
        ("memory", "memory.memorize"): bind(memory_memorize, runtime),
        ("memory", "memory.perceive"): bind(memory_perceive, runtime),
        ("memory", "memory.prepare"): bind(memory_prepare, runtime),
        ("memory", "memory.read"): bind(memory_read, runtime),
        ("requirement", "requirement.emit"): bind(requirement_emit, runtime),
        ("requirement", "requirement.perceive"): bind(requirement_perceive, runtime),
        ("requirement", "requirement.prepare"): bind(requirement_prepare, runtime),
        ("requirement", "requirement.read"): bind(requirement_read, runtime),
        ("requirement", "requirement.resolve"): bind(requirement_resolve, runtime),
        ("prompt", "prompt.compose"): bind(prompt_compose, runtime),
        ("decision", "decision.normalize"): bind(decision_normalize, runtime),
        ("decision", "decision.validate"): bind(decision_validate, runtime),
        ("runtime", "pilot.activate"): bind(pilot_activate, runtime),
        ("cognition", "pilot.infer"): bind(pilot_infer, runtime),
        ("runtime", "pilot.launch"): bind(pilot_launch, runtime),
        ("continuity", "reading.mark"): bind(reading_mark, runtime),
    }
    capacities.update({("runtime", name): bind(liveness_answer, runtime) for name in LIVENESS})
    return {
        "capacities": {key: run for key, run in capacities.items() if served_here(key[0], key[1], wrapper)},
        "matters": {},
        "shutdown": [],
    }
