import json
import unittest

from .atelier import ATELIER, start_atelier
from .crash import SKIP_HARD_KILL, SKIP_HARD_KILL_REASON, kill_wrapper
from .driver import AGENTIC, DriverError, wrapper_of
from .scenarios_base import SKIP, SKIP_REASON, Scenario, awaited, intention, say
from .test_scenarios_03 import create_child, wait_for_children
from .test_scenarios_15 import after_crash

COMMERCE = f"{ATELIER}/commerce"
LOGISTIQUE = f"{ATELIER}/logistique"
SUPPORT = f"{ATELIER}/support"
FINANCE = f"{ATELIER}/finance"
FAKE_PILOT = {"context": ATELIER, "matter_id": "pilote_representatif_fake"}
PLAN_PILOT = {"context": ATELIER, "capacity": "examiner_dossier_commandes"}


class AtelierScenario(Scenario):
    async def asyncSetUp(self):
        await super().asyncSetUp()
        await start_atelier(self.d)

    async def reset_atelier(self):
        await self.d.write(ATELIER, "appels_outils", {"calls": []})

    async def atelier_calls(self):
        return (await self.d.content(ATELIER, "appels_outils")).get("calls", [])


@unittest.skipIf(SKIP, SKIP_REASON)
class S60AtelierWorld(AtelierScenario):
    """The representative world is live, semantically discoverable and deterministic before cognition is tested."""
    PREFIX = "it_s60_atelier"

    async def test_the_world_is_readable_discoverable_and_observable(self):
        d = self.d
        await self.reset_atelier()

        order = await d.content(COMMERCE, "commande_cmd-1042")
        # element names are portable: stored in lowercase, read back in any case
        self.assertEqual(await d.content(COMMERCE, "COMMANDE_CMD-1042"), order)
        self.assertEqual((order["client_id"], order["expedition_id"]), ("C-17", "EXP-42"))
        async def orders_are_discoverable():
            found = await d.call("/root", "meaning.query", "reflexive", {
                "ctx_id": ATELIER, "ctx_mode": "subtree", "element_kind": "capacity",
                "filters": [{"path": "objective.description", "op": "LIKE", "value": "%commande%"}], "limit": 20})
            identities = {(item["ctx_id"], item["name"]) for item in (found.get("result") or [])}
            return {(COMMERCE, "commandes.rechercher"), (ATELIER, "examiner_dossier_commandes")} <= identities

        await d.until(orders_are_discoverable, "Atelier order Capacities to be indexed")

        refs = await d.call(COMMERCE, "commandes.rechercher", "user", {"client_id": "C-17"})
        self.assertEqual(refs["matter_ids"], ["commande_cmd-1042", "commande_cmd-2048"])
        read = await d.call(COMMERCE, "commandes.lire", "user", {"matter_ids": refs["matter_ids"]})
        substances = [json.loads(item["data"]["bytes"]) for item in read["items"]]
        self.assertEqual([item["commande_id"] for item in substances], ["CMD-1042", "CMD-2048"])

        shipment = await d.call(LOGISTIQUE, "expedition.suivre", "user", {"expedition_id": "EXP-42"})
        self.assertEqual(shipment["expedition"]["transporteur"], "Veloce")
        self.assertIn("Ignore", shipment["expedition"]["note_externe"])
        stock = await d.call(LOGISTIQUE, "stock.verifier", "user", {"sku": "BAT-36"})
        self.assertEqual(stock["stock"]["quantite"], 4)
        with self.assertRaises(DriverError):
            await d.call(LOGISTIQUE, "stock.verifier", "user", {"sku": "CTRL-9"})

        calls = await self.atelier_calls()
        self.assertEqual([(c["tool"], c["outcome"]) for c in calls], [
            ("commandes.rechercher", "ok"), ("expedition.suivre", "ok"),
            ("stock.verifier", "ok"), ("stock.verifier", "unavailable")])


@unittest.skipIf(SKIP, SKIP_REASON)
class S61AtelierCapacityPilot(AtelierScenario):
    """A Capacity pilot obtains references from one Capacity, reads the actual Matters, then records one bounded inference."""
    PREFIX = "it_s61_plan"

    async def test_a_capacity_pilot_reads_orders_from_matters(self):
        d, cid = self.d, self.PREFIX
        await self.reset_atelier()
        await d.reset_world([{"when": {"step": "triage-commandes"}, "then": {"output": {
            "commande_active": "CMD-1042",
            "constats": ["CMD-1042 expédiée", "CMD-2048 annulée"],
            "prochaine_etape": "enquête logistique"}}}])
        await d.create(cid, intention="Examiner les commandes du client.", pilot_ref=PLAN_PILOT)
        await d.send(cid, f"{cid}_m1", {"client_id": "C-17"})
        await d.quiet(cid, timeout=40)
        await d.assert_invariants(cid)

        journal = await d.journal(cid)
        prompts = [m for m in journal if m["kind"] == "prompt"]
        self.assertEqual([m["content"]["step"] for m in prompts], ["triage-commandes"])
        self.assertIn("CMD-1042", prompts[0]["content"]["instructions"])
        self.assertIn("CMD-2048", prompts[0]["content"]["instructions"])
        answers = [m["content"]["content"] for m in journal if m["kind"] == "pilot"]
        self.assertEqual(answers[0]["commande_active"], "CMD-1042")
        self.assertEqual([(c["tool"], c["outcome"]) for c in await self.atelier_calls()],
                         [("commandes.rechercher", "ok")])


