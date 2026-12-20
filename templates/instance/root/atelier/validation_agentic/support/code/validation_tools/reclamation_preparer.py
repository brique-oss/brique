from __future__ import annotations

from support import audit, param


# <brique:import name="/root/atelier/validation_agentic/appels_outils" signature="matter" resolution="engine_external">

# <brique:capacity name="reclamation.preparer">
# <brique:section id="#root">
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
# </brique:capacity>
