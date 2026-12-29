# Garmin MCP — project brief

Mandat enregistré le 29 décembre 2026. Ce fichier conserve la demande de référence ; `PROGRESS.md` indique les jalons validés et la prochaine reprise.

## Objectif

Développer intégralement un serveur MCP open source compatible ChatGPT pour le suivi personnalisé de la santé, du sommeil, de la récupération et des entraînements à partir de la Garmin Connect Personal API officielle. Domaine prévu : `garmin-mcp.nevivo.ca`. Aucun frontend demandé.

## Exigences

- Go, SDK MCP officiel, HTTP natif, Streamable HTTP et STDIO ; aucun runtime Node.js ou Python pour le serveur.
- API Garmin officielle exclusivement. Références : [Swagger](https://developer.garmin.com/gc-developer-program/personal/swagger-docs/), [client Python Garmin](https://github.com/garmin/connect-personal-api-python), [SDK MCP Go](https://github.com/modelcontextprotocol/go-sdk). Documenter endpoints, métriques, quotas, pagination et profondeur historique dans `RESEARCH.md`, en distinguant les faits vérifiés des inconnues.
- Client Go avec renouvellement automatique des jetons, requêtes groupées, gestion bornée des erreurs 429 et cache JSON persistant. Import historique progressif et reprenable ; actualiser uniquement les données nécessaires.
- Outils pour sommeil, HRV/VFC, Body Battery, stress, fréquence cardiaque, SpO2, pas, calories, poids, VO2 max et activités. Analyses et comparaisons quotidiennes, hebdomadaires, mensuelles et annuelles.
- Exclure les coordonnées GPS des données stockées et retournées. Authentification distante compatible ChatGPT, distincte de la clé Garmin.
- Docker distroless et préparation Coolify ; installation auto-hébergée pour d'autres utilisateurs, dépôt GitHub public, licence MIT. README, installation Docker, configuration Garmin et connexion ChatGPT en anglais.
- Tests unitaires, intégration, sécurité, MCP Inspector et validation réelle dans ChatGPT. Ne déclarer le projet terminé qu'après la validation réelle du MCP.

## Contraintes

- Aucun mot de passe Garmin, scraping, endpoint non officiel, Redis ou PostgreSQL.
- Aucun secret ni donnée personnelle sur GitHub. Ne jamais demander la clé API dans Telegram ; demander sa configuration sécurisée côté serveur seulement lorsqu'elle devient nécessaire.
- Travailler sur `develop`, respecter les fichiers protégés et les fonctionnalités existantes ; code en anglais et rapports en français.
- Ne jamais effectuer de commit, push ou déploiement. L'orchestrateur publie les jalons ; un déploiement en production nécessite une approbation explicite.

## Exécution et critères de passage

Travailler séquentiellement, un jalon fonctionnel cohérent et publiable par tour. Préserver le contexte dans un court `PROGRESS.md`, ne pas recommencer les étapes validées, effectuer les vérifications pertinentes puis arrêter le tour. L'orchestrateur valide, commit/push et reprend le travail.

Ordre de réalisation prévu :

1. Recherche officielle : déjà terminée dans le dépôt à la reprise ; conserver `RESEARCH.md`.
2. Client Garmin Go : authentification, premières lectures, résilience HTTP et tests sans compte réel.
3. Cache JSON sécurisé, récupération des autres métriques, pagination et import historique progressif.
4. Outils MCP, analyses temporelles, STDIO et Streamable HTTP.
5. Authentification distante compatible ChatGPT et tests de sécurité.
6. Docker distroless, configuration Coolify, MIT et documentation d'auto-hébergement.
7. Recette authentifiée Garmin, MCP Inspector et ChatGPT ; déploiement seulement après autorisation.

Le découpage peut être affiné selon les résultats sans sauter les validations. Un test simulé ne remplace pas un test réel. Chaque fin de tour utilise exactement un statut `NEVIVO_STATUS` parmi MILESTONE, COMPLETE, BLOCKED ou PARTIAL ; COMPLETE exige une recette réelle réussie.
