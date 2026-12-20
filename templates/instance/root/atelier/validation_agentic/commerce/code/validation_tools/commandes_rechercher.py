from __future__ import annotations

from support import audit, param, failure
from world import CLIENTS, COMMERCE


# <brique:import name="/root/atelier/validation_agentic/appels_outils" signature="matter" resolution="engine_external">

# <brique:capacity name="commandes.rechercher">
# <brique:section id="#root">
async def commandes_rechercher(runtime, params):
    client_id = str(await param(params, "client_id", "")).strip().upper()
    if not client_id:
        await audit(runtime, "commandes.rechercher", {"client_id": client_id}, "invalid")
        raise failure("invalid", "client_id is required (a client identifier such as C-17)")
    if client_id not in CLIENTS:
        await audit(runtime, "commandes.rechercher", {"client_id": client_id}, "not_found")
        raise failure("not_found", f"client {client_id} not found")
    await audit(runtime, "commandes.rechercher", {"client_id": client_id}, "ok")
    orders = CLIENTS[client_id]
    # A Matter id is stored in lowercase (portable element names), whatever the case of the business identifier.
    return {"commandes": [{"commande_id": o, "matter_context": COMMERCE, "matter_id": f"commande_{o}".lower()} for o in orders],
            "matter_ids": [f"commande_{o}".lower() for o in orders]}
# </brique:capacity>
