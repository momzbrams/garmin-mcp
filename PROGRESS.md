# Avancement du projet

## Jalons acquis

- 2026-12-29 — Jalon 1 documentaire terminé : `RESEARCH.md` inventorie 28 GET et le POST d'authentification officiels, les fenêtres publiées, les quotas non chiffrés et la faisabilité d'un MCP Go pour ChatGPT. Ne pas recommencer cette recherche.
- 2026-12-29 — Mandat complet enregistré dans `PROJECT-BRIEF.md`. Jalon 2 validé : module Go et client Garmin en lecture seule, échange ApiKey → JWT texte brut, jeton en mémoire et renouvellement anticipé/après 401, concurrence sérialisée, temporisation incluant l'authentification, reprises bornées des 429/5xx/erreurs de transport, `Retry-After` et maintien du délai entre opérations. Lectures : résumé quotidien, sommeil quotidien et résumés de sommeil jusqu'à 31 dates inclusives. Modèles explicites sans GPS, identifiants de profil ni champs libres ; erreurs expurgées, redirections refusées et réponses bornées. MIT et README anglais ajoutés.

## Validation du jalon 2

- `go test ./...` et `go test -coverprofile=/tmp/garmin-coverage.out ./...` réussis ; couverture : **93,8 %** des instructions. Tests unitaires, intégration HTTP locale et contrôles de sécurité sur données exclusivement synthétiques.
- `go vet ./...`, `git diff --check` et vérification de l'exclusion Git des secrets/données locales réussis.
- `go test -race ./...` non exécuté : le détecteur exige CGO et un compilateur C, absent de cet environnement. Le test concurrent à 16 appels passe, sans remplacer le détecteur de courses.
- Go 1.27.5 téléchargé depuis `go.dev` et vérifié par SHA-256 ; chaîne temporaire dans `/tmp/garmin-toolchain/go`, caches dans `/tmp/garmin-go-build` et `/tmp/garmin-go-path`. Go n'est pas installé globalement. Module sans dépendance externe pour l'instant.

## Prochaine reprise

Mandat de présentation publique en cours. Jalon README anglais terminé : description, fonctionnalités disponibles/prévues, architecture, configuration réelle du client Garmin, développement local, sections Docker/ChatGPT explicitement indisponibles, limites, sécurité, confidentialité et MIT. FAQ Garmin et guide de connexion OpenAI revérifiés. Aucun domaine privé, identifiant de compte ou donnée de santé ajouté au README.

Validation du jalon documentaire : 13 liens contrôlés (cibles locales et ancres résolues), rubriques et avertissement de non-affiliation présents, `go test ./...`, `go vet ./...` et `git diff --check` réussis. Aucun code applicatif ni fichier LICENSE modifié.

Attendre la validation et le commit/push de l'orchestrateur. Prochain jalon de ce mandat : mini-site GitHub Pages responsive en HTML/CSS natif dans `docs/`, sans dépendances externes, puis description et topics GitHub pertinents. Ne pas recommencer le README ; conserver ses distinctions entre fonctions implémentées et prévues. Aucun commit, push, déploiement ou changement des métadonnées distantes effectué à ce stade.

Après la présentation publique, reprendre le développement : cache JSON persistant sécurisé et atomique, intégré aux lectures existantes avec fraîcheur par période et tests de reprise après redémarrage. Aucun secret Garmin nécessaire pour ce jalon technique.

Restent ensuite : autres métriques et modèles groupés V2 (différents du résumé plat, voir `RESEARCH.md`), pagination des activités sans GPS, import historique reprenable, outils MCP/analyses, SDK officiel Go, STDIO/Streamable HTTP, authentification distante, Docker distroless/Coolify et guides d'installation/connexion.

## Limites et validations réelles

Aucun exécutable MCP ni serveur distant à ce stade. Aucun test Garmin authentifié, MCP Inspector ou ChatGPT réel effectué. La clé Garmin et l'environnement de recette ne sont pas configurés ; demander leur configuration privée côté hôte seulement quand la recette devient nécessaire, jamais dans Telegram ou un fichier suivi. Ne pas déclarer COMPLETE avant la validation réelle du MCP. Aucun commit, push ou déploiement effectué ; production soumise à approbation.

