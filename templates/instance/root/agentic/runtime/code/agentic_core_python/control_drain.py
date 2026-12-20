from substrate import continuity_store
from substrate.controls import DELETED, apply_at_safe_point, parse_control
from substrate.errors import Refused
from substrate.ids import CONTEXT, check_continuity_id, matter_ids
from substrate.port import BriquePort, resolve_params

CAP = "control.drain"

# <brique:import name="/root/agentic/mailbox/mailbox.read" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/mailbox/mailbox.ack" signature="capacity" resolution="wrapper_internal">
# <brique:import name="/root/agentic/continuity/continuity.delete" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="control.drain">
# <brique:section id="#root">
async def control_drain(runtime, params):
    port = BriquePort(runtime, CAP, from_context="runtime")
    params = await resolve_params(params)
    if not any(port.called_by(f"{CONTEXT}/runtime", parent) for parent in ("pilot.activate", "pilot.run")):
        raise Refused("control.drain requires the active pilot protocol")
    cid = check_continuity_id(params.get("continuity_id"))
    ids = matter_ids(cid)
    run_id = params.get("run_id")
    state = (await port.matter_read(ids.runtime)).content
    if not run_id or state.get("run_id") != run_id:
        raise Refused("the run no longer owns the continuity")
    async with port.keepalive():
        return {"status": await drain(port, cid, ids, run_id)}
# </brique:capacity>


async def drain(port, cid, ids, run_id: str) -> str:
    """Claim, apply and acknowledge pending controls one at a time, in seq order, until none remains."""
    applied = False
    while True:
        # <brique:section id="#read_control">
        got = await port.call_capacity(f"{CONTEXT}/mailbox/mailbox.read", {"continuity_id": cid, "run_id": run_id, "priority": "control"})
        message_id = got.get("message_id")
        if message_id is None:
            return "changed" if applied else "none"
        # <brique:section id="#load_control">
        message = (await continuity_store.get(port, cid)).message(message_id)
        action, content = parse_control(message["content"])
        # <brique:section id="#apply_control">
        # <brique:section id="#suspend">
        # <brique:section id="#resume">
        # <brique:section id="#set_intention">
        # <brique:section id="#set_pilot">
        # <brique:section id="#delete">
        verdict = await apply_at_safe_point(port, cid, ids, run_id, action, content)
        # <brique:section id="#acknowledge_unless_deleted">
        if verdict == DELETED:
            # <brique:section id="#terminal_delete">
            return "deleted"          # terminal: the mailbox disappeared with the continuity, no ack
        # <brique:section id="#ack_control">
        await port.call_capacity(f"{CONTEXT}/mailbox/mailbox.ack", {"continuity_id": cid, "message_id": message_id, "run_id": run_id})
        applied = True
        if action == "suspend":
            return "suspended"
