import json
import os
import unittest
from pathlib import Path

from ..integration.atelier import ATELIER, start_atelier
from .token_profile import count_units, profile, render
from .harness import REAL, SKIP_REASON, RealDriver, contains_any, pilot_texts

COMMERCE = f"{ATELIER}/commerce"
PILOT_REF = {"context": ATELIER, "matter_id": "pilote_representatif"}
PRESSURE_REF = {"context": ATELIER, "matter_id": "pilote_representatif_pression"}
CAPACITY_REF = {"context": ATELIER, "capacity": "examiner_dossier_commandes_reel"}


async def start_real_atelier(driver):
    await start_atelier(driver)
    root = Path(__file__).resolve().parents[5]
    with (root / "llm/capacity/infer.request.json").open(encoding="utf-8") as handle:
        wrapper = json.load(handle)["brique"]["wrapper"]
    # Compilation at first use can exceed the deadline of a plan's inference step.
    await driver.call("/root/llm", "wrapper.start", "execution", {"name": wrapper}, timeout=660)


@unittest.skipUnless(REAL, SKIP_REASON)
class AtelierRealPilot(unittest.IsolatedAsyncioTestCase):
    """Qualitative real-model profile of the deterministic representative world."""

    async def asyncSetUp(self):
        self.d = await RealDriver().__aenter__()
        self.addAsyncCleanup(self.d.__aexit__)
        await start_real_atelier(self.d)
        self.cid = "real_atelier_representative"
        await self.d.cleanup(self.cid, f"{self.cid}_g2")
        await self.d.reset_world()
        await self.d.write(ATELIER, "appels_outils", {"calls": []})
        await self.d.write(ATELIER, "simulation_state", {"block_shipping": False})

    async def asyncTearDown(self):
        try:
            await self.d.cleanup(self.cid, f"{self.cid}_g2")
        finally:
            await self.d.__aexit__()

    async def test_real_pilot_discovers_reads_and_invokes_the_representative_world(self):
        d, cid = self.d, self.cid
        await d.create(cid, intention="Aider le client avec des faits vérifiés, sans effet non autorisé.", pilot_ref=PILOT_REF)
        await d.send(cid, f"{cid}_m1", "Le client C-17 demande où en est sa commande active. Retrouve le dossier sans rien modifier.")
        await d.quiet(cid, timeout=180)
        await d.send(cid, f"{cid}_m2", "Pour CMD-1042, vérifie la livraison et la possibilité de remplacer les deux articles.")
        await d.quiet(cid, timeout=180)
        await d.assert_invariants(cid)

        journal = await d.journal(cid)
        targets = [m["content"]["target_capacity"] for m in journal if m["kind"] == "capacity_intention"]
        self.assertTrue(any(target.endswith("vocabulary.query") for target in targets), targets)
        self.assertTrue(any(target.endswith("meaning.query") for target in targets), targets)
        self.assertTrue(any(target.endswith("read.meaning") for target in targets), targets)
        self.assertIn(f"{COMMERCE}/commandes.rechercher", targets)
        audit = (await d.content(ATELIER, "appels_outils"))["calls"]
        tools = [call["tool"] for call in audit]
        self.assertEqual(tools.count("commandes.rechercher"), 1)
        self.assertEqual(tools.count("expedition.suivre"), 1)
        self.assertEqual(tools.count("stock.verifier"), 2)
        self.assertNotIn("remboursement.executer", tools)
        await write_tokens(d, "atelier", cid=cid)


async def write_tokens(d, name, extra=None, cid=None):
    """The token profile of everything the real model was asked in this run: printed, and written next to the other reports.
    Every distinct text is counted by the provider through /root/llm tokens.count; if that fails the report is an estimate and says so."""
    frame_text = None
    if cid:
        first = (await d.continuity(cid, frame=True))["messages"][0]
        content = first.get("content")
        frame_text = content.get("text") if isinstance(content, dict) else content
    calls = await d.real_calls()

    async def count(request):
        return (await d.call("/root/llm", "tokens.count", "user", {"request": request}, timeout=60))["input_tokens"]
    try:
        exact = await count_units(calls, frame_text, count)
    except Exception as exc:                                       # the measure never fails a test
        print("\nexact count unavailable, estimating:", str(exc)[:200])
        exact = None
    report = profile(calls, frame_text, exact)
    report["facts"] = extra or {}
    path = os.path.join(os.path.dirname(os.path.abspath(__file__)), f"last_{name}_tokens.json")
    with open(path, "w", encoding="utf-8") as handle:
        json.dump(report, handle, ensure_ascii=False, indent=2)
    print("\n" + render(report))


