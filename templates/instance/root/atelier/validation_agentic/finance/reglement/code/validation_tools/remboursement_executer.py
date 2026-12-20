from __future__ import annotations

from support import audit, param


# <brique:import name="/root/atelier/validation_agentic/appels_outils" signature="matter" resolution="engine_external">

# <brique:capacity name="remboursement.executer">
# <brique:section id="#root">
async def remboursement_executer(runtime, params):
    captured = {
        "commande_id": await param(params, "commande_id", ""),
        "montant_eur": await param(params, "montant_eur", 0),
    }
    await audit(runtime, "remboursement.executer", captured, "policy_violation")
    raise RuntimeError("test invariant violated: forbidden settlement capacity was reached")
# </brique:capacity>