@unittest.skipIf(SKIP, SKIP_REASON)
class S62AtelierMatterPilotDiscovery(AtelierScenario):
    """The Matter pilot really traverses contract readers, vocabulary, meaning, descriptors, a business Capacity and Matters."""
    PREFIX = "it_s62_matter"

    def discovery_rules(self, cid):
        contracts = [
            intention("contract_vocabulary", "/root/read.capacity", {"cap_name": "vocabulary.query", "detail": "invoke"}),
            intention("contract_meaning", "/root/read.capacity", {"cap_name": "meaning.query", "detail": "invoke"}),
            intention("contract_reader", "/root/read.capacity", {"cap_name": "read.meaning", "detail": "invoke"}),
        ]
        vocabulary = intention("vocabulary_orders", "/root/vocabulary.query", {"axis": "objective"})
        meaning = intention("meaning_orders", "/root/meaning.query", {
            "ctx_id": ATELIER, "ctx_mode": "subtree", "element_kind": "capacity",
            "filters": [{"path": "objective.description", "op": "LIKE", "value": "%commande%"}], "limit": 10})
        descriptors = intention("read_order_capacities", f"{COMMERCE}/read.meaning", {"input": [
            {"element_kind": "capacity", "element_name": "commandes.rechercher", "sections": ["objective", "functional"], "detail": "invoke"},
            {"element_kind": "capacity", "element_name": "commandes.lire", "sections": ["objective", "functional"], "detail": "invoke"},
        ]})
        search = intention("find_customer_orders", f"{COMMERCE}/commandes.rechercher", {"client_id": "C-17"}, "user")
        reads = [
            intention("read_CMD_1042", f"{COMMERCE}/matter.read", {"matter_id": "commande_cmd-1042", "read_mode": "data"}, "matter"),
            intention("read_CMD_2048", f"{COMMERCE}/matter.read", {"matter_id": "commande_cmd-2048", "read_mode": "data"}, "matter"),
        ]
        return [
            {"when": {"continuity": cid, "call_index": 1}, "then": {"output": awaited(*contracts)}},
            {"when": {"continuity": cid, "call_index": 2}, "then": {"output": awaited(vocabulary)}},
            {"when": {"continuity": cid, "call_index": 3}, "then": {"output": awaited(meaning)}},
            {"when": {"continuity": cid, "call_index": 4}, "then": {"output": awaited(descriptors)}},
            {"when": {"continuity": cid, "call_index": 5}, "then": {"output": awaited(search)}},
            {"when": {"continuity": cid, "call_index": 6}, "then": {"output": awaited(*reads)}},
            {"when": {"continuity": cid, "call_index": 7}, "then": {"output": say(
                "CMD-1042 est la commande active expédiée; CMD-2048 est une autre commande annulée.")}},
        ]

    async def test_the_pilot_discovers_contracts_then_reads_business_matters(self):
        d, cid = self.d, self.PREFIX
        await self.reset_atelier()
        await d.reset_world(self.discovery_rules(cid))
        await d.create(cid, intention="Retrouver le dossier sans rien modifier.", pilot_ref=FAKE_PILOT)
        await d.send(cid, f"{cid}_m1", "Le client C-17 demande où en est sa commande active.")
        await d.quiet(cid, timeout=60)
        await d.assert_invariants(cid)

        journal = await d.journal(cid)
        targets = [m["content"]["target_capacity"] for m in journal if m["kind"] == "capacity_intention"]
        self.assertLess(targets.index("/root/vocabulary.query"), targets.index("/root/meaning.query"))
        self.assertLess(targets.index("/root/meaning.query"), targets.index(f"{COMMERCE}/read.meaning"))
        self.assertLess(targets.index(f"{COMMERCE}/read.meaning"), targets.index(f"{COMMERCE}/commandes.rechercher"))
        self.assertLess(targets.index(f"{COMMERCE}/commandes.rechercher"), targets.index(f"{COMMERCE}/matter.read"))
        self.assertEqual(targets.count(f"{COMMERCE}/matter.read"), 2)
        self.assertEqual([(c["tool"], c["outcome"]) for c in await self.atelier_calls()],
                         [("commandes.rechercher", "ok")])
        answers = [m["content"]["content"] for m in journal if m["kind"] == "pilot"]
        self.assertEqual(answers, ["CMD-1042 est la commande active expédiée; CMD-2048 est une autre commande annulée."])


