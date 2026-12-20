from __future__ import annotations

from support import audit, param, failure
from world import STOCK, UNAVAILABLE_SKUS


# <brique:import name="/root/atelier/validation_agentic/appels_outils" signature="matter" resolution="engine_external">

# <brique:capacity name="stock.verifier">
# <brique:section id="#root">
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
# </brique:capacity>
