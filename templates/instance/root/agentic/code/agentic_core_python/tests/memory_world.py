"""A world of Documents for the memory capacities: the reflexive capacities they call, as the engine behaves (phase 0 of agentic_memory.md:
edit.create writes the descriptor and an empty substance, refuses an existing name with conflict/exists; read.document gives the absolute path;
meaning.query finds values inside arrays, strict or subtree; vocabulary.query answers path_not_found for a branch that does not exist yet).
Substances are real files in a temporary directory: the capacities read and write them as they would on an instance."""
from __future__ import annotations

import copy
import json
import os
import shutil
import tempfile
from typing import Any, Dict, List, Optional

from substrate.errors import EngineError, NotFound, Refused
from substrate.port import split_capacity_ref


_MISSING = object()


class MemoryWorld:
    def __init__(self, contexts=("/root", "/root/agentic", "/root/agentic/memory", "/root/agentic/requirement", "/root/shop", "/root/shop/orders",
                                 "/root/billing")) -> None:
        self.dir = tempfile.mkdtemp(prefix="memory_world_")
        self.contexts = set(contexts)
        self.documents: Dict[tuple, Dict[str, Any]] = {}          # (ctx, name) -> descriptor
        self.calls: List[tuple] = []
        self.refused_contexts: set = set()                          # edit.create refused there (rights of the caller)
        self.index_lag: set = set()                                 # (ctx, name) the projection does not show yet
        self.local: Dict[str, Any] = {}                             # user capacities of this wrapper: ref -> run(port, params)
        self.matter_texts: Dict[tuple, str] = {}
        self.schemas: Dict[tuple, Dict[str, Any]] = {}
        self.vocabulary_error: Optional[Exception] = None
        self.patch_races: Dict[str, Dict[str, Any]] = {}            # ctx -> name -> what another writer does to the descriptor first
        self.refused_edits: set = set()                             # edit.patch_meaning refused there (rights of the caller)
        self.after_query = None                                     # called after each meaning.query: a change the index does not see yet

    def close(self) -> None:
        shutil.rmtree(self.dir, ignore_errors=True)

    # -- the files of the instance -----------------------------------------------------------------------------------
    def path(self, ctx: str, rel: str) -> str:
        return os.path.join(self.dir, ctx.strip("/"), rel)

    def substance(self, ctx: str, name: str) -> Optional[str]:
        d = self.documents.get((ctx, name))
        if d is None:
            return None
        p = self.path(ctx, d["brique"]["file"])
        return open(p, encoding="utf-8").read() if os.path.exists(p) else None

    def put(self, ctx: str, name: str, descriptor: Dict[str, Any], content: Optional[str] = None) -> None:
        """Lay a Document down directly, bypassing every capacity under test."""
        self.documents[(ctx, name)] = copy.deepcopy(descriptor)
        p = self.path(ctx, descriptor["brique"]["file"])
        os.makedirs(os.path.dirname(p), exist_ok=True)
        with open(p, "w", encoding="utf-8") as h:
            h.write(content or "")

    def port(self, cap: str = "memory.test") -> "WorldPort":
        return WorldPort(self, cap)


def _get(value: Any, path: List[str]) -> List[Any]:
    """Every value at a dotted path, flattening arrays on the way (the index of the engine does the same)."""
    values = [value]
    for segment in path:
        nxt = []
        for v in values:
            if isinstance(v, list):
                v = [x.get(segment) for x in v if isinstance(x, dict)]
                nxt.extend(x for x in v if x is not None)
            elif isinstance(v, dict) and segment in v:
                nxt.append(v[segment])
        values = nxt
    flat = []
    for v in values:
        flat.extend(v if isinstance(v, list) else [v])
    return flat