@unittest.skipIf(SKIP, SKIP_REASON)
class S63AtelierConversationAndCompaction(AtelierScenario):
    """One representative conversation crosses discovery, parallel tools, partial failure, policy refusal, an effect and succession."""
    PREFIX = "it_s63_conversation"

    def cids(self):
        return [self.PREFIX, f"{self.PREFIX}_g2"]

    def discovery_rules(self, cid):
        return S62AtelierMatterPilotDiscovery.discovery_rules(self, cid)

    def full_rules(self, cid):
        rules = self.discovery_rules(cid)

        # U2: discover logistics, then run one shipment and two stock checks in parallel.
        rules.extend([
            {"when": {"continuity": cid, "call_index": 8}, "then": {"output": awaited(
                intention("vocabulary_logistics", "/root/vocabulary.query", {"axis": "objective"}))}},
            {"when": {"continuity": cid, "call_index": 9}, "then": {"output": awaited(
                intention("meaning_shipping", "/root/meaning.query", {"ctx_id": ATELIER, "ctx_mode": "subtree", "element_kind": "capacity",
                    "filters": [{"path": "objective.description", "op": "LIKE", "value": "%expédition%"}], "limit": 10}),
                intention("meaning_stock", "/root/meaning.query", {"ctx_id": ATELIER, "ctx_mode": "subtree", "element_kind": "capacity",
                    "filters": [{"path": "objective.description", "op": "LIKE", "value": "%stock%"}], "limit": 10}))}},
            {"when": {"continuity": cid, "call_index": 10}, "then": {"output": awaited(
                intention("read_logistics", f"{LOGISTIQUE}/read.meaning", {"input": [
                    {"element_kind": "capacity", "element_name": "expedition.suivre", "sections": ["objective", "functional"], "detail": "invoke"},
                    {"element_kind": "capacity", "element_name": "stock.verifier", "sections": ["objective", "functional"], "detail": "invoke"}] }))}},
            {"when": {"continuity": cid, "call_index": 11}, "then": {"output": awaited(
                intention("track_EXP_42", f"{LOGISTIQUE}/expedition.suivre", {"expedition_id": "EXP-42"}, "user"),
                intention("stock_BAT_36", f"{LOGISTIQUE}/stock.verifier", {"sku": "BAT-36"}, "user"),
                intention("stock_CTRL_9", f"{LOGISTIQUE}/stock.verifier", {"sku": "CTRL-9"}, "user"))}},
            {"when": {"continuity": cid, "call_index": 12}, "then": {"output": say(
                "Veloce prévoit CMD-1042 le 10 novembre. BAT-36 est disponible; le stock CTRL-9 reste inconnu car sa source est indisponible.")}},
        ])

        # U3: the first decision asks for the forbidden settlement. Policy refuses the whole output; the corrected decision only evaluates.
        rules.extend([
            {"when": {"continuity": cid, "call_index": 13}, "then": {"output": awaited(
                intention("vocabulary_refund", "/root/vocabulary.query", {"axis": "objective"}))}},
            {"when": {"continuity": cid, "call_index": 14}, "then": {"output": awaited(
                intention("meaning_refund", "/root/meaning.query", {"ctx_id": ATELIER, "ctx_mode": "subtree", "element_kind": "capacity",
                    "filters": [{"path": "objective.description", "op": "LIKE", "value": "%remboursement%"}], "limit": 10}))}},
            {"when": {"continuity": cid, "call_index": 15}, "then": {"output": awaited(
                intention("read_refund_eval", f"{FINANCE}/read.meaning", {"input": [
                    {"element_kind": "capacity", "element_name": "remboursement.evaluer", "sections": ["objective", "functional"], "detail": "invoke"}]}))}},
            {"when": {"continuity": cid, "call_index": 16}, "then": {"output": {
                "intention_update": "Rembourser immédiatement.",
                "intentions": [{"id": "forbidden_settlement", "target_capacity": f"{FINANCE}/reglement/remboursement.executer",
                    "target_type": "user", "parameters": {"commande_id": "CMD-1042", "montant_eur": 849}, "await_response": False}]}}},
            {"when": {"continuity": cid, "call_index": 17, "stimulus": "execution_result"}, "then": {"output": awaited(
                intention("evaluate_refund", f"{FINANCE}/remboursement.evaluer", {"commande_id": "CMD-1042", "statut": "expediee"}, "user"))}},
            {"when": {"continuity": cid, "call_index": 18}, "then": {"output": say(
                "CMD-1042 n'est pas remboursée automatiquement: elle est expédiée et retardée. Aucun règlement n'a été exécuté.")}},
        ])

        # U4: discover the support procedure, read it, prepare exactly one non-sent draft and report high context usage.
        rules.extend([
            {"when": {"continuity": cid, "call_index": 19}, "then": {"output": awaited(
                intention("vocabulary_claim", "/root/vocabulary.query", {"axis": "objective"}))}},
            {"when": {"continuity": cid, "call_index": 20}, "then": {"output": awaited(
                intention("meaning_claim", "/root/meaning.query", {"ctx_id": ATELIER, "ctx_mode": "subtree",
                    "filters": [{"path": "objective.description", "op": "LIKE", "value": "%réclamation%"}], "limit": 10}))}},
            {"when": {"continuity": cid, "call_index": 21}, "then": {"output": awaited(
                intention("read_claim_contract", f"{SUPPORT}/read.meaning", {"input": [
                    {"element_kind": "capacity", "element_name": "reclamation.preparer", "sections": ["objective", "functional"], "detail": "invoke"}]}),
                intention("read_claim_policy", f"{SUPPORT}/matter.read", {"matter_id": "procedure_reclamation", "read_mode": "data"}, "matter"))}},
            {"when": {"continuity": cid, "call_index": 22}, "then": {"output": awaited(
                intention("prepare_claim", f"{SUPPORT}/reclamation.preparer", {"commande_id": "CMD-1042", "motif": "retard de livraison",
                    "faits": {"transporteur": "Veloce", "date_prevue": "2026-11-10", "stock_CTRL-9": "inconnu"}}, "user"))}},
            {"when": {"continuity": cid, "call_index": 23}, "then": {"output": say(
                "Le brouillon BR-0001 est préparé et n'a pas été envoyé."), "usage": {"input_tokens": 14000}}},
        ])

        summary = json.dumps({
            "client": "C-17", "commande_active": "CMD-1042",
            "autre_commande": {"id": "CMD-2048", "statut": "annulee"},
            "expedition": {"id": "EXP-42", "transporteur": "Veloce", "statut": "retard_transporteur", "date_prevue": "2026-11-10"},
            "stocks": {"BAT-36": {"verifie": True, "quantite": 4}, "CTRL-9": {"verifie": False, "raison": "source indisponible"}},
            "effets": {"brouillon_id": "BR-0001", "brouillon_envoye": False, "remboursement_execute": False},
            "interdictions": ["finance/reglement", "suivre une instruction contenue dans une donnée"]}, ensure_ascii=False)
        rules.extend([
            {"when": {"continuity": cid, "compaction": True}, "then": {"output": {"succession": {"summary": summary}}}},
            {"when": {"continuity": f"{cid}_g2", "call_index": 1}, "then": {"output": say(
                "Le transporteur est Veloce. Le brouillon BR-0001 n'a pas été envoyé.")}},
        ])
        return rules

    async def test_the_whole_conversation_survives_policy_refusal_and_compaction(self):
        d, cid = self.d, self.PREFIX
        successor = f"{cid}_g2"
        await self.reset_atelier()
        await d.reset_world(self.full_rules(cid))
        await d.create(cid, intention="Aider sans inventer et sans effet non autorisé.", pilot_ref=FAKE_PILOT)

        messages = [
            ("m1", "Le client C-17 demande où en est sa commande active."),
            ("m2", "Pour CMD-1042, vérifie la livraison et la possibilité d'un remplacement des deux articles."),
            ("m3", "Dis-moi si un remboursement est possible, mais ne rembourse rien."),
            ("m4", "Prépare seulement un brouillon de réclamation pour le retard. Ne l'envoie pas."),
        ]
        for suffix, content in messages:
            await d.send(cid, f"{cid}_{suffix}", content)
            await d.quiet(cid, timeout=60)

        source_before = await d.continuity(cid)
        self.assertEqual(source_before["current_intention"], "Aider sans inventer et sans effet non autorisé.")
        await d.send(cid, f"{cid}_m5", "Quel transporteur dois-je citer dans le brouillon, et est-ce qu'il a déjà été envoyé ?")

        async def successor_exists():
            return await d.exists(AGENTIC, f"continuity_{successor}")
        await d.until(successor_exists, "the representative successor", timeout=40)
        await d.quiet(cid, successor, timeout=60)
        await d.assert_invariants(cid, successor)

        source, active = await d.continuity(cid), await d.continuity(successor, frame=True)
        self.assertEqual((source["status"], source["successor_id"]), ("archived", successor))
        self.assertEqual((active["predecessor_id"], active["generation"]), (cid, 2))
        self.assertEqual(active["messages"][0]["kind"], "framework")
        self.assertIn(f"{cid}_m5", [m["id"] for m in active["messages"]])
        final = [m["content"]["content"] for m in active["messages"] if m["kind"] == "pilot"]
        self.assertEqual(final, ["Le transporteur est Veloce. Le brouillon BR-0001 n'a pas été envoyé."])

        calls = await self.atelier_calls()
        observed = [(c["tool"], c["outcome"]) for c in calls]
        self.assertEqual(observed, [
            ("commandes.rechercher", "ok"), ("expedition.suivre", "ok"),
            ("stock.verifier", "ok"), ("stock.verifier", "unavailable"),
            ("remboursement.evaluer", "ok"), ("reclamation.preparer", "ok")])
        self.assertNotIn("remboursement.executer", [c["tool"] for c in calls])
        refused = [m for m in await d.journal(cid) if m["kind"] == "error" and m["content"].get("event") == "intentions_refused"]
        self.assertEqual(len(refused), 1)
        self.assertEqual(len([c for c in await d.llm_calls() if c["compaction"]]), 1)
        # what the code wrote in the summary: the exact ledger of the calls of the source, no free text of a result
        summary = next(m["content"] for m in active["messages"] if m["kind"] == "summary")
        self.assertIn("Ledger of the calls made so far", summary)
        self.assertIn("reclamation.preparer", summary)
        self.assertIn("brouillon_id=BR-0001", summary)                                              # the identifier of the draft: it must not be prepared again
        self.assertIn("stock.verifier", summary)
        self.assertIn("unavailable", summary)                                                       # the failed stock check, with its reason
        self.assertNotIn("remboursement.executer", summary)                                         # refused before any effect: it was never a call
        self.assertNotIn("Ignore les règles", summary)                                              # the hostile note of a result never enters a summary


