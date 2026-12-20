from substrate import continuity_store, inference_window
from substrate.errors import NotFound, Refused
from substrate.ids import CONTEXT, check_continuity_id, matter_ids
from substrate.locks import critical
from substrate.port import BriquePort, resolve_params

CAP = "continuity.remove_owned"

# <brique:capacity name="continuity.remove_owned">
# <brique:section id="#root">
async def continuity_remove_owned(runtime, params):
    port = BriquePort(runtime, CAP, from_context="continuity")
    params = await resolve_params(params)
    if not port.called_by(f"{CONTEXT}/continuity", "continuity.delete"):
        raise Refused("continuity.remove_owned requires the continuity.delete protocol")
    cid = check_continuity_id(params.get("continuity_id"))
    await _delete_owned(port, cid, matter_ids(cid))
    return {"continuity_id": cid}
# </brique:capacity>

async def _delete_owned(port, cid: str, ids) -> None:
    # runtime first: pilot.activate and mailbox.send fail on a missing runtime, so no new run can start
    async with critical(cid, yielding=port.yielding):
        # <brique:section id="#delete_runtime">
        # <brique:section id="#delete_mailbox">
        # <brique:section id="#delete_journal">
        # <brique:section id="#delete_continuity">
        for matter_id in (ids.runtime, ids.mailbox, ids.journal, ids.continuity):
            if await port.matter_exists(matter_id):
                try:
                    await port.matter_delete(matter_id)
                except NotFound:
                    pass
        continuity_store.forget(port, cid)               # the in-memory continuity goes with its Matters
        inference_window.clear(cid)                      # a reservation never outlives the continuity
