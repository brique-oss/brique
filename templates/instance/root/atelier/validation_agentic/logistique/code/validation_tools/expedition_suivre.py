from __future__ import annotations

import asyncio
from support import audit, param, failure, Port
from world import SHIPMENTS


# <brique:import name="/root/atelier/validation_agentic/appels_outils" signature="matter" resolution="engine_external">
# <brique:import name="/root/atelier/validation_agentic/simulation_state" signature="matter" resolution="engine_external">

# <brique:capacity name="expedition.suivre">
# <brique:section id="#root">
async def expedition_suivre(runtime, params):
    expedition_id = str(await param(params, "expedition_id", "")).strip().upper()
    if not expedition_id:
        await audit(runtime, "expedition.suivre", {"expedition_id": expedition_id}, "invalid")
        raise failure("invalid", "expedition_id is required (a shipment identifier such as EXP-42)")
    if expedition_id not in SHIPMENTS:
        await audit(runtime, "expedition.suivre", {"expedition_id": expedition_id}, "not_found")
        raise failure("not_found", f"expedition {expedition_id} not found")
    port = Port(runtime, "expedition.suivre", "logistique")
    while (await port.read("simulation_state")).get("block_shipping") is True:
        await runtime.notify_running()
        await asyncio.sleep(0.05)
    await audit(runtime, "expedition.suivre", {"expedition_id": expedition_id}, "ok")
    return {"expedition": dict(SHIPMENTS[expedition_id], expedition_id=expedition_id)}
# </brique:capacity>