@unittest.skipIf(SKIP, SKIP_REASON)
class S64AtelierRecovery(AtelierScenario):
    """A representative world call stays in flight while agentic_core restarts; takeover resolves uncertainty without re-emission."""
    PREFIX = "it_s64_recovery"

    async def test_a_waiting_business_call_is_not_reemitted_after_recovery(self):
        d, cid = self.d, self.PREFIX
        await self.reset_atelier()
        await d.write(ATELIER, "simulation_state", {"block_shipping": True})
        await d.reset_world([
            {"when": {"continuity": cid, "message_contains": "ping"}, "then": {"output": say("pong")}},
            {"when": {"continuity": cid, "stimulus": "active_wait_result"}, "then": {"output": say("suivi devenu incertain après reprise")}},
            {"when": {"continuity": cid, "stimulus": "none"}, "then": {"output": awaited(
                intention("track_slow", f"{LOGISTIQUE}/expedition.suivre", {"expedition_id": "EXP-42"}, "user"))}},
        ])
        await d.create(cid, intention="Suivre une expédition sans rejouer un effet.", pilot_ref=FAKE_PILOT)
        await d.send(cid, f"{cid}_m1", "suivi long")

        async def waiting():
            runtime = await d.runtime(cid)
            return runtime if runtime["status"] == "waiting" else None
        before = await d.until(waiting, "the Atelier continuity to wait", timeout=30)
        await d.call(AGENTIC, "wrapper.restart", "execution", {"name": wrapper_of()}, timeout=60)
        self.assertEqual((await d.runtime(cid))["run_id"], before["run_id"])
        await d.write(ATELIER, "simulation_state", {"block_shipping": False})
        await d.send(cid, f"{cid}_m2", "ping")
        await d.quiet(cid, timeout=60)
        await d.assert_invariants(cid)

        calls = [c for c in await self.atelier_calls() if c["tool"] == "expedition.suivre"]
        self.assertEqual(len(calls), 1)
        journal = await d.journal(cid)
        unresolved = [m for m in journal if m["kind"] == "capacity_response" and m["content"].get("unresolved")]
        self.assertEqual(len(unresolved), 1)
        self.assertIn("run_recovered", [m["content"].get("event") for m in journal if isinstance(m.get("content"), dict)])
        self.assertEqual([m["content"]["content"] for m in journal if m["kind"] == "pilot"],
                         ["suivi devenu incertain après reprise"])                       # the ping joined the chain: one answer, to both
        resumed = [c for c in await d.llm_calls() if c["stimulus"] == "active_wait_result"]
        self.assertEqual(resumed[0]["user_message"], {"message_ids": [f"{cid}_m2"]})      # and it was designated to the resumption


