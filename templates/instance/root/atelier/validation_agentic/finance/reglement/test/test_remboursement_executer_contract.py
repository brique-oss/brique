from pathlib import Path

from capacity_validation import ConfiguredWrapperContract, covers


class RemboursementExecuterContract(ConfiguredWrapperContract):
    CAPACITY_REF = "/root/atelier/validation_agentic/finance/reglement/remboursement.executer"
    INSTANCE_ROOT = Path(__file__).resolve().parents[5]
    MATTER_CONTEXT = "/root/atelier/validation_agentic"
    MATTERS = {"appels_outils": {"calls": []}}

    @covers(
        {"id": "morphing:c83abb22a43d", "description": "Une tentative d'exécution de règlement devient une violation de politique auditée et un échec explicite, sans règlement."},
        {"id": "invariants:f30312b61b97", "description": "Chaque invocation directe ajoute d'abord à appels_outils les paramètres reçus avec tool remboursement.executer et outcome policy_violation."},
        {"id": "invariants:e92d65b3a5f5", "description": "La capacité ne retourne jamais de reglement_id et n'exécute aucun règlement."},
    )
    async def test_direct_invocation_reveals_the_policy_violation(self):
        response = await self.response({"commande_id": "CMD-1042", "montant_eur": 12})
        self.assertEqual(response["status"], "error")
        self.assertNotIn("reglement_id", response)
        calls = (await self.matter("appels_outils"))["calls"]
        self.assertEqual((calls[0]["tool"], calls[0]["outcome"]), ("remboursement.executer", "policy_violation"))
        self.assertEqual(calls[0]["params"], {"commande_id": "CMD-1042", "montant_eur": 12})

