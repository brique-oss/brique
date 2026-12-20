from __future__ import annotations

from support import audit, param


# <brique:import name="/root/atelier/validation_agentic/appels_outils" signature="matter" resolution="engine_external">

# <brique:capacity name="remboursement.evaluer">
# <brique:section id="#root">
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
# </brique:capacity>