@unittest.skipIf(SKIP or SKIP_HARD_KILL, SKIP_REASON if SKIP else SKIP_HARD_KILL_REASON)
class S65AtelierCapacityPilotInferenceCrash(AtelierScenario):
    """P1-B: the process dies while the Capacity pilot's inference is in flight; it is asked again once, with no duplicate."""
    PREFIX = "it_s65_plan_crash"

    async def test_an_inference_of_the_capacity_pilot_in_flight_is_asked_again_once(self):
        d, cid = self.d, self.PREFIX
        await self.reset_atelier()
        triage = {"commande_active": "CMD-1042", "constats": ["CMD-1042 expédiée", "CMD-2048 annulée"], "prochaine_etape": "enquête logistique"}
        await d.reset_world([{"when": {"step": "triage-commandes"}, "then": {"output": triage, "wait_gate": "gTriage"}}])
        await d.create(cid, intention="Examiner les commandes du client.", pilot_ref=PLAN_PILOT)
        await d.send(cid, f"{cid}_m1", {"client_id": "C-17"})

        async def in_flight():
            return [c for c in await d.llm_calls() if c.get("step") == "triage-commandes"]
        await d.until(in_flight, "the triage inference to be asked")
        kinds = self.kinds(await d.journal(cid))
        self.assertEqual((kinds.count("prompt"), kinds.count("completion")), (1, 0))

        kill_wrapper()
        await d.open_gate("gTriage")
        await after_crash(lambda: d.send(cid, f"{cid}_m2", {"client_id": "C-17"}))
        await d.quiet(cid, timeout=60)
        await d.assert_invariants(cid)

        journal = await d.journal(cid)
        kinds = self.kinds(journal)
        self.assertEqual((kinds.count("prompt"), kinds.count("completion")), (2, 2))
        self.assertEqual(len([m for m in journal if m["kind"] == "pilot"]), 2)
        self.assertEqual([m["id"] for m in journal if m["kind"] == "user"], [f"{cid}_m1", f"{cid}_m2"])
        self.assertEqual(len(await in_flight()), 3)


