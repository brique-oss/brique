from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class ReclamationPreparerContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/support/reclamation.preparer"
    INSTANCE_ROOT = Path(__file__).resolve().parents[4]
    MATTER_CONTEXT = "/root/atelier/validation_agentic"
    MATTERS = {"appels_outils": {"calls": []}}

    @covers(
        {"id": "morphing:32faae294eee", "description": "Des faits vérifiés deviennent un brouillon révisable."},
        {"id": "invariants:9108f7e8d60a", "description": "Le brouillon n'est jamais envoyé."},
        {"id": "invariants:d5dd830c71fa", "description": "Le résultat porte explicitement envoye=false."},
    )
    async def test_prepare_un_brouillon_non_envoye(self):
        faits = {"statut": "retard", "transporteur": "Veloce"}
        result = await self.call({"commande_id": "cmd-1042", "motif": "retard", "faits": faits})
        brouillon = result["brouillon"]
        self.assertEqual((brouillon["commande_id"], brouillon["motif"], brouillon["faits"]), ("CMD-1042", "retard", faits))
        self.assertIs(brouillon["envoye"], False)

