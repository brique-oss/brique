from substrate.cognitive_request import build_request
from substrate.port import resolve_params

CAP = "request.compose"

# <brique:capacity name="request.compose">
# <brique:section id="#root">
async def request_compose(runtime, params):
    params = await resolve_params(params)
    return {"request": build_request(params["pilot"], params["continuity"], params["view"], params.get("current"), params.get("stimulus"),
        correction=params.get("correction"), user_messages=params.get("user_messages"), tools=params.get("tools"), tool_choice=params.get("tool_choice"),
        mcp_unavailable=params.get("mcp_unavailable"), cognitive=params.get("cognitive"), disposition=params.get("disposition"))}
# </brique:capacity>