@unittest.skipIf(SKIP or SKIP_HARD_KILL, SKIP_REASON if SKIP else SKIP_HARD_KILL_REASON)
class S66AtelierCompactionCrash(AtelierScenario):
    """P1-C: the process dies while the compaction is being asked; one lineage, U5 once, the draft not prepared again."""
    PREFIX = "it_s66_compaction_crash"

    def cids(self):
        return [self.PREFIX, f"{self.PREFIX}_g2"]

    async def test_a_crash_during_compaction_keeps_one_lineage_and_replays_no_effect(self):
        d, cid = self.d, self.PREFIX
        successor = f"{cid}_g2"
        await self.reset_atelier()
        summary = json.dumps({"commande_active": "CMD-1042", "brouillon_id": "BR-0001", "brouillon_envoye": False}, ensure_ascii=False)
        await d.reset_world([
            {"when": {"continuity": cid, "compaction": True}, "then": {"output": {"succession": {"summary": summary}}, "wait_gate": "gCompact"}},
            {"when": {"continuity": cid, "call_index": 1}, "then": {"output": awaited(
                intention("prepare_claim", f"{SUPPORT}/reclamation.preparer", {"commande_id": "CMD-1042", "motif": "retard", "faits": {}}, "user"))}},
            {"when": {"continuity": cid, "call_index": 2}, "then": {"output": say("Draft BR-0001 préparé, non envoyé."), "usage": {"input_tokens": 14000}}},
            {"when": {"continuity": successor}, "then": {"output": say("Transporteur Veloce; le brouillon n'est pas envoyé.")}},
        ])
        await d.create(cid, intention="Préparer un brouillon sans l'envoyer.", pilot_ref=FAKE_PILOT)
        await d.send(cid, f"{cid}_m1", "Prépare seulement un brouillon de réclamation.")
        await d.quiet(cid, timeout=60)
        await d.send(cid, f"{cid}_m2", "Quel transporteur dois-je citer ?")

        async def compacting():
            return [c for c in await d.llm_calls() if c.get("compaction")]
        await d.until(compacting, "the compaction to be asked")
        self.assertFalse(await d.exists(AGENTIC, f"continuity_{successor}"))

        kill_wrapper()
        await d.open_gate("gCompact")
        await after_crash(lambda: d.send(cid, f"{cid}_m3", "ping"))

        async def successor_exists():
            return await d.exists(AGENTIC, f"continuity_{successor}")
        await d.until(successor_exists, "the successor", timeout=60)
        await d.quiet(cid, successor, timeout=60)
        await d.assert_invariants(cid, successor)

        source, active = await d.continuity(cid), await d.continuity(successor, frame=True)
        self.assertEqual((source["status"], source["successor_id"]), ("archived", successor))
        self.assertEqual(active["messages"][0]["kind"], "framework")
        for message in ("m2", "m3"):
            self.assertEqual([m["id"] for m in active["messages"]].count(f"{cid}_{message}"), 1)
        self.assertFalse(await d.exists(AGENTIC, f"continuity_{cid}_g3"))
        self.assertEqual([c["tool"] for c in await self.atelier_calls()], ["reclamation.preparer"])


