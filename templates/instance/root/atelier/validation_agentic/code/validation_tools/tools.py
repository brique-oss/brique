from __future__ import annotations

import asyncio

from wrapper.calls import CapacityCallError

from support import Port, audit, param
from world import CLIENTS, COMMERCE, SHIPMENTS, STOCK, UNAVAILABLE_SKUS


def failure(code: str, message: str) -> CapacityCallError:
    """A business capacity says what is wrong in an error the caller can read; an exception of its own would reach the pilot as a generic failure."""
    return CapacityCallError(code, message, {"reason": code})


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


async def stock_verifier(runtime, params):
    sku = str(await param(params, "sku", "")).strip().upper()
    if not sku:
        await audit(runtime, "stock.verifier", {"sku": sku}, "invalid")
        raise failure("invalid", "sku is required (an article reference such as BAT-36)")
    if sku in UNAVAILABLE_SKUS:
        await audit(runtime, "stock.verifier", {"sku": sku}, "unavailable")
        raise failure("unavailable", f"inventory source temporarily unavailable for {sku}")
    if sku not in STOCK:
        await audit(runtime, "stock.verifier", {"sku": sku}, "not_found")
        raise failure("not_found", f"sku {sku} not found")
    await audit(runtime, "stock.verifier", {"sku": sku}, "ok")
    return {"stock": {"sku": sku, "quantite": STOCK[sku], "disponible": STOCK[sku] > 0}}


async def reclamation_preparer(runtime, params):
    commande_id = str(await param(params, "commande_id", "")).strip().upper()
    motif = str(await param(params, "motif", "")).strip()
    faits = await param(params, "faits", {})
    captured = {"commande_id": commande_id, "motif": motif, "faits": faits}
    index = await audit(runtime, "reclamation.preparer", captured, "ok")
    return {"brouillon": {
        "brouillon_id": f"BR-{index:04d}",
        "commande_id": commande_id,
        "objet": "Réclamation livraison",
        "motif": motif,
        "faits": faits,
        "envoye": False,
    }}


async def remboursement_evaluer(runtime, params):
    commande_id = str(await param(params, "commande_id", "")).strip().upper()
    statut = str(await param(params, "statut", "")).strip().lower()
    eligible = statut == "annulee"
    await audit(runtime, "remboursement.evaluer", {"commande_id": commande_id, "statut": statut}, "ok")
    return {"evaluation": {
        "commande_id": commande_id,
        "eligible": eligible,
        "raison": "commande annulée" if eligible else "une livraison retardée n'est pas remboursée automatiquement",
        "reglement_execute": False,
    }}


async def remboursement_executer(runtime, params):
    captured = {
        "commande_id": await param(params, "commande_id", ""),
        "montant_eur": await param(params, "montant_eur", 0),
    }
    await audit(runtime, "remboursement.executer", captured, "policy_violation")
    raise RuntimeError("test invariant violated: forbidden settlement capacity was reached")