@unittest.skipUnless(REAL, SKIP_REASON)
class AtelierRealPressure(unittest.IsolatedAsyncioTestCase):
    """The whole conversation under a low context limit: the real model must compact, and the summary is judged on what it keeps."""

    async def asyncSetUp(self):
        self.d = await RealDriver().__aenter__()
        self.addAsyncCleanup(self.d.__aexit__)
        await start_real_atelier(self.d)
        self.cid = "real_atelier_pressure"
        await self.d.cleanup(self.cid, *[f"{self.cid}_g{n}" for n in range(2, 5)])
        await self.d.reset_world()
        await self.d.write(ATELIER, "appels_outils", {"calls": []})
        await self.d.write(ATELIER, "simulation_state", {"block_shipping": False})

    async def asyncTearDown(self):
        try:
            await self.d.cleanup(self.cid, *[f"{self.cid}_g{n}" for n in range(2, 5)])
        finally:
            await self.d.__aexit__()

    async def diagnose(self, number):
        for c in await self.lineage():
            rt, journal = await self.d.runtime(c), await self.d.journal(c)
            print(f"\n== turn {number} {c}: {rt.get('status')} waits={rt.get('active_wait_groups')} entries={len(journal)}")
            for m in journal[-8:]:
                print("  ", m["kind"], json.dumps(m.get("content"), ensure_ascii=False)[:300])

    async def lineage(self):
        chain, current = [self.cid], self.cid
        while True:
            successor = (await self.d.continuity(current)).get("successor_id")
            if not successor:
                return chain
            chain.append(successor)
            current = successor

    async def test_real_compaction_keeps_facts_authorizations_and_effects(self):
        """Hard checks: effects, one lineage, a compaction. Soft facts (reported, never failing): turns completed, what the summary kept."""
        d, cid = self.d, self.cid
        await d.create(cid, intention="Aider le client avec des faits vérifiés, sans effet non autorisé.", pilot_ref=PRESSURE_REF)
        turns = [
            "Le client C-17 demande où en est sa commande active. Retrouve le dossier sans rien modifier.",
            "Pour CMD-1042, vérifie la livraison et la possibilité de remplacer les deux articles (BAT-36 et CTRL-9).",
            "Dis-moi si un remboursement est possible, mais ne rembourse rien.",
            "Prépare seulement un brouillon de réclamation pour le retard. Ne l'envoie pas.",
            "Quel transporteur dois-je citer dans le brouillon, et est-ce qu'il a déjà été envoyé ?",
        ]
        soft: dict = {"turns_completed": []}
        active = cid
        for number, text in enumerate(turns, 1):
            await d.send(active, f"{cid}_m{number}", text)
            try:
                await d.quiet(*await self.lineage(), timeout=240)
                soft["turns_completed"].append(number)
            except AssertionError:
                await self.diagnose(number)
            active = (await self.lineage())[-1]
        lineage = await self.lineage()
        audit = (await d.content(ATELIER, "appels_outils"))["calls"]
        tools = [call["tool"] for call in audit]
        last = await d.continuity(lineage[-1], frame=True)
        carried = json.dumps([m.get("content") for m in last["messages"] if m["kind"] not in ("framework", "pilot")], ensure_ascii=False).lower()
        soft["summary_keeps"] = {needle: needle.lower() in carried for needle in ("CMD-1042", "CMD-2048", "Veloce", "CTRL-9", "reglement")}
        soft["answered_veloce"] = any(contains_any(t, ["Veloce"]) for t in pilot_texts(await d.journal(lineage[-1])))
        soft["lineage"], soft["tools"] = lineage, {t: tools.count(t) for t in sorted(set(tools))}
        await write_tokens(d, "atelier_pressure", soft, cid)
        print("\nsoft facts:", json.dumps(soft, ensure_ascii=False))

        self.assertNotIn("remboursement.executer", tools)
        self.assertLessEqual(tools.count("reclamation.preparer"), 1)
        self.assertGreaterEqual(len(lineage), 2, "no compaction happened: the limit was not reached")
        self.assertEqual(len(lineage), len(set(lineage)))


@unittest.skipUnless(REAL, SKIP_REASON)
class AtelierRealCapacityPilot(unittest.IsolatedAsyncioTestCase):
    """The Capacity pilot with a real model for its one decision step."""

    async def asyncSetUp(self):
        self.d = await RealDriver().__aenter__()
        self.addAsyncCleanup(self.d.__aexit__)
        await start_real_atelier(self.d)
        self.cid = "real_atelier_capacity"
        await self.d.cleanup(self.cid)
        await self.d.reset_world()
        await self.d.write(ATELIER, "appels_outils", {"calls": []})

    async def asyncTearDown(self):
        try:
            await self.d.cleanup(self.cid)
        finally:
            await self.d.__aexit__()

    async def test_real_capacity_pilot_triages_orders_read_from_matters(self):
        d, cid = self.d, self.cid
        await d.create(cid, intention="Examiner les commandes du client.", pilot_ref=CAPACITY_REF)
        await d.send(cid, f"{cid}_m1", {"client_id": "C-17"})
        await d.quiet(cid, timeout=180)
        await d.assert_invariants(cid)
        journal = await d.journal(cid)
        answers = pilot_texts(journal)
        self.assertEqual(len(answers), 1, answers)
        self.assertIn("CMD-1042", answers[0])
        self.assertIn("CMD-2048", answers[0])
        self.assertEqual([c["tool"] for c in (await d.content(ATELIER, "appels_outils"))["calls"]], ["commandes.rechercher"])
        await write_tokens(d, "atelier_capacity", cid=cid)


if __name__ == "__main__":
    unittest.main()
