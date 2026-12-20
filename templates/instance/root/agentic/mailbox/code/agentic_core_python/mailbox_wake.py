from substrate import liveness
from substrate.ids import CONTEXT, check_continuity_id, matter_ids
from substrate.journal import append_trace
from substrate.port import WAKE_ATTEMPTS, BriquePort, resolve_params

CAP = "mailbox.wake"

# <brique:import name="/root/agentic/runtime/pilot.activate" signature="capacity" resolution="wrapper_internal">
# <brique:capacity name="mailbox.wake">
# <brique:section id="#root">
async def mailbox_wake(runtime, params):
    return await run(BriquePort(runtime, CAP, from_context="mailbox"), await resolve_params(params))
# </brique:capacity>


async def run(port, params):
    cid = check_continuity_id(params.get("continuity_id"))
    ids = matter_ids(cid)
    if "expected_run_id" in params:
        state = (await port.matter_read(ids.runtime)).content
        same_owner = state.get("run_id") == params["expected_run_id"]
        working = state.get("status") in ("running", "waiting")
        return {"wake": same_owner and working and await _wake_orphan(port, cid, params["expected_run_id"])}
    return {"wake": await _wake_if_needed(port, cid, ids)}


async def _wake_if_needed(port, cid, ids) -> bool:
    rt = (await port.matter_read(ids.runtime)).content
    # <brique:section id="#activate_if_idle">
    if rt["status"] == "idle":
        mbx = (await port.matter_read(ids.mailbox)).content
        # pending work, or the interrupted chain of a suspended run that is now resumable
        if any(e["status"] == "pending" for e in mbx["entries"]) or rt.get("current_message_id") or rt.get("active_wait_groups"):
            await _wake(port, cid)
            return True
        return False
    if rt["status"] in ("running", "waiting"):
        liveness.notify(cid)
        return await _wake_orphan(port, cid, rt.get("run_id"))
    return False   # suspended: no automatic wake


async def _wake(port, cid) -> None:
    """Ask for the activation without waiting for the run, and make a terminal wake failure visible when work still needs that wake."""
    async def failed(error) -> None:
        # A timeout or a broken connection has an unknown outcome. Re-read the durable state before claiming that work was not woken.
        rt, mbx = await port.matter_read_many([matter_ids(cid).runtime, matter_ids(cid).mailbox])
        state = rt.content
        work_waits = (state.get("status") == "idle" and
                      (any(e.get("status") == "pending" for e in mbx.content.get("entries", [])) or
                       state.get("current_message_id") or state.get("active_wait_groups")))
        if not work_waits:
            return
        details = (error or {}).get("details") if isinstance(error, dict) else None
        reason = str((details or {}).get("reason", "wake_failed"))
        event = "wake_refused" if reason in ("busy", "loop busy") else "wake_failed"
        content = {"event": event, "reason": reason}
        if event == "wake_refused":
            content["attempts"] = WAKE_ATTEMPTS
        if (details or {}).get("outcome"):
            content["outcome"] = details["outcome"]
        await append_trace(port, cid, "error", content)
    await port.wake(f"{CONTEXT}/runtime/pilot.activate", {"continuity_id": cid, "wake": True}, on_refused=failed)


async def _wake_orphan(port, cid, run_id) -> bool:
    """A running/waiting runtime whose run is not alive (here, or in the wrapper that holds it) is an orphan: recover it."""
    if await liveness.is_alive(port, cid, run_id):
        return False
    await _wake(port, cid)
    return True
