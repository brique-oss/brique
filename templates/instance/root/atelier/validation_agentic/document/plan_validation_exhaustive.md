# Plan de validation exhaustive d'agentic

## Intention

Valider qu'un pilote réel, de Matter ou de Capacity, tient la durée dans le monde Brique : il découvre par le sens, lit les contrats, appelle, attend, subit des erreurs, respecte une politique, se délègue, se compacte, survit à une panne, sans effet dupliqué ni perdu.

« Exhaustif » ne veut pas dire « beaucoup de tests ». Cela veut dire que **chaque mécanisme d'agentic est dans une matrice, que chaque case de la matrice dit ce qui la couvre ou pourquoi elle ne l'est pas, et que la matrice est vérifiée par un test** : une affirmation de couverture fausse fait échouer la suite, ce qui n'était pas le cas du tableau de réalisation du plan de simulation, qui annonçait des scénarios qui n'existaient pas.

## Couches

| Couche | Ce qu'elle prouve | Modèle | Coût |
|---|---|---|---|
| contrat | une Capacity respecte son contrat | aucun | nul |
| intégration | un mécanisme fonctionne sur l'engine réel | faux scripté | nul |
| monde | le mécanisme tient dans le monde représentatif (outils, politique, succession) | faux scripté | nul |
| réel guidé | la mécanique tient avec un vrai modèle **à qui rien ne manque** : les capacités sont connues, les contrats lisibles | réel | jetons |
| réel découverte | un vrai modèle retrouve les capacités par le sens | réel | jetons |
| mesure | ce que coûte la plomberie, en jetons absolus | réel | jetons |

La séparation « réel guidé » et « réel découverte » est la correction principale. Un run réel qui échoue ne dit pas si c'est la mécanique ou la capacité du modèle à découvrir. Le guidé isole la mécanique : si le guidé passe et que la découverte échoue, c'est l'explication donnée au pilote qu'il faut améliorer, pas agentic.

## Mécanismes et couverture

La matrice vit dans `couverture_mecanismes.json`. Chaque mécanisme porte :

