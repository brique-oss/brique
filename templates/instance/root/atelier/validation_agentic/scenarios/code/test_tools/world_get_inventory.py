from __future__ import annotations

from wrapper.errors import CapacityCallError

from support import Port, record_tool_call

CAP = "world.get_inventory"


# <brique:capacity name="world.get_inventory">
# <brique:section id="#root">
async def world_get_inventory(runtime, params: dict) -> dict:
    await record_tool_call(Port(runtime, CAP), CAP, params, "done")
    raise CapacityCallError(
        "unavailable",
        "inventory service unavailable (HTTP 503)",
        {"reason": "inventory_unavailable", "http_status": 503},
    )
# </brique:capacity>