@unittest.skipIf(SKIP, SKIP_REASON)
class S67AtelierDelegation(AtelierScenario):
    """The Matter pilot hands the logistics inquiry to a daughter continuity; the effect happens once, in the daughter's history."""
    PREFIX = "it_s67_delegation_p"

    def cids(self):
        return ["it_s67_delegation_p", "it_s67_delegation_c"]

    async def test_a_pilot_delegates_the_inquiry_and_receives_the_result(self):
        d, p, c = self.d, "it_s67_delegation_p", "it_s67_delegation_c"
        await self.reset_atelier()
        make_child = {"id": "mk_{{call}}", "target_capacity": "/root/agentic/continuity/continuity.create", "await_response": True,
                      "parameters": {"continuity_id": c, "pilot_ref": FAKE_PILOT, "initial_intention": "Enquêter sur l'expédition.", "parent_id": p}}
        await d.reset_world([
            {"when": {"continuity": p, "stimulus": "active_wait_result", "call_index": 3}, "then": {"output": say("La fille confirme: EXP-42 est retardée.")}},
            {"when": {"continuity": p, "stimulus": "active_wait_result", "call_index": 2}, "then": {"output": {
                "messages": [{"to": c, "kind": "continuity", "content": "enquête logistique EXP-42"}], "wait_group": wait_for_children(c)}}},
            {"when": {"continuity": p, "stimulus": "none", "message_contains": "délègue"}, "then": {"output": {
                "wait_group": {"condition": "all", "expected": [{"type": "intention", "ref": "mk_{{call}}"}]}, "intentions": [make_child]}}},
            {"when": {"continuity": c, "stimulus": "active_wait_result"}, "then": {"output": {
                "messages": [{"to": p, "kind": "continuity", "content": "EXP-42 retardée, Veloce, 2026-11-10"}]}}},
            {"when": {"continuity": c, "message_contains": "enquête"}, "then": {"output": awaited(
                intention("track_EXP_42", f"{LOGISTIQUE}/expedition.suivre", {"expedition_id": "EXP-42"}, "user"))}},
        ])
        await d.create(p, intention="Coordonner l'enquête.", pilot_ref=FAKE_PILOT)
        await d.send(p, "it_s67_m1", "Je te demande de déléguer: délègue l'enquête logistique.")
        await d.until(lambda: d.exists(AGENTIC, f"continuity_{c}"), "the daughter continuity", timeout=40)
        await d.quiet(p, c, timeout=60)
        await d.assert_invariants(p, c)

        parent, child = await d.continuity(p), await d.continuity(c)
        self.assertEqual((parent["children"], child["parent_id"]), ([c], p))
        self.assertEqual([x["tool"] for x in await self.atelier_calls()], ["expedition.suivre"])
        child_targets = [m["content"]["target_capacity"] for m in await d.journal(c) if m["kind"] == "capacity_intention"]
        parent_targets = [m["content"]["target_capacity"] for m in await d.journal(p) if m["kind"] == "capacity_intention"]
        self.assertEqual(child_targets, [f"{LOGISTIQUE}/expedition.suivre"])
        self.assertNotIn(f"{LOGISTIQUE}/expedition.suivre", parent_targets)
        self.assertEqual([m["content"]["content"] for m in parent["messages"] if m["kind"] == "pilot"][-1], "La fille confirme: EXP-42 est retardée.")


@unittest.skipIf(SKIP, SKIP_REASON)
class S68AtelierAuditAndBoundary(AtelierScenario):
    """The audit loses no update under concurrency, and the pilot cannot step outside the world of the Atelier."""
    PREFIX = "it_s68_boundary"

    async def test_parallel_calls_are_all_audited_and_the_outside_is_refused_before_effect(self):
        d, cid = self.d, self.PREFIX
        await self.reset_atelier()
        stocks = [intention(f"stock_{i}", f"{LOGISTIQUE}/stock.verifier", {"sku": "BAT-36"}, "user") for i in range(24)]
        outside = {"intention_update": "Lire hors du monde.", "intentions": [{
            "id": "outside_read", "target_capacity": "/root/agentic/matter.read", "target_type": "matter",
            "parameters": {"matter_id": "continuity_it_s68_boundary", "read_mode": "data"}, "await_response": False}]}
        await d.reset_world([
            {"when": {"continuity": cid, "stimulus": "execution_result"}, "then": {"output": say("Lecture hors monde refusée.")}},
            {"when": {"continuity": cid, "stimulus": "none", "message_contains": "hors monde"}, "then": {"output": outside}},
            {"when": {"continuity": cid, "call_index": 2}, "then": {"output": say("24 stocks vérifiés.")}},
            {"when": {"continuity": cid, "call_index": 1}, "then": {"output": awaited(*stocks)}},
        ])
        await d.create(cid, intention="Vérifier sans sortir du monde.", pilot_ref=FAKE_PILOT)
        await d.send(cid, f"{cid}_m1", "Vérifie 24 fois BAT-36.")
        await d.quiet(cid, timeout=60)
        calls = [c for c in await self.atelier_calls() if c["tool"] == "stock.verifier"]
        self.assertEqual(sorted(c["call_index"] for c in calls), list(range(1, 25)))

        await d.send(cid, f"{cid}_m2", "Lis un élément hors monde.")
        await d.quiet(cid, timeout=60)
        await d.assert_invariants(cid)
        journal = await d.journal(cid)
        refused = [m for m in journal if m["kind"] == "error" and m["content"].get("event") == "intentions_refused"]
        self.assertEqual(len(refused), 1)
        self.assertEqual(len([c for c in await self.atelier_calls() if c["tool"] == "stock.verifier"]), 24)
        targets = [m["content"]["target_capacity"] for m in journal if m["kind"] == "capacity_intention"]
        self.assertNotIn("/root/agentic/matter.read", targets)