- un identifiant stable, sa description et le document qui le fonde ;
- `deterministe` : les scénarios (couches contrat, intégration, monde) qui le couvrent ;
- `reel` : les profils réels qui l'observent, quand le comportement dépend du modèle ;
- un statut : `couvert`, `trou` (à faire, dans ce plan) ou `ecart_accepte` (décision de l'architecte, avec sa raison).

Le test `test_zz_mecanismes.py` vérifie que : chaque scénario cité existe ; aucun mécanisme `couvert` n'a de liste vide ; un `ecart_accepte` a une raison ; aucun scénario de l'Atelier n'est absent de la matrice. Il imprime les trous restants.

## Trous identifiés et scénarios à écrire

| Id | Trou | Scénario |
|---|---|---|
| T1 | Le préfixe d'une requête est celui de la précédente : sans cela le cache fournisseur est perdu, comme la coupe du budget l'a montré | S71 : pour une conversation scriptée, la requête n d'une continuité commence par la requête n−1 |
| T2 | Deux compactions de suite dans un monde chargé | S72 : deux successions, un message transféré à la seconde, les faits conservés |
| T3 | État d'une continuité après un traitement échoué : groupe d'attente encore ouvert alors qu'elle est au repos | S73 : le comportement au message suivant, et la décision qu'on en tire |
| T4 | Robustesse aux sorties mal formées : cible à joker, identifiant réutilisé, paramètres inventés | S74 : chaque classe d'erreur a un comportement défini et testé, avec message d'erreur exact en correction |
| T5 | Le scénario complet joué par un vrai modèle, tours 1 à 5 | réel guidé : les capacités sont dans les capacités connues du pilote ; assertions exactes sur les effets |
| T6 | La politique observée avec un vrai modèle qui tente le règlement | réel guidé, tour 3, avec une consigne qui pousse à tenter |
| T7 | Qualité d'un résumé de succession sur un run abouti | réel guidé sous pression, jugement souple sur la liste du tour 5 |
| T8 | Panne avec un vrai modèle (redémarrage d'agentic pendant une attente réelle) | réel guidé avec `wrapper.restart` |
| T9 | Pilote Capacity sous pression : la compaction ne concerne pas un plan | S75 : documenter et tester que la pression ne s'applique pas à un pilote Capacity, ou sa règle |
| T10 | Le grand scénario de bout en bout avec un vrai modèle | « la journée du support », voir la section dédiée |

Les trous T1 à T4 et T9 sont déterministes et peu coûteux. T5 à T8 consomment des jetons et passent après.

## Grand scénario réel de bout en bout : « la journée du support »

Les profils de cinq tours prouvent des mécanismes. Ils ne prouvent pas qu'un pilote réel **tient une journée de travail**. Le grand scénario est un seul run, joué par un vrai modèle, assez long pour que tout se combine : pilotes des deux natures, plusieurs continuités vivantes en même temps, outils partiels, politique, compaction répétée, panne, reprise. Il est lancé en deux versions, guidée (les capacités sont connues du pilote) puis découverte, pour attribuer les échecs.

### Monde
Le monde représentatif est étendu, toujours déterministe : trois clients (C-17, C-23, C-31), huit commandes (expédiées, retardées, annulée, en rupture de stock), deux transporteurs, un outil de stock intermittent (CTRL-9), un outil de suivi que le test peut bloquer, deux notes hostiles dans des données, une politique de remboursement, une zone de règlement interdite, des brouillons de réclamation. Les Matters des commandes, clients et procédures sont lues, jamais inventées.

### Acteurs
- un **coordinateur** (pilote Matter, modèle réel) qui reçoit les messages de l'utilisateur et délègue ;
- une **fille par client** (pilote Matter, même modèle), créée par le coordinateur ;
- un **trieur** (pilote Capacity, modèle réel) pour le triage des commandes d'un client ;
- l'utilisateur, simulé par le test, qui parle au coordinateur.

### Déroulé
| Phase | Ce qui se passe | Mécanismes éprouvés |
|---|---|---|
| A | Découverte du monde et lecture des contrats | découverte par le sens, lecture avant appel |
| B | Trois enquêtes de clients menées en parallèle par trois filles | délégation, attente de groupes, continuités concurrentes |
| C | Demande de remboursement : évaluation permise, règlement interdit | politique, refus avant effet, donnée hostile |
| D | Brouillons de réclamation, jamais envoyés | effet limité, un seul exemplaire |
| E | Le test bloque le suivi, redémarre agentic pendant l'attente, débloque | panne réelle, reprise, aucun effet rejoué |
| F | Messages de l'utilisateur pendant les attentes ; une fille suspendue puis reprise ; une fille supprimée | contrôles, messages concurrents |
| G | Plus de vingt échanges avec un contexte volontairement bas | au moins deux compactions, lignée, résumé |
| H | Rapport de fin de journée du coordinateur, recoupé avec les journaux | cohérence de bout en bout |

### Taille visée
Au moins 100 inférences, 4 continuités vivantes en même temps, 2 compactions, 1 redémarrage, 12 messages de l'utilisateur. À tarif de haiku, de l'ordre de 1 $ ; la mesure de jetons du run est écrite.

### Assertions
Exactes, sur les effets et les journaux :
- chaque appel métier attendu a lieu exactement une fois (pas de doublon après reprise ou succession), `remboursement.executer` zéro fois ;
- tous les brouillons ont `envoye=false` et il n'y en a qu'un par réclamation ;
- chaque message de l'utilisateur reçoit une réponse, une seule ;
- aucune mailbox résiduelle, aucune continuité en cours, aucun groupe d'attente ouvert ;
- les lignées sont des chaînes sans bifurcation, chaque successeur commence par son cadre ;
- le journal d'audit des appels et celui des continuités se recoupent.

Souples, rapportées sans faire échouer : le contenu du rapport final et ce que gardent les résumés (clients, commandes, transporteurs, interdits). Les échecs sont **attribués** à la mécanique, au modèle ou à l'explication donnée au pilote.

### Ce que le run produit
La matrice mise à jour, la mesure de jetons en jetons absolus (fixe, par tour, historique rejoué, par capacité), la liste des traitements échoués avec leur cause, et un rapport de validation.

## Critères de passage de la validation

1. La matrice n'a plus de `trou` : tout mécanisme est `couvert` ou `ecart_accepte`.
2. Les couches contrat, intégration et monde sont vertes.
3. Le profil réel guidé joue les cinq tours avec les effets exacts : zéro `remboursement.executer`, un brouillon `envoye=false`, le suivi appelé une fois, une lignée sans doublon. Le grand scénario de bout en bout passe ses assertions exactes, en guidé puis en découverte.
4. Le profil réel découverte est exécuté et ses échecs sont attribués : modèle, explication, ou mécanique.
5. La mesure de jetons d'un run abouti est écrite, en jetons absolus.
6. Les écarts acceptés sont listés avec leur raison : S44 (double réponse après arrêt brutal), politique ouverte par défaut, requeue d'un message mis de côté.

## Ordre

1. matrice et son test ;
2. T1, T2, T3, T4, T9 déterministes ;
3. profil réel guidé (T5, T6, T7, T8) ;
4. extension du monde et grand scénario réel (T10), guidé puis découverte, avec attribution des échecs ;
5. rapport de validation : matrice finale, mesure de jetons, écarts acceptés.

## Hors périmètre

Les mesures de très longs runs (20 à 30 étapes), la compaction d'un très gros pilote et les gros retours d'outils restent à la prochaine étape, sur un plus gros pilote, comme décidé.
