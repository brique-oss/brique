from __future__ import annotations
from substrate import remote
from substrate.errors import AgenticError, NotFound
from substrate.journal import append_trace
from substrate.port import BriquePort, resolve_params
from pilot_activate import Ctx, owned_context, VOCABULARY_QUERY, COGNITION_PATH

CAP = "vocabulary.collect"

# <brique:capacity name="vocabulary.collect">
# <brique:section id="#root">
async def vocabulary_collect(runtime, params):
    params = await resolve_params(params)
    ctx = await owned_context(BriquePort(runtime, CAP, from_context="cognition"), params)
    await collect(ctx)
    return {"vocabulary": ctx.cognitive_vocabulary, "unavailable": ctx.cognitive_unavailable,
            "message": ctx.cognitive_message, "instances": ctx.cognitive_instances}
# </brique:capacity>

async def collect(ctx: Ctx) -> None:
    """The cognitive vocabulary of the world: one vocabulary.query on the branch objective.cognition, made by the runtime, never by the model.
    Only a pilot_definition receives it: a Capacity pilot is a deterministic workflow, and a cognitive activity it needs is a sub-continuity
    with a pilot_definition, which collects at its own activation.
    An absent branch (not_found) is an empty vocabulary; any other failure (projection unavailable, refusal) leaves it unknown, said to the journal and
    to the model, and the activity goes on."""
    instances = remote.addresses(ctx.pilot) if ctx.capacity_ref is None else []
    if instances:                                    # remote_instances: one merged vocabulary over every instance, with who answered
        params = {"axis": "objective", "path": COGNITION_PATH}
        call = lambda ref, timeout: ctx.port.call_capacity_response(ref, params, to_type="reflexive", timeout_s=timeout)   # noqa: E731
        answers = await remote.ask_all(call, VOCABULARY_QUERY, [remote.LOCAL] + instances, remote.timeout_of(ctx.pilot))
        # <brique:section id="#merge_vocabulary">
        response = remote.discovery_response(VOCABULARY_QUERY, params, answers)
        connected, not_connected = remote.connection(answers)
        ctx.cognitive_instances = {"connected": connected, "not_connected": not_connected}
        if response["status"] == "ok":
            ctx.cognitive_vocabulary = response["payload"]["vocabulary"]
            return
        ctx.cognitive_unavailable, ctx.cognitive_message = "unavailable", response["error"]["message"]
        await append_trace(ctx.port, ctx.cid, "event", {"event": "cognitive_vocabulary_unavailable", "reason": ctx.cognitive_unavailable,
                                                         "message": ctx.cognitive_message, "not_connected": not_connected})
        return
    try:
        out = await ctx.port.call_capacity(VOCABULARY_QUERY, {"axis": "objective", "path": COGNITION_PATH}, to_type="reflexive")
    except NotFound:
        # the branch does not exist (path_not_found): to a wrapper the engine says every absence the same way, without its reason, and
        # a refusal comes back as unauthorized, never as not_found
        ctx.cognitive_vocabulary = {}
        return
    except AgenticError as exc:
        ctx.cognitive_unavailable, ctx.cognitive_message = exc.reason, exc.message
    else:
        value = out.get("vocabulary") if isinstance(out, dict) else None
        ctx.cognitive_vocabulary = value if isinstance(value, dict) else {}
        return
    await append_trace(ctx.port, ctx.cid, "event", {"event": "cognitive_vocabulary_unavailable", "reason": ctx.cognitive_unavailable,
                                                     "message": ctx.cognitive_message})