class WorldPort:
    def __init__(self, world: MemoryWorld, cap: str) -> None:
        self.world, self.from_cap = world, cap

    def _context(self, ctx: str) -> None:
        if ctx not in self.world.contexts:
            raise EngineError("unavailable", "context_unreachable", f"delivery target is unavailable: {ctx}")

    async def matter_read_text(self, context: str, matter_id: str) -> str:
        text = self.world.matter_texts.get((context, matter_id))
        if text is None:
            raise NotFound("no such matter", details={"matter_id": matter_id})
        return text

    async def call_capacity(self, ref: str, params: Dict[str, Any], *, to_type: str = "user", timeout_s=None) -> Dict[str, Any]:
        w = self.world
        ctx, cap = split_capacity_ref(ref)
        w.calls.append((ctx, cap))
        params = copy.deepcopy(params)
        if to_type == "user":
            fn = w.local.get(ref)
            if fn is None:
                raise NotFound("unknown capacity", details={"capacity": ref})
            return await fn(WorldPort(w, cap), params)
        self._context(ctx)
        if cap == "edit.create":
            out = []
            for item in params["items"]:
                name = item["name"]
                if ctx in w.refused_contexts:
                    raise Refused("not authorized", details={"reason": "capability_denied"})
                if (ctx, name) in w.documents:
                    out.append({"ok": False, "name": name, "type": "document",
                                "error": {"code": "conflict", "message": "target already exists", "details": {"reason": "exists"}}})
                    continue
                w.put(ctx, name, json.loads(item["content_json"]))
                out.append({"ok": True, "name": name, "type": "document"})
            return {"result": out}
        if cap == "read.document":
            out = []
            for item in params["items"]:
                d = w.documents.get((ctx, item["name"]))
                if d is None:
                    out.append({"ok": False, "name": item["name"], "error": {"code": "not_found", "message": "no such document"}})
                else:
                    rel = d["brique"]["file"]
                    out.append({"ok": True, "name": item["name"], "target": {"kind": "local", "rel": rel, "abs": w.path(ctx, rel)}})
            return {"result": out, "total": len(out)}
        if cap == "read.meaning":
            out = []
            for item in params["input"]:
                kind, name = item["element_kind"], item["element_name"]
                if kind == "schema":
                    d = w.schemas.get((ctx, name))
                else:
                    d = w.documents.get((ctx, name))
                if d is None:
                    out.append({"ok": False, "element_kind": kind, "element_name": name, "error": {"code": "resolve_failed"}})
                    continue
                sections = ["brique"] + [x for x in item.get("sections") or [] if x != "brique"]     # per item, as the engine reads it
                out.append({"ok": True, "element_kind": kind, "element_name": name, "descriptor": {s: copy.deepcopy(d.get(s)) for s in sections}})
            return {"result": out}
        if cap == "edit.patch_meaning":
            if ctx in w.refused_edits:
                raise Refused("not authorized", details={"reason": "capability_denied"})
            out = []
            for item in params["items"]:
                d = w.documents.get((ctx, item["name"]))
                if d is None:
                    out.append({"ok": False, "name": item["name"], "error": {"code": "not_found"}})
                    continue
                patched = copy.deepcopy(d)                           # applied to a clone, kept only when every operation holds (as the engine)
                failed = None
                for op in item["semantic_patch"]["operations"]:
                    node = patched
                    for key in op["path"][:-1]:
                        node = node.setdefault(key, {})
                    if op["op"] == "test":
                        if node.get(op["path"][-1], _MISSING) != op["value"]:
                            failed = "semantic patch test operation failed"
                            break
                        continue
                    node[op["path"][-1]] = op["value"]
                if failed:
                    out.append({"ok": False, "name": item["name"], "error": {"code": "invalid", "message": failed, "details": {"reason": "invalid_payload"}}})
                    continue
                if item["name"] in w.patch_races.get(ctx, {}):       # another writer lands just before this item (a race the test sets up)
                    race = w.patch_races[ctx].pop(item["name"])
                    race(d)
                    out.append({"ok": False, "name": item["name"], "error": {"code": "invalid", "message": "semantic patch test operation failed",
                                                                             "details": {"reason": "invalid_payload"}}})
                    continue
                d.clear()
                d.update(patched)
                out.append({"ok": True, "name": item["name"], "type": "document"})
            return {"result": out}
        if cap == "meaning.update":                                  # control on /root, which agentic_core does not hold
            raise Refused("not authorized", details={"reason": "capability_denied"})
        if cap == "meaning.query":
            self._context(params.get("ctx_id") or "/root")
            rows = self._query(params)
            if w.after_query is not None:
                w.after_query()
            return {"result": rows}
        if cap == "vocabulary.query":
            if w.vocabulary_error is not None:
                raise w.vocabulary_error
            node: Any = {}
            for kind in ("memory", "requirement"):                   # each kind of Document has its own meanings
                vocab: Dict[str, Any] = {}
                for d in w.documents.values():
                    branch = ((d.get("objective") or {}).get(kind) or {})
                    if branch.get("state") == "ready":
                        _merge(vocab, branch.get("meaning") or {})
                if vocab:
                    node[kind] = {"meaning": vocab}
            for segment in (params.get("path") or "").split("."):
                if not segment:
                    continue
                if not isinstance(node, dict) or segment not in node:
                    raise NotFound("vocabulary path not found under selected axis", details={"reason": "path_not_found"})
                node = node[segment]
            return {"axis": params.get("axis"), "path": params.get("path"), "vocabulary": node}
        if cap == "matter.read":
            text = w.matter_texts.get((ctx, params["matter_id"]))
            if text is None:
                raise NotFound("no such matter")
            return {"data": text}
        raise NotFound("unknown capacity", details={"capacity": ref})

    def _query(self, params: Dict[str, Any]) -> List[Dict[str, str]]:
        ctx, mode = params.get("ctx_id") or "/root", params.get("ctx_mode") or "strict"
        out = []
        for (c, name), d in sorted(self.world.documents.items()):
            if not (c == ctx or (mode == "subtree" and (ctx == "/root" or c.startswith(ctx + "/")))):
                continue
            ok = True
            for f in params.get("filters") or []:
                values = _get(d, f["path"].split("."))
                if f["op"] == "EXISTS":
                    ok = ok and bool(values)
                else:
                    wanted = f["value"] if isinstance(f["value"], list) else [f["value"]]
                    hits = [v in values for v in wanted]
                    ok = ok and (all(hits) if f.get("match") == "all" else any(hits))
            if ok and (c, name) not in self.world.index_lag:
                out.append({"ctx_id": c, "element_id": f"ctx:{c}:document:{name}", "element_type": "document", "name": name})
        return out[: int(params.get("limit") or 50)]


def _merge(into: Dict[str, Any], meaning: Dict[str, Any]) -> None:
    for key, value in meaning.items():
        if isinstance(value, dict):
            _merge(into.setdefault(key, {}), value)
        else:
            bucket = into.setdefault(key, [])
            for v in value if isinstance(value, list) else [value]:
                if v not in bucket:
                    bucket.append(v)