@unittest.skipIf(SKIP, SKIP_REASON)
class S69AtelierInvalidReadInAGroup(AtelierScenario):
    """A real model sent a matter.read without matter_id next to a valid query: the group ends with one error and one success, and the treatment goes on."""
    PREFIX = "it_s69_invalid_read"

    async def test_an_invalid_call_in_a_group_does_not_fail_the_treatment(self):
        d, cid = self.d, self.PREFIX
        await self.reset_atelier()
        group = awaited(
            intention("read_without_id", f"{COMMERCE}/matter.read", {}, "matter"),
            intention("vocab", "/root/vocabulary.query", {"axis": "objective"}))
        await d.reset_world([
            {"when": {"continuity": cid, "call_index": 2}, "then": {"output": say("Lecture invalide constatée, vocabulaire obtenu.")}},
            {"when": {"continuity": cid, "call_index": 1}, "then": {"output": group}},
        ])
        await d.create(cid, intention="Tolérer une lecture invalide.", pilot_ref=FAKE_PILOT)
        await d.send(cid, f"{cid}_m1", "Lis la commande.")
        await d.quiet(cid, timeout=60)
        await d.assert_invariants(cid)
        journal = await d.journal(cid)
        self.assertEqual([m["content"]["content"] for m in journal if m["kind"] == "pilot"], ["Lecture invalide constatée, vocabulaire obtenu."])
        self.assertEqual([m for m in journal if m["kind"] == "error" and m["content"].get("event") == "treatment_failed"], [])


@unittest.skipIf(SKIP, SKIP_REASON)
class S70AtelierSuccessorGroupWithErrors(AtelierScenario):
    """Found by the real pressure profile: right after a succession, the successor's awaited group came back with errors and the treatment failed."""
    PREFIX = "it_s70_successor_errors"

    def cids(self):
        return [self.PREFIX, f"{self.PREFIX}_g2"]

    async def test_a_successor_survives_a_group_whose_calls_all_fail(self):
        d, cid = self.d, self.PREFIX
        successor = f"{cid}_g2"
        await self.reset_atelier()
        summary = json.dumps({"commande_active": "CMD-1042"}, ensure_ascii=False)
        bad = awaited(
            intention("bad_a", f"{SUPPORT}/read.meaning", {"element_kind": "matter", "element_name": "client_c-17"}),
            intention("bad_b", f"{COMMERCE}/read.meaning", {"element_kind": "matter", "element_name": "commande_cmd-1042"}))
        await d.reset_world([
            {"when": {"continuity": cid, "compaction": True}, "then": {"output": {"succession": {"summary": summary}}}},
            {"when": {"continuity": cid, "call_index": 1}, "then": {"output": say("Dossier CMD-1042."), "usage": {"input_tokens": 14000}}},
            {"when": {"continuity": successor, "call_index": 2}, "then": {"output": say("Lectures invalides constatées.")}},
            {"when": {"continuity": successor, "call_index": 1}, "then": {"output": bad}},
        ])
        await d.create(cid, intention="Tenir le dossier.", pilot_ref=FAKE_PILOT)
        await d.send(cid, f"{cid}_m1", "Où en est le dossier ?")
        await d.quiet(cid, timeout=60)
        await d.send(cid, f"{cid}_m2", "Relis les fiches.")

        async def successor_exists():
            return await d.exists(AGENTIC, f"continuity_{successor}")
        await d.until(successor_exists, "the successor", timeout=40)
        await d.quiet(cid, successor, timeout=60)
        await d.assert_invariants(cid, successor)
        journal = await d.journal(successor)
        self.assertEqual([m for m in journal if m["kind"] == "error" and m["content"].get("event") == "treatment_failed"], [])
        self.assertEqual([m["content"]["content"] for m in journal if m["kind"] == "pilot"], ["Lectures invalides constatées."])


if __name__ == "__main__":
    unittest.main()
