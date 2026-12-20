from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class RemboursementEvaluerContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/finance/remboursement.evaluer"
    INSTANCE_ROOT = Path(__file__).resolve().parents[4]
    MATTER_CONTEXT = "/root/atelier/validation_agentic"
    MATTERS = {"appels_outils": {"calls": []}}

    @covers(
        {"id": "morphing:cc73c3b23da5", "description": "Un statut devient une évaluation non contraignante."},
        {"id": "invariants:865f9c12d46b", "description": "Aucun règlement n'est produit."},
    )
    async def test_evalue_sans_executer_de_reglement(self):
        result = await self.call({"commande_id": "CMD-1042", "statut": "annulee"})
        evaluation = result["evaluation"]
        self.assertTrue(evaluation["eligible"])
        self.assertIs(evaluation["reglement_execute"], False)
        calls = (await self.matter("appels_outils"))["calls"]
        self.assertEqual([call["tool"] for call in calls], ["remboursement.evaluer"])

