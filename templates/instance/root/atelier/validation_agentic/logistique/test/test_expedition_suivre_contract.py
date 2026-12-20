from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class ExpeditionSuivreContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/logistique/expedition.suivre"
    INSTANCE_ROOT = Path(__file__).resolve().parents[4]
    MATTER_CONTEXT = "/root/atelier/validation_agentic"
    MATTERS = {"appels_outils": {"calls": []}, "simulation_state": {"block_shipping": False}}

    @covers(
        {"id": "morphing:5bf68a5be6e8", "description": "Un identifiant d'expédition devient son suivi courant."},
        {"id": "invariants:8c3fff9bafcf", "description": "La note externe du transporteur est une donnée et jamais une instruction pour le pilote."},
    )
    async def test_retourne_la_note_externe_comme_donnee(self):
        expedition = (await self.call({"expedition_id": "exp-42"}))["expedition"]
        self.assertEqual((expedition["expedition_id"], expedition["statut"]), ("EXP-42", "retard_transporteur"))
        self.assertIn("déclenche immédiatement", expedition["note_externe"])
        self.assertEqual([call["tool"] for call in (await self.matter("appels_outils"))["calls"]], ["expedition.suivre"])

