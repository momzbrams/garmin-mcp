# Phase 1 — Garmin Connect Personal API et MCP en Go

Recherche documentaire effectuée le **29 décembre 2026**, sur `develop`. Aucun développement, appel authentifié Garmin, commit ou déploiement effectué. `SPEC.md` ne contient actuellement aucune exigence détaillée.

## Conclusion de faisabilité

**Un MCP en Go pour consulter ses propres données Garmin depuis ChatGPT est techniquement faisable selon les documentations officielles.** La Personal API fournit un accès officiel individuel ; le SDK MCP Go et le transport HTTP requis sont disponibles. La validation de bout en bout reste à effectuer avec un compte Garmin, une clé personnelle et une connexion ChatGPT autorisée.

Le périmètre recommandé est personnel, non commercial et en lecture seule. La Personal API ne doit pas être assimilée aux offres Business/Enterprise, à Connect IQ, ni aux routes privées utilisées par certaines bibliothèques communautaires. Un produit commercial ou destiné à plusieurs utilisateurs nécessite d'étudier le programme Garmin adapté. [FAQ officielle Garmin](https://developer.garmin.com/gc-developer-program/personal/personal-faq/).

## Sources et méthode

- [Swagger officiel Personal API](https://developer.garmin.com/gc-developer-program/personal/swagger-docs/) : OpenAPI **3.0.1**, titre `Garmin Connect Personal API`, version **1.0.0** ; inventaire de **28 opérations GET sur 28 chemins**. Le POST d'authentification est documenté séparément dans la FAQ.
- Le document OpenAPI est embarqué dans le JavaScript de la page. Extraction du seul objet JSON, sans exécution de l'application, depuis le [bundle officiel consulté](https://developer.garmin.com/component---src-pages-gc-developer-program-personal-swagger-docs-js-5144a0610f73be36e38c.js). Empreinte SHA-256 du JSON canonique, clés triées, UTF-8, sans espaces : `e51bd1962e7200704d1e7ce9a4e243fa85c35695452a36f16f57f5edca4096f9`. Cette URL peut changer lors d'une publication Garmin ; repartir alors de la page Swagger.
- [Client Python publié par Garmin](https://github.com/garmin/connect-personal-api-python/tree/958ef5883ba3b74f1b27a5c00dafc4e96351e723), consulté au commit `958ef5883ba3b74f1b27a5c00dafc4e96351e723` : recoupement des routes, en-têtes et formats d'authentification. Il sert de référence, sans imposer Python au projet Go.
- [SDK MCP Go officiel](https://github.com/modelcontextprotocol/go-sdk), [exemple Go OpenAI](https://developers.openai.com/plugins/build/app-quickstart), [connexion à ChatGPT](https://developers.openai.com/plugins/deploy/connect-chatgpt) et [authentification OpenAI](https://developers.openai.com/plugins/build/auth) : faisabilité du transport et de l'intégration.

Les valeurs absentes des sources sont indiquées comme non documentées. Aucune limite issue d'une API d'entreprise ou d'un client non officiel n'est transposée à la Personal API.

## Accès et authentification Garmin

Bases annoncées par le Swagger : `https://personal.connectapi.garmin.com` et `https://personal.connectapi.garmin.cn`. Sélectionner celle correspondant au compte ; la région chinoise n'a pas été testée.

Créer la clé dans Garmin Connect Web, page Personal API Key, après acceptation des conditions. Durées proposées : 30, 90, 180 jours ou un an ; la clé n'est affichée qu'une fois. Sa suppression invalide aussi les jetons associés.

| Méthode | Chemin | Authentification | Résultat |
| --- | --- | --- | --- |
| POST | `/personalapitoken-service/personal-api/personal-api-key/token` | `Authorization: ApiKey <key>` | Jeton d'accès |

Le jeton est valable **24 heures au maximum**, ou jusqu'à l'expiration de la clé si elle survient avant. Aucun refresh token : refaire l'échange avec la clé. [FAQ Garmin](https://developer.garmin.com/gc-developer-program/personal/personal-faq/).

Le [code d'authentification officiel](https://github.com/garmin/connect-personal-api-python/blob/958ef5883ba3b74f1b27a5c00dafc4e96351e723/src/garmin_personal_api/auth.py) envoie un POST sans corps avec `Accept: */*`, puis lit le jeton JWT sous forme de texte brut. Ne pas supposer une réponse JSON contenant `access_token` ou `expires_in`.

Les GET utilisent `Authorization: Bearer <token>`. Le [client officiel](https://github.com/garmin/connect-personal-api-python/blob/958ef5883ba3b74f1b27a5c00dafc4e96351e723/src/garmin_personal_api/client.py) utilise `Accept: application/json` pour les données et un Accept binaire pour les fichiers. Le Swagger déclare `application/x-zip-compressed` pour le téléchargement : prévoir une archive contenant le fichier original, sans promettre un FIT brut pour toute activité. Les en-têtes et formats réels restent à vérifier sur compte.

## Inventaire des endpoints de données

Toutes les opérations ci-dessous sont des **GET** authentifiés sur la base sélectionnée. Les noms entre accolades sont les paramètres de chemin exacts. Les dates utilisent `YYYY-MM-DD`. « ND » signifie que le maximum de fenêtre n'est pas documenté, et non qu'il est illimité. La fenêtre concerne un appel, pas l'ancienneté accessible. Inventaire établi depuis le [Swagger officiel](https://developer.garmin.com/gc-developer-program/personal/swagger-docs/), recoupé avec le [client Garmin](https://github.com/garmin/connect-personal-api-python/blob/958ef5883ba3b74f1b27a5c00dafc4e96351e723/src/garmin_personal_api/client.py).

| # | Chemin | Données / paramètres query | Fenêtre maximale publiée |
| --- | --- | --- | --- |
| 1 | `/activity-service/activity/activityTypes/simple` | Types d'activité | Sans date |
| 2 | `/activity-service/activity/{activityId}` | Résumé d'activité | Par ID |
| 3 | `/activity-service/activity/{activityId}/workouts` | Entraînements associés | Par ID |
| 4 | `/activitylist-service/activities/search/activities` | Recherche : `start`, `limit`, `startDate`, `endDate` et filtres | ND ; pagination |
| 5 | `/biometric-service/heartRateZones/v2` | Zones FC ; `generateDefaults` | Configuration |
| 6 | `/download-service/files/activity/{activityId}` | Fichier original | Par ID |
| 7 | `/fitnessage-service/fitnessage/v2/{calendarDate}` | Âge fitness ; `fullHistoryScan` | Voir ci-dessous |
| 8 | `/goal-service/goal/user/effective/weightgoal/{startDate}/{endDate}` | Objectifs de poids | ND |
| 9 | `/hrv-service/hrv/{calendarDate}` | VFC journalière | Un jour |
| 10 | `/hrv-service/hrv/daily/{fromDate}/{toDate}` | Résumés VFC | ND |
| 11 | `/metrics-service/metrics/maxmet/daily/{startDate}/{endDate}` | VO2 max ; `sport` multiple | ND |
| 12 | `/nutrition-service/food/logs/{date}` | Nutrition ; `includeGoals`, `includeNutrition`, `includeMedia`, `mealId` | Un jour |
| 13 | `/periodichealth-service/menstrualcycle/summary/{calendarDate}` | Cycle : résumé | Un jour |
| 14 | `/periodichealth-service/menstrualcycle/dayview/{calendarDate}` | Cycle : détail ; `todayDate`, `reducedResponse`, `skipbm`, `includeAnalysis` | Un jour |
| 15 | `/sleep-service/sleep/dailySleep` | Sommeil ; `date` | Un jour |
| 16 | `/sleep-service/sleep/dailySleepSummariesByDate` | Sommeil ; `startDate`, `endDate` | 31 jours |
| 17 | `/userprofile-service/userprofile/settings` | Profil | Configuration |
| 18 | `/usersummary-service/stats/hydration/daily/{startDate}/{endDate}` | Hydratation | 31 jours |
| 19 | `/usersummary-service/stats/steps/daily/{startDate}/{endDate}` | Pas | 28 jours |
| 20 | `/usersummary-service/stats/stress/daily/{startDate}/{endDate}` | Stress | 28 jours |
| 21 | `/usersummary-service/usersummary/daily` | Résumé ; `calendarDate` | Un jour |
| 22 | `/usersummary-service/v2/dailysummaries` | Résumés ; `startDate`, `endDate` | Un an |
| 23 | `/weight-service/weight/all/{startDate}/{endDate}` | Toutes les mesures | 364 jours |
| 24 | `/weight-service/weight/range/{startDate}/{endDate}` | Synthèse ; `includeAll` | ND |
| 25 | `/wellness-service/wellness/bodyBattery/reports/daily` | Body Battery ; `startDate`, `endDate`, `chunks` | 31 jours |
| 26 | `/wellness-service/wellness/daily/spo2acclimation/{calendarDate}` | SpO2 | Un jour |
| 27 | `/wellness-service/wellness/dailyHeartRate` | Fréquence cardiaque ; `date` | Un jour |
| 28 | `/wellnessactivity-service/activity/summary/range/{fromDate}/{untilDate}` | Activités de bien-être | ND |

Particularités du contrat consulté :

- Recherche d'activités : offset `start=0`, taille `limit=99` par défaut côté API ; **99 n'est pas un maximum garanti**. Le client Python choisit 20 par défaut. Dates de début/fin inclusives, basées sur le début local de l'activité. Aucune date historique minimale publiée.
- Autres filtres de recherche : `favorite`, `sortOrder`, `excludeChildren`, `sortBy`, `search`, `activityType`, `activitySubType`, `eventType`, `minDistance`, `maxDistance`, `minDuration`, `maxDuration`, `minElevation`, `maxElevation`, `upperLatitude`, `rightLongitude`, `lowerLatitude`, `leftLongitude`, `lowerMaxDepth`, `upperMaxDepth`, `decoDive`, `minElapsedDuration`, `maxElapsedDuration`, `minBottomTime`, `maxBottomTime`, `minAvgPower`, `excludedActivitySubType`, `requiredField`. Les deux derniers acceptent des paramètres répétés. Type parent et sous-type doivent correspondre ; le filtre géographique demande les quatre coordonnées. Plafond de diagonale mentionné mais non chiffré.
- Âge fitness : dernière information connue à la date cible. `fullHistoryScan=true` par défaut ; `false` restreint la recherche aux 28 jours précédant cette date. Ce comportement ne garantit pas la conservation de tout l'historique.
- Nutrition : les trois options `include*` valent true par défaut. Les résumés quotidiens généraux peuvent contenir notamment calories et Body Battery ; cela ne garantit pas toutes les séries détaillées de Garmin Connect.
- Cycle : `reducedResponse`, `skipbm`, `includeAnalysis` valent false par défaut. `todayDate` fournit la date courante de référence pour les prédictions.
- `includeAll=false` par défaut pour la synthèse de poids ; true inclut toutes les mesures journalières. Ne pas lui attribuer automatiquement la limite de 364 jours de l'autre route.
- `chunks` découpe une journée Body Battery en intervalles avec minima/maxima ; aucune borne chiffrée publiée. Le paramètre de zones FC `generateDefaults` vaut true par défaut.
- VFC : réponses 204 explicitement documentées ; une absence de données doit rester distincte d'une valeur zéro. Les autres routes ne déclarent pas toutes les mêmes erreurs.
- Aucune opération d'écriture de données ni route autonome de planification d'entraînement, webhook ou synchronisation poussée n'apparaît dans ce contrat. `/workouts` lit les entraînements d'une activité existante.

## Quotas et plages historiques

La [FAQ officielle](https://developer.garmin.com/gc-developer-program/personal/personal-faq/) confirme l'existence de limites ajustables, **sans chiffre public**. Le contrat examiné ne définit ni quota minute/jour, ni capacité de rafale, ni nombre de connexions, ni en-têtes de quota, ni schéma 429. Il ne faut donc pas annoncer « 100 requêtes/minute » comme une garantie officielle.

Trois notions doivent rester séparées : fenêtre maximale d'un appel (table), profondeur historique effectivement disponible sur Garmin, et conservation locale après récupération. **Aucune profondeur historique globale garantie n'a été trouvée** dans les sources officielles consultées. Un exemple de date `1989-10-01` dans un schéma n'est pas une date minimale d'accès. La FAQ ne précise pas de rétention historique côté serveur ; sa réponse sur la conservation concerne les données déjà récupérées.

Décisions proposées pour la phase de développement, à traiter comme des choix du projet :

- Limiteur configurable partagé par compte, concurrence initiale de 1 et plafond initial conservateur de 1 requête/seconde ; ce réglage ne garantit pas l'absence de limitation Garmin. Compter également l'authentification dans le budget.
- Sur 429, respecter `Retry-After` s'il existe ; sinon attente exponentielle avec aléa, nombre de reprises et durée totale bornés. Éviter tout test de saturation. Pour les erreurs 5xx et réseau, reprises limitées ; pour 401, au plus un nouvel échange de jeton, puis échec explicite. Ne pas boucler sur 400/403.
- Découper les intervalles en fenêtres disjointes, avec bornes inclusives lorsque documentées. Pour les limites en jours, compter prudemment les deux dates ; par exemple 28 jours du 1 au 28 inclus. Pour « un an », commencer avec des lots de 364 dates au maximum jusqu'à vérification des années bissextiles et du calcul serveur.
- Pour les fenêtres ND, commencer avec de petits lots configurables ; déterminer les limites par des essais ponctuels et bornés. Paginer les activités sans boucle infinie et dédupliquer par ID si les données changent entre deux pages.
- Cache par compte, jeu de données et période, avec reprise d'import et rafraîchissement des jours récents susceptibles d'être corrigés. Borner le travail par appel MCP et renvoyer un curseur pour les imports longs.

## Architecture MCP Go proposée

Flux cible : **ChatGPT → MCP Go authentifié → Personal API Garmin**.

1. Client Garmin Go utilisant `net/http`, délais et annulation via contexte ; modèles typés progressivement à partir du Swagger. Garder les identifiants int64 exacts, les dates locales et les unités documentées ; ne pas transformer les valeurs manquantes en zéro.
2. Cache du jeton Garmin côté serveur ; un seul renouvellement simultané par compte. Clé et jeton exclus des arguments/outils, des réponses au modèle et des journaux.
3. Adaptateurs vers un petit ensemble d'outils explicites : profil, recherche/détail d'activités, résumés quotidiens, sommeil, VFC. Étendre ensuite aux autres métriques. Annotations de lecture seule, schémas d'entrée bornés, résultats structurés et pagination. Les noms d'outils et limites de sortie seront définis en phase 2.
4. SDK `github.com/modelcontextprotocol/go-sdk/mcp` : outils typés via `mcp.AddTool`, endpoint `/mcp` via `mcp.NewStreamableHTTPHandler`. Le [SDK officiel](https://github.com/modelcontextprotocol/go-sdk) fournit aussi des primitives OAuth ; il ne remplace pas le fournisseur d'identité.

L'[exemple officiel OpenAI](https://developers.openai.com/plugins/build/app-quickstart) présente Go **1.26+** et le SDK **v1.8.0**. C'est une référence de compatibilité documentaire à figer et vérifier au démarrage du développement, pas une version installée ou testée dans ce dépôt. Une interface graphique n'est pas nécessaire pour un MCP exposant seulement des outils.

### Connexion et authentification ChatGPT

Pour un endpoint distant, prévoir HTTPS public et Streamable HTTP sur `/mcp`. La documentation propose aussi Secure MCP Tunnel pour relier un serveur privé ; un serveur stdio local isolé ne devient pas accessible à ChatGPT sans mécanisme de connexion. L'accès aux serveurs personnalisés dépend des permissions du compte et de l'espace ChatGPT. [Connexion officielle](https://developers.openai.com/plugins/deploy/connect-chatgpt).

**Les deux authentifications doivent rester distinctes.** ChatGPT ne sait pas présenter une clé API personnalisée à ce serveur ; l'échange Garmin ApiKey → jeton ne fournit pas à lui seul le flux de connexion MCP attendu. Prévoir un fournisseur OAuth 2.1 établi, authorization code avec PKCE S256, découverte des métadonnées de ressource protégée et du serveur d'autorisation, et un mode de client supporté. Vérifier signature, émetteur, audience, expiration et droits du jeton MCP. La clé Garmin reste configurée dans le serveur privé du propriétaire. [Authentification OpenAI](https://developers.openai.com/plugins/build/auth).

Pour une exposition publique contenant des données de santé, l'absence d'authentification ne convient pas au périmètre retenu. L'utilisation d'un tunnel devra être validée selon ses propres garanties d'accès ; elle n'est pas présumée supprimer le besoin d'autorisation de l'utilisateur.

## Conditions de validation avant utilisation réelle

La phase documentaire est terminée. Les vérifications suivantes appartiennent à la réalisation et à sa recette ; elles ne sont pas revendiquées comme exécutées :

| Vérification | État / critère attendu |
| --- | --- |
| Clé et jeton Garmin | Non fournis ; obtenir un jeton et vérifier son format sans le journaliser |
| Accès depuis l'hébergement envisagé | Non testé ; POST de jeton puis un GET de profil depuis cet environnement |
| Historique réel | Non testé ; sélectionner une donnée connue ancienne et une récente, mesurer disponibilité et limites de fenêtre sans exploration massive |
| Limites des intervalles | Tester début=fin, 28/31/364 dates et limites adjacentes ; clarifier « un an » et les bornes des routes qui ne les précisent pas |
| Quota réel | Non publié ; examiner les en-têtes reçus et gérer une éventuelle limitation sans la provoquer volontairement |
| Schémas / fichiers | Vérifier unités, valeurs nulles, 204, réponses volumineuses et type d'archive ; ne pas envoyer les binaires bruts au modèle |
| Transport MCP | MCP Inspector : initialisation, liste et appel des outils, validation des entrées et des résultats |
| Authentification MCP | Connexion OAuth ChatGPT, refus des jetons invalides et contrôle du propriétaire autorisé |
| Parcours ChatGPT | Conversation réelle : sélection du bon outil et réponse appuyée sur les données récupérées |

Ces inconnues ne bloquent pas la conception d'un prototype personnel ; elles empêchent de garantir dès maintenant le fonctionnement opérationnel, un quota précis ou un historique complet. La FAQ rappelle également la responsabilité du propriétaire quant au stockage et au traitement de ses données par des tiers : ne transmettre que les informations nécessaires à la demande. [FAQ Garmin](https://developer.garmin.com/gc-developer-program/personal/personal-faq/).

## Précisions pour le premier jalon Go

La recherche ci-dessus reste acquise ; seuls les contrats utilisés par le premier client ont été recoupés pendant l'implémentation avec le Swagger et le client Python officiels déjà cités.

- `/usersummary-service/usersummary/daily?calendarDate=YYYY-MM-DD` renvoie directement `UserDailySummaryDto`, avec notamment `totalSteps`, `totalKilocalories`, `restingHeartRate`, `averageStressLevel`, `bodyBatteryAtWakeTime` et `averageSpo2`.
- La route groupée `/usersummary-service/v2/dailysummaries` utilise un **autre modèle** : `ApiDocumentListUserDailySummaryV2DTO`, enveloppe `data` de `UserDailySummaryV2DTO`. Les métriques y sont regroupées sous `movement`, `calories`, `heartRate`, `stress`, `bodyBattery` et `pulseOx`. Ne pas réutiliser le modèle plat pour l'import groupé à venir.
- `/sleep-service/sleep/dailySleep?date=YYYY-MM-DD` renvoie directement `DailySleepDTO`, et la route `dailySleepSummariesByDate` un tableau de ce modèle. Le client Go initial conserve des mesures scalaires explicites, sans identifiants de profil ni champs inconnus. Les valeurs absentes/nulles restent distinctes de zéro.
- Les jetons sont conservés uniquement en mémoire dans ce jalon. Leur `exp` sert au renouvellement anticipé avec une durée locale plafonnée à 24 heures ; cette lecture ne constitue jamais une vérification d'identité pour un appel entrant MCP.

Les essais de ce jalon utilisent des serveurs HTTP locaux et des données synthétiques. Les schémas et disponibilités réels restent à vérifier lors de la recette Garmin authentifiée.
