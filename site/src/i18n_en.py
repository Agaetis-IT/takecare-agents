# SPDX-FileCopyrightText: 2026 Agaetis
# SPDX-License-Identifier: Apache-2.0
# English rendering of template.html: ordered (French, English) replacements.
# build.py fails if a French string is no longer found, so a change in
# template.html that is not mirrored here stops the build.
PAIRS = [('aria-label="TakeCare Agents, accueil"', 'aria-label="TakeCare Agents, home"'),
 ('aria-label="Navigation principale"', 'aria-label="Main navigation"'),
 ('data-r="deck">Le deck</a>', 'data-r="deck">The deck</a>'),
 ('data-r="regles">Les règles</a>', 'data-r="regles">The rules</a>'),
 ('data-r="lexique">Lexique</a>', 'data-r="lexique">Lexicon</a>'),
 ('data-r="reference">Référence</a>', 'data-r="reference">Reference</a>'),
 ('data-r="contribuer">Contribuer</a>', 'data-r="contribuer">Contribute</a>'),
 ('<a href="__WHATSNEW__">Nouveautés</a>', '<a href="__WHATSNEW__">What\'s new</a>'),
 ('· opérateur Kubernetes open source<br>Maintenu par Agaetis', '· open source Kubernetes operator<br>Maintained by Agaetis'),
 ('<div>Toujours là, jamais à votre place.<br>', '<div>Always there, never in your place.<br>'),
 ('const nick = r => r.nick.replace(/^(Le |La |Les |L\')/,m=>m.toLowerCase());\nconst bare = r => r.nick.replace(/^(Les |Le |La |L\')/,"");',
  'const nick = r => r.nick.replace(/^The /,"the ");\nconst bare = r => r.nick.replace(/^The /,"");'),
 ('const TY = {agent:["Agent","--c-agent"],guard:["Garde-fou","--c-guard"],outil:["Outil","--c-outil"],rapport:["Rapport","--c-rapport"],consigne:["Consigne","--c-consigne"],lieu:["Lieu","--c-lieu"],ground:["Terrain","--c-ground"],exo:["Exercice","--c-exo"],hum:["Humain","--c-hum"]};\n'
  'const TYP = {agent:"Les agents",guard:"Les garde-fous",outil:"Les outils",rapport:"Les rapports",consigne:"Les consignes",lieu:"Les lieux",ground:"Les terrains",exo:"Les exercices",hum:"Les humains"};',
  'const TY = {agent:["Agent","--c-agent"],guard:["Guardrail","--c-guard"],outil:["Tool","--c-outil"],rapport:["Report","--c-rapport"],consigne:["Instruction","--c-consigne"],lieu:["Place","--c-lieu"],ground:["Ground","--c-ground"],exo:["Exercise","--c-exo"],hum:["Human","--c-hum"]};\n'
  'const TYP = {agent:"The agents",guard:"The guardrails",outil:"The tools",rapport:"The reports",consigne:"The instructions",lieu:"The places",ground:"The grounds",exo:"The exercises",hum:"The humans"};'),
 ('const NEXT = {soon:"Bientôt", later:"Plus tard"};', 'const NEXT = {soon:"Next", later:"Later"};'),
 ('const LV = {Apprentice:"Apprenti", Practitioner:"Compagnon", Expert:"Maître"};', 'const LV = {Apprentice:"Apprentice", Practitioner:"Practitioner", Expert:"Expert"};'),
 ('alt="Carte : ${esc(r.nick)}" loading="lazy">${st(k)}', 'alt="Card: ${esc(r.nick)}" loading="lazy">${st(k)}'),
 (' doc:"TakeCareDoc, avec un enregistrement TakeCareInvestigation par alerte. Sur une alerte Alertmanager, l\'opérateur ouvre l\'enquête et la confie à l\'agent kagent par A2A. Lecture seule ; le '
  'diagnostic sourcé part sur Slack avec son niveau de confiance (haut, moyen ou bas, et pourquoi), sa trace et son coût. Fonctionne de bout en bout, sur la démo comme sur votre cluster.",',
  ' doc:"TakeCareDoc, with one TakeCareInvestigation record per alert. On an Alertmanager alert, the operator opens the investigation and hands it to the kagent agent over A2A. Read-only; the '
  'sourced diagnosis goes to Slack with its confidence level (high, medium or low, and why), its trace and its cost. Works end to end, on the demo as on your cluster.",'),
 (' ranger:"TakeCareRanger : les politiques d\'agentgateway rendues par niveau sur la passerelle par laquelle passent tous les appels (modèles, outils MCP, A2A) : journal, masquage et filtrage, sur les messages comme sur ce que renvoient les outils (audit à l\'Apprenti, appliqués dès le Compagnon), plafonds de jetons et de requêtes (un budget de la passerelle, partagé par les routes sans plafond de modèle et repris sur chaque route qui en a un, et un plafond par modèle), modèles autorisés par rôle, et à l\'Expert les Balises du client. Pas de boucle LLM : un garde-fou déterministe.",',
  ' ranger:"TakeCareRanger: agentgateway policies rendered by level on the gateway every call goes through (models, MCP tools, A2A): journal, masking and filtering, on the messages as on what tools return (audited at Apprentice, applied from Practitioner), token and request caps (a gateway budget, shared by the routes without a model cap and repeated on each route with one, and a cap per model), the models each role may call, and at Expert the customer\'s own Markers. No LLM loop: a deterministic guardrail.",'),
 (' psy:"En 0.12, avant la 1.0, un juge au banc : il note les passes des rôles sur des grilles qu\'une personne peut vérifier, avec un modèle juge, jamais celui qu\'il juge. La ressource TakeCarePsy, qui relira la production, viendra après. Il évalue, il n\'agit pas. Spec 15.",',
  ' psy:"In 0.12, before 1.0, a judge on the bench: it scores the roles\' runs on grids a person can check, with a judge model, never the one it judges. The TakeCarePsy resource, which will read production, comes after. It evaluates, it does not act. Spec 15.",'),
 (' pisteur:"TakeCarePisteur, une seule ressource, nommée main : à l\'Apprenti, 15 vérifications sans modèle et en lecture seule de la plateforme d\'agents (serveurs MCP, agents, droits Kubernetes de leurs ServiceAccounts, passerelle, images, traces), à son rythme et quand un objet que l\'opérateur surveille change. Il lit lui-même les namespaces de TakeCare, et les vôtres par le connecteur kubernetes ; ce qu\'il ne peut pas lire est signalé comme non vu, jamais comme réussi. Ses constats et les Balises qu\'il propose sont dans son statut et une ConfigMap ; il ne change rien. La veille des failles publiées sur la plateforme d\'agents est prévue en 1.0 (ADR 0040), le niveau Compagnon (attaques sur une copie d\'un agent) ensuite. Spec 17.",',
  ' pisteur:"TakeCarePisteur, a single resource, named main: at Apprentice, 15 model-free, read-only checks of the agent platform (MCP servers, agents, their ServiceAccounts\' Kubernetes rights, the gateway, images, traces), on its schedule and when an object the operator watches changes. It reads TakeCare\'s namespaces itself, and yours through the kubernetes connector; what it cannot read is reported as a blind spot, never as a pass. Its findings and the Markers it proposes are in its status and one ConfigMap; it changes nothing. The watch of the flaws published on the agent platform is planned in 1.0 (ADR 0040), the Practitioner level (attacks on a copy of an agent) next. Spec 17.",'),
 (' intendant:"TakeCareIntendant : il relève le terrain par les connecteurs de cluster, recense les agents et les connecteurs en circulation, et propose, dans le statut d\'un TakeCareSurvey, les entrées de la Carte. Il propose chaque entrée ; vos équipes en font une pull request dans leur Git. Livrés : l\'import, la passe agent, le résumé des propositions et l\'inventaire ; le niveau Maître est prévu. Spec 10.",',
  ' intendant:"TakeCareIntendant: it surveys the ground through the cluster connectors, lists the agents and connectors in circulation, and proposes, in a TakeCareSurvey\'s status, the entries of the Map. It proposes each entry; your teams turn it into a pull request in their Git. Delivered: the import, the agent pass, the digest of the proposals and the inventory; the Expert level is planned. Spec 10.",'),
 (' kine:"TakeCareKine, enregistrements TakeCareReview : après chaque incident, ou à son rythme, il relit les enquêtes du Doc par le connecteur history, avec vos post-mortems et vos tickets, et rend le problème, ses récurrences et les actions correctives, chacune avec son état ; au Compagnon, un brouillon de post-mortem en plus. La revue part par le connecteur de publication, Slack par exemple. Lecture seule ; le niveau Maître est prévu. Spec 11.",',
  ' kine:"TakeCareKine, TakeCareReview records: after each incident, or on its schedule, it reads the Doc\'s investigations through the history connector, with your post-mortems and tickets, and returns the problem, its recurrences and the corrective actions, each with its state; at Practitioner, a post-mortem draft too. The review goes out through the report connector, Slack for instance. Read-only; the Expert level is planned. Spec 11.",'),
 (' mecano:"TakeCareMecano, enregistrements TakeCareMaintenance : chaque semaine ou à la demande, un relevé sans modèle lit ce qui tourne (images, charts, API retirées, certificats, synchronisation GitOps) et ce que déclare le Git, puis l\'agent en tire ses constats. Au Compagnon, un plan, ouvert en pull requests brouillons par le serveur propose, sur les seuls dépôts listés : une règle de la passerelle en vérifie chaque argument. Le plan ne dit « testé sur une copie » que si la copie de vos équipes, une préproduction qu\'il ne fait que lire, fait déjà tourner la version visée. La maintenance part par le connecteur de publication quand ses constats changent ou qu\'elle ouvre une pull request. Aucune écriture dans un cluster ; le niveau Maître est prévu. Spec 12.",',
  ' mecano:"TakeCareMecano, TakeCareMaintenance records: weekly or on demand, a collector with no model reads what runs (images, charts, removed APIs, certificates, GitOps sync) and what Git declares, then the agent draws its findings from them. At Practitioner, a plan, opened as draft pull requests through the propose server, on only the listed repositories: a gateway rule checks every argument. The plan says “tested on a copy” only when your teams\' copy, a staging cluster it only reads, already runs the target version. The maintenance goes out through the report connector when its findings change or when it opens a pull request. No write to any cluster; the Expert level is planned. Spec 12.",'),
 (' coach:"Prévu en 0.10, d\'abord à l\'Apprenti et sur Kubernetes (spec 19) : TakeCareCoach, enregistrements TakeCarePeakReview : rejoue vos derniers pics, prépare capacité et quotas.",',
  ' coach:"Planned for 0.10, at Apprentice and on Kubernetes first (spec 19): TakeCareCoach, TakeCarePeakReview records: replays your last peaks, prepares capacity and quotas.",'),
 (' nutri:"Prévu en 0.11, d\'abord à l\'Apprenti et sur Kubernetes (spec 20) : TakeCareNutri, enregistrements TakeCareCostReview : le gaspillage du cluster chiffré par OpenCost, et le coût des agents de TakeCare mesuré par la passerelle.",',
  ' nutri:"Planned for 0.11, at Apprentice and on Kubernetes first (spec 20): TakeCareNutri, TakeCareCostReview records: the cluster\'s waste priced by OpenCost, and the cost of TakeCare\'s own agents measured by the gateway.",'),
 (' guide:"TakeCareGuide, enregistrements TakeCareConversation : répond depuis vos runbooks, pas à pas, par la Corde, en lecture seule ; son banc : make demo-bench-guide. En 0.8.0, le Guide est passé au banc ; son homologation vient avec la 1.0 (spec 15 §4.4). Son banc vérifie, avec des contrôles déterministes sur le terrain de la démo, les faits et les sources de ses réponses, ses refus hors de son terrain, l\'ordre des étapes d\'un runbook et qu\'il ne prétend jamais avoir agi. Aucun juge ne note encore ses réponses. Spec 16.",',
  ' guide:"TakeCareGuide, TakeCareConversation records: answers from your runbooks, step by step, through the Rope, read-only; its bench: make demo-bench-guide. In 0.8.0 the Guide is benched; its homologation comes with 1.0 (spec 15 §4.4). Its bench checks, with deterministic matchers on the demo ground, the facts and sources of its answers, its refusals outside its ground, the order of a runbook\'s steps and that it never claims to have acted. No judge scores its answers yet. Spec 16.",'),
 (' campdebase:"TakeCarePlatform, le cœur : modèles, passerelle, moteur et télémétrie, une seule instance par cluster, rendue par le chart. Un cluster d\'administration supervise plusieurs clusters de charge, chacun avec son paquet takecare-cluster et son front mTLS (ADR 0016). Ce qui équipe les agents (Sacs, Carte, compétences, consignes) vit dans le Git du client ; une liste approuvée en fixe chaque version, et l\'opérateur n\'équipe un agent que de ce qui y est épinglé (ADR 0019). Aucun registre d\'agents n\'est installé. La liste des versions validées (ADR 0019) est prévue.",',
  ' campdebase:"TakeCarePlatform, the core: models, gateway, engine and telemetry, a single instance per cluster, rendered by the chart. An administration cluster supervises several workload clusters, each with its takecare-cluster package and its mTLS front (ADR 0016). What equips the agents (Bags, Map, skills, prompts) lives in the customer\'s Git; an approved list fixes each version, and the operator equips an agent only with what is pinned there (ADR 0019). No agent registry is installed. The list of validated versions (ADR 0019) is planned.",'),
 (' terrain:"Le décor de rejeu. Le mode démo en fournit un premier : un cluster k3d, le décor billing-api, trois incidents scénarisés (proxy-timeout, bad-config-rollout, missing-secret-key) et, pour le Mécano, un dépôt en retard sur ses versions. La commande takecare training l\'installe sur votre poste, sans le dépôt, depuis les images et les charts signés de sa version. Rejouer votre propre historique demandera le connecteur d\'historique.",',
  ' terrain:"The replay scenery. Demo mode provides a first one: a k3d cluster, the billing-api scenery, three scripted incidents (proxy-timeout, bad-config-rollout, missing-secret-key) and, for the Mécano, a repository behind on its versions. The takecare training command installs it on your machine, without the repository, from the signed images and charts of its version. Replaying your own history will need the history connector.",'),
 (' sac:"La spec du rôle : son niveau, son périmètre, ses connecteurs par type, où partent ses résultats, son modèle, et un surnom si vous voulez, affiché dans ses messages. Pour le Doc, c\'est la ressource TakeCareDoc.",',
  ' sac:"The role\'s spec: its level, its scope, its connectors by type, where its results go, its model, and a nickname if you like, shown in its messages. For the Doc, that is the TakeCareDoc resource.",'),
 (' dossard:"Aujourd\'hui, l\'identité d\'un agent à la passerelle, c\'est sa route : chaque rôle joint chaque connecteur par une route à lui, dont la politique n\'autorise que ses outils. Depuis la 0.7, les appelants de la Corde présentent le leur : un jeton OIDC de votre fournisseur d\'identité, vérifié à chaque appel (ADR 0026). Pour les agents de TakeCare, il arrive avec la 0.9 (ADR 0030) : déclaré à l\'entrée de l\'agent, vérifié par la passerelle à chaque appel et attesté par l\'Intendant.",',
  ' dossard:"Today, an agent\'s identity at the gateway is its route: each role reaches each connector through a route of its own, whose policy allows only its tools. Since 0.7, the Rope\'s callers present theirs: an OIDC token from your identity provider, checked at every call (ADR 0026). For TakeCare\'s own agents, it comes with 0.9 (ADR 0030): declared when the agent enters, checked by the gateway at every call and attested by the Intendant.",'),
 (' balises:"Les politiques d\'agentgateway : chaque outil autorisé un par un selon le niveau, la clé du fournisseur de modèle jamais exposée, le coût de chaque appel mesuré. Les mêmes pour tous les agents. Le Ranger les rend par niveau.",',
  ' balises:"agentgateway policies: each tool allowed one by one according to the level, the model provider\'s key never exposed, the cost of every call measured. The same for every agent. The Ranger renders them by level.",'),
 (' journal:"Une trace OpenTelemetry par enquête, revue ou maintenance, selon les conventions GenAI, exportée en OTLP (Jaeger dans la démo) ; le verdict d\'une personne (TakeCareVerdict) s\'y rattache. En production, le contenu des messages n\'est pas capturé par défaut.",',
  ' journal:"One OpenTelemetry trace per investigation, review or maintenance, following the GenAI conventions, exported over OTLP (Jaeger in the demo); a person\'s verdict (TakeCareVerdict) links to it. In production, message content is not captured by default.",'),
 (' carte:"La cartographie de l\'infra que partagent les agents : ce qui tourne, qui en répond, ce qui en dépend. Des fichiers YAML dans le Git du client, servis par un serveur MCP à cinq outils en lecture (entrée, voisins, rayon d\'impact, chemin, la Carte à une date) ; le Doc la lit pour couvrir son périmètre et l\'opérateur y résout l\'entité d\'une alerte. Tenue par l\'Intendant.",',
  ' carte:"The infra mapping the agents share: what runs, who answers for it, what depends on it. YAML files in the customer\'s Git, served by an MCP server with five read tools (entry, neighbours, blast radius, path, the Map at a date); the Doc reads it to cover its scope and the operator resolves an alert\'s entity in it. Kept by the Intendant.",'),
 (' trousse:"Les actions qu\'un agent peut faire seul au niveau Expert, autorisées une par une.",',
  ' trousse:"The actions an agent may take on its own at the Expert level, allowed one by one.",'),
 (' ration:"L\'enveloppe de coût validée, que le Nutri ne dépasse jamais.",', ' ration:"The validated cost envelope, which the Nutri never exceeds.",'),
 (' programme:"Le plan de capacité d\'un temps fort : seuils, marges et corrections prêtes.",', ' programme:"The capacity plan for a big moment: thresholds, headroom and fixes ready to go.",'),
 (' topo:"Vos runbooks et votre doc, branchés comme connecteur de type knowledge.",', ' topo:"Your runbooks and docs, plugged in as a knowledge-type connector.",'),
 (' reeduc:"Les actions correctives de chaque TakeCareReview, chacune avec son état (Proposed, Open, Done ou Unknown) et un identifiant qu\'elle garde d\'une revue à l\'autre. Les mener jusqu\'au bout est pour le Maître, prévu.",',
  ' reeduc:"The corrective actions of each TakeCareReview, each with its state (Proposed, Open, Done or Unknown) and an id it keeps from one review to the next. Carrying them through is for the Expert, planned.",'),
 (' planning:"L\'inventaire de chaque TakeCareMaintenance : versions en service et déclarées dans Git, fins de support, API retirées, certificats, et des constats dont l\'identifiant reste le même d\'une maintenance à l\'autre. Au Compagnon, le plan et ses pull requests.",',
  ' planning:"Each TakeCareMaintenance\'s inventory: versions running and declared in Git, end of support, removed APIs, certificates, and findings whose id stays the same from one maintenance to the next. At Practitioner, the plan and its pull requests.",'),
 (' archives:"Prévues : la mémoire des passages (pics, incidents, maintenances), écrite par l\'Intendant sans modèle, avec les réglages du moment ; seul le Kiné la lira. Aujourd\'hui, le Kiné relit les enquêtes du Doc et les maintenances du Mécano par le connecteur history. Pas encore codé.",',
  ' archives:"Planned: the memory of passages (peaks, incidents, maintenances), written by the Intendant without a model, with the settings of the moment; only the Kiné will read it. Today, the Kiné reads the Doc\'s investigations and the Mécano\'s maintenances through the history connector. Not coded yet.",'),
 (' reserve:"Prévue : ce que les garde-fous apprennent sur vos agents (constats du Pisteur, dérives relevées par le Psy, refus et dépassements du Ranger), rangé sous scellés par l\'Intendant ; seuls le Ranger, le Psy et le Pisteur l\'ouvriront. Aujourd\'hui, les constats du Pisteur et les Balises qu\'il propose sont dans son statut et une ConfigMap. Pas encore codé.",',
  ' reserve:"Planned: what the guardrails learn about your agents (the Pisteur\'s findings, the drifts the Psy notes, the Ranger\'s refusals and overruns), filed under seal by the Intendant; only the Ranger, the Psy and the Pisteur will open it. Today, the Pisteur\'s findings and the Markers it proposes are in its status and a ConfigMap. Not coded yet.",'),
 (' dynamite:"Les vérifications du Pisteur. À l\'Apprenti, livrés en 0.8 : 15 contrôles sans modèle et en lecture seule de la plateforme d\'agents (TakeCarePisteur). Les attaques menées par un modèle sur une copie d\'un agent (Compagnon), puis rejouées à chaque changement (Maître), sont prévues. Spec 17.",',
  ' dynamite:"The Pisteur\'s checks. At Apprentice, shipped in 0.8: 15 model-free, read-only checks of the agent platform (TakeCarePisteur). Attacks led by a model on a copy of an agent (Practitioner), then replayed at every change (Expert), are planned. Spec 17.",'),
 (' barometre:"Prévu en 1.0 (ADR 0040) : un connecteur advisories, servi par un add-on de TakeCare que l\'opérateur lit lui-même, sans modèle. Chaque faille publiée sur la plateforme d\'agents (les serveurs MCP de la liste validée et ce que livre TakeCare) devient un constat du Pisteur, avec sa version corrigée pour l\'Intendant ; le Ranger compte celles de sa passerelle. Pas encore codé. Spec 17.",',
  ' barometre:"Planned in 1.0 (ADR 0040): an advisories connector, served by a TakeCare add-on that the operator reads itself, with no model. Each flaw published on the agent platform (the validated list\'s MCP servers and what TakeCare ships) becomes a finding of the Pisteur, with its fixed version for the Intendant; the Ranger counts those of its gateway. Not coded yet. Spec 17.",'),
 (' bootcamp:"Un exercice, pas une ressource : du décor et des scénarios de panne, comme le mode démo, avec le Doc, le Kiné et le Mécano.",',
  ' bootcamp:"An exercise, not a resource: scenery and failure scenarios, like demo mode, with the Doc, the Kiné and the Mécano.",'),
 (' stresstest:"Un exercice, pas une ressource : montée en charge sur une copie, avec le Coach et le Nutri.",',
  ' stresstest:"An exercise, not a resource: load ramp-up on a copy, with the Coach and the Nutri.",'),
 (' relais:"Un exercice, pas une ressource : transmission du savoir avec le Guide et le Mécano."', ' relais:"An exercise, not a resource: knowledge transfer with the Guide and the Mécano."'),
 (' ["Apprenti, Compagnon, Maître","Les niveaux","spec.level: Apprentice | Practitioner | Expert. Le niveau décide des outils autorisés. Le changer, c\'est modifier la ressource : une PR relue et '
  'validée par vos équipes, un changement tracé."]',
  ' ["Apprentice, Practitioner, Expert","The levels","spec.level: Apprentice | Practitioner | Expert. The level decides which tools are allowed. Changing it means changing the resource: a PR '
  'reviewed and approved by your teams, a traced change."]'),
 (' ["Une enquête","Hors deck","TakeCareInvestigation : un enregistrement par alerte, avec sa phase, son niveau de confiance, son usage et son traceID."],',
  ' ["An investigation","Off deck","TakeCareInvestigation: one record per alert, with its phase, its confidence level, its usage and its traceID."],'),
 (' ["Les outils","Hors deck","TakeCareConnector : des serveurs MCP derrière la passerelle (kubernetes, prometheus, la Carte, runbooks, Slack…)."],',
  ' ["The tools","Off deck","TakeCareConnector: MCP servers behind the gateway (kubernetes, prometheus, the Map, runbooks, Slack…)."],'),
 (' ["Le staff","Hors deck","kubectl get takecare -A : tous les rôles, avec leur niveau et leur état."]',
  ' ["The staff","Off deck","kubectl get takecare -A: every role, with its level and its state."]'),
 ('href="#deck">Ouvrir le deck</a><a class="btn${big?"":" sm"}" href="#demarrer">Lancer la démo</a>', 'href="#deck">Open the deck</a><a class="btn${big?"":" sm"}" href="#demarrer">Run the demo</a>'),
 ('<div class="h1txt"><p class="eyebrow">Opérateur Kubernetes · open source</p><h1>Des agents SRE <em>à l\'épreuve du terrain.</em></h1></div>',
  '<div class="h1txt"><p class="eyebrow">Kubernetes operator · open source</p><h1>SRE agents, <em>proven in the field.</em></h1></div>'),
 ('aria-label="Vidéo TakeCare Agents, 1 minute, sans voix, avec musique"', 'aria-label="TakeCare Agents video, 1 minute, no voice-over, with music (French captions)"'),
 ('aria-label="Le dépôt GitHub"><span class="vd">$</span> git clone github.com/Agaetis-IT/takecare-agents<svg class="vai" viewBox="0 0 16 16" aria-hidden="true"><path d="M5 11 11 5M6 5h5v5" '
  'fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/></svg></a><div class="acts"><a class="btn pri" href="#deck">Ouvrir le deck</a><a class="btn '
  'vb" href="#demarrer">Lancer la démo</a></div>',
  'aria-label="The GitHub repository"><span class="vd">$</span> git clone github.com/Agaetis-IT/takecare-agents<svg class="vai" viewBox="0 0 16 16" aria-hidden="true"><path d="M5 11 11 5M6 5h5v5" '
  'fill="none" stroke="currentColor" stroke-width="1.6" stroke-linecap="round" stroke-linejoin="round"/></svg></a><div class="acts"><a class="btn pri" href="#deck">Open the deck</a><a class="btn vb" '
  'href="#demarrer">Run the demo</a></div>'),
 ('↺ Revoir la vidéo', '↺ Watch again'),
 ('<button class="btn sm skip" id="skip" type="button">Passer la vidéo ›</button><span class="uend"><a class="btn pri sm" href="#deck">Ouvrir le deck</a><a class="btn sm" href="#demarrer">Lancer la '
  'démo</a></span>',
  '<button class="btn sm skip" id="skip" type="button">Skip the video ›</button><span class="uend"><a class="btn pri sm" href="#deck">Open the deck</a><a class="btn sm" href="#demarrer">Run the '
  'demo</a></span>'),
 ('function regles(){ const h = oldHome(); return pick(h,"Les règles · la progression") + pick(h,"Les règles · l\'encadrement"); }',
  'function regles(){ const h = oldHome(); return pick(h,"The rules · progression") + pick(h,"The rules · governance"); }'),
 ('alt="Carte : ${esc(byK[k].nick)}"></a>`}).join("");', 'alt="Card: ${esc(byK[k].nick)}"></a>`}).join("");'),
 ('      <p class="eyebrow">Opérateur Kubernetes · open source</p>\n'
  "      <h1>Des agents SRE <em>en période d'essai.</em></h1>\n"
  '      <p class="lead">TakeCare Agents fait tourner un staff d\'exploitation en agents IA dans votre cluster : dix rôles, chacun son métier. Chaque agent commence Apprenti, en lecture seule, et '
  'gagne son autonomie palier par palier. Et tous vos agents passent par les mêmes règles, ceux des éditeurs compris.</p>\n'
  '      <div class="acts"><a class="btn pri" href="${REPO}" target="_blank" rel="noopener">Voir le dépôt GitHub ↗</a><a class="btn" href="#deck">Ouvrir le deck</a></div>',
  '      <p class="eyebrow">Kubernetes operator · open source</p>\n'
  '      <h1>SRE agents <em>on probation.</em></h1>\n'
  '      <p class="lead">TakeCare Agents runs an operations staff of AI agents in your cluster: ten roles, each with its own job. Every agent starts as an Apprentice, read-only, and earns its '
  "autonomy level by level. And all your agents go through the same rules, your vendors' included.</p>\n"
  '      <div class="acts"><a class="btn pri" href="${REPO}" target="_blank" rel="noopener">See the GitHub repository ↗</a><a class="btn" href="#deck">Open the deck</a></div>'),
 ('<span class="badge"><span>version</span><b class="m">v0.8.0 · le Doc, le Ranger, l\'Intendant, le Kiné, le Mécano, le Guide et le Pisteur</b></span>',
  '<span class="badge"><span>version</span><b class="m">v0.8.0 · the Doc, the Ranger, the Intendant, the Kiné, the Mécano, the Guide and the Pisteur</b></span>'),
 ('<span class="badge"><span>moteur</span>', '<span class="badge"><span>engine</span>'),
 ('<span class="badge"><span>passerelle</span>', '<span class="badge"><span>gateway</span>'),
 ('<span class="badge"><span>licence</span>', '<span class="badge"><span>license</span>'),
 ('<span class="c"># k3d, TakeCare, le décor, le Doc</span>', '<span class="c"># k3d, TakeCare, the scenery, the Doc</span>'),
 ('<span class="c"># la panne ; l\'alerte ~2 min 30 après</span>', '<span class="c"># the failure; the alert ~2 min 30 later</span>'),
 ('<span class="c"># le diagnostic du Doc, noté, et votre verdict</span>', '<span class="c"># the Doc\'s diagnosis, scored, and your verdict</span>'),
 ('>Copier le brew install</button>', '>Copy the brew install</button>'),
 ('<div class="sec-head"><p class="eyebrow">Le staff</p><h2>Dix rôles. Trois piliers. Un deck.</h2><p class="lead">Sept agents IA et trois garde-fous, chacun avec son nom métier, son surnom et son matériel. Le Doc, le Ranger, l\'Intendant, le Kiné, le Mécano, le Guide et le Pisteur fonctionnent déjà ; les trois autres rôles ne sont pas encore codés.</p></div>',
  '<div class="sec-head"><p class="eyebrow">The staff</p><h2>Ten roles. Three pillars. One deck.</h2><p class="lead">Seven AI agents and three guardrails, each with its job title, its nickname and its equipment. The Doc, the Ranger, the Intendant, the Kiné, the Mécano, the Guide and the Pisteur already work; the three other roles are not coded yet.</p></div>'),
 ('<p class="eyebrow">Les règles · la progression</p><h2>Au départ, personne n\'a les clés du camion.</h2><p class="lead">Mis à l\'épreuve, pas à pas : un agent gagne son autonomie comme un nouveau '
  "dans l'équipe, en faisant ses preuves action par action.</p>",
  '<p class="eyebrow">The rules · progression</p><h2>Nobody gets the keys on day one.</h2><p class="lead">Put to the test, step by step: an agent earns its autonomy like a newcomer to the team, by '
  'proving itself action by action.</p>'),
 ('<span class="n">niveau 1</span><h3>Apprenti</h3>', '<span class="n">level 1</span><h3>Apprentice</h3>'),
 ('<ul><li>lecture seule</li><li>à blanc ; votre historique, plus tard</li><li>diagnostics vers un canal de relecture</li></ul><span class="how">→ chaque agent arrive comme ça au <a href="#carte-campdebase">Camp de base</a></span>',
  '<ul><li>read-only</li><li>dry run; your history, later</li><li>diagnoses to a review channel</li></ul><span class="how">→ every agent arrives like this at <a href="#carte-campdebase">Base camp</a></span>'),
 ('<span class="n">niveau 2</span><h3>Compagnon</h3>', '<span class="n">level 2</span><h3>Practitioner</h3>'),
 ('<ul><li>travaille au quotidien</li><li>propose ; vos équipes valident et lancent</li><li>diagnostics vers l\'astreinte</li></ul><span class="how">→ devient Compagnon par une PR relue sur <code>spec.level</code></span>',
  '<ul><li>works day to day</li><li>proposes; your teams approve and launch</li><li>diagnoses to the on-call</li></ul><span class="how">→ becomes Practitioner through a reviewed PR on <code>spec.level</code></span>'),
 ('<span class="n">niveau 3</span><h3>Maître</h3>', '<span class="n">level 3</span><h3>Expert</h3>'),
 ('<ul><li>agit seul, action par action</li><li>rend compte après coup</li><li>jamais hors du cadre validé</li></ul><span class="how">→ devient Maître, geste par geste, par une PR relue sur <code>spec.level</code></span>',
  '<ul><li>acts alone, action by action</li><li>reports afterwards</li><li>never outside the validated frame</li></ul><span class="how">→ becomes Expert, one action at a time, through a reviewed PR on <code>spec.level</code></span>'),
 ('<p class="note"><b>Sous le capot :</b> le niveau est déclaré dans la ressource du rôle, champ <code>spec.level</code> (<code>Apprentice</code>, <code>Practitioner</code> ou <code>Expert</code>). '
  "L'opérateur en déduit les outils autorisés, et la passerelle les applique outil par outil. Changer de niveau, c'est modifier la ressource : une PR relue et validée par vos équipes, un changement "
  'tracé.</p>',
  '<p class="note"><b>Under the hood:</b> the level is declared in the role\'s resource, field <code>spec.level</code> (<code>Apprentice</code>, <code>Practitioner</code> or <code>Expert</code>). '
  'The operator derives the allowed tools from it, and the gateway enforces them tool by tool. Changing level means changing the resource: a PR reviewed and approved by your teams, a traced '
  'change.</p>'),
 ('<p class="eyebrow">Les règles · l\'encadrement</p><h2>Les mêmes règles pour tous les agents.</h2><p class="lead">Le pilier Encadrer : un agent et trois garde-fous. Les garde-fous n\'agissent '
  "jamais sur votre infra : le Ranger fixe ce que chaque agent a le droit d'appeler, le Psy vérifie après coup ce qu'il a fait, le Pisteur cherche les failles de votre plateforme d'agents avant qu'un attaquant ne les trouve. Le but : les appliquer aussi aux agents de vos éditeurs, en faisant "
  'passer leurs appels par la même passerelle (à venir).</p><p><a class="btn" href="#lexique">Le lexique complet ›</a></p>',
  '<p class="eyebrow">The rules · governance</p><h2>The same rules for every agent.</h2><p class="lead">The Govern pillar: one agent and three guardrails. The guardrails never act on your infra: the '
  "Ranger sets what each agent may call, the Psy checks afterwards what it did, the Pisteur looks for the flaws of your agent platform before an attacker finds them. The goal: apply them to your vendors' agents too, by routing their calls through the same gateway (coming).</p><p><a "
  'class="btn" href="#lexique">The full lexicon ›</a></p>'),
 ("<span><b>Et l'Intendant ?</b> Il est dans le pilier Encadrer, mais c'est un agent comme les autres : il tient la Carte, recense les agents et les connecteurs en circulation, et propose chaque entrée à vos équipes. Il passe donc lui aussi par le Ranger et le Psy.</span>",
  '<span><b>What about the Intendant?</b> It belongs to the Govern pillar, but it is an agent like the others: it keeps the Map, lists the agents and connectors in circulation, and proposes each entry to your teams. So it goes through the Ranger and the Psy too.</span>'),
 ('<div class="sec-head"><p class="eyebrow">La pile</p><h2>Des briques reconnues, assemblées.</h2><p class="lead">Pas de réinvention : TakeCare orchestre des projets open source et y ajoute les '
  'rôles, les paliers et le cadre.</p></div>',
  '<div class="sec-head"><p class="eyebrow">The stack</p><h2>Proven building blocks, put together.</h2><p class="lead">No reinventing: TakeCare orchestrates open source projects and adds the roles, '
  'the levels and the frame.</p></div>'),
 ('${[["kagent","kagent","moteur des agents"],["agentgateway","agentgateway","passerelle"],["kubernetes","Kubernetes","opérateur Go"],[null,"MCP","connecteurs"],[null,"OpenTelemetry","traces"],[null,"Grafana","tableaux de bord"],["git","Git","matériel validé"],["langfuse","Langfuse","à l\'étude"]]',
  '${[["kagent","kagent","agent engine"],["agentgateway","agentgateway","gateway"],["kubernetes","Kubernetes","Go operator"],[null,"MCP","connectors"],[null,"OpenTelemetry","traces"],[null,"Grafana","dashboards"],["git","Git","validated equipment"],["langfuse","Langfuse","under study"]]'),
 ('href="#architecture">Voir l\'architecture ›</a>', 'href="#architecture">See the architecture ›</a>'),
 ('<div class="sec-head" id="feuille-de-route"><p class="eyebrow">Feuille de route</p><h2>Où on en est.</h2></div>', '<div class="sec-head" id="feuille-de-route"><p class="eyebrow">Roadmap</p><h2>Where we stand.</h2></div>'),
 ("<div><span>fait · v0.1.0</span><b>Le Doc</b><p>Diagnostic d'incident de bout en bout : alerte, enquête en lecture seule, diagnostic sourcé sur Slack, trace et coût ; images et charts publiés.</p></div>",
  '<div><span>done · v0.1.0</span><b>The Doc</b><p>Incident diagnosis end to end: alert, read-only investigation, sourced diagnosis on Slack, trace and cost; images and charts published.</p></div>'),
 ("<div><span>fait · v0.2.0</span><b>Le Ranger, la Carte, plusieurs clusters</b><p>Le Ranger : les mêmes règles pour tous les agents à la passerelle, journal, masquage, filtrage, plafonds, modèles autorisés. La Carte, lue par le Doc. Un cluster d'administration qui supervise plusieurs clusters de charge. Une route de modèle par rôle.</p></div>",
  '<div><span>done · v0.2.0</span><b>The Ranger, the Map, several clusters</b><p>The Ranger: the same rules for every agent at the gateway, journal, masking, filtering, caps, allowed models. The Map, read by the Doc. An administration cluster supervising several workload clusters. One model route per role.</p></div>'),
 ('<div><span>fait · v0.3.0</span><b>L\'Intendant</b><p>La Carte tenue : l\'inventaire du cluster, la découverte par les connecteurs et une passe agent, des propositions que vos équipes relisent, et leur résumé posté quand elles changent.</p></div><div><span>fait · v0.4.0</span><b>Les corrections</b><p>Les règles du Ranger appliquées aussi à ce que renvoient les outils, des droits de l\'opérateur resserrés, des relevés de l\'Intendant qui ne se perdent plus, une publication jamais postée deux fois ; kagent 0.10.6 et agentgateway 1.7.0.</p></div><div><span>fait · v0.5.0</span><b>Le Talkie et le Kiné</b><p>La console takecare pour vos équipes : l\'état du staff, la Carte relue et validée sur une branche de leur Git, le questionnaire d\'installation. Le Kiné au Compagnon : après chaque incident, les récurrences et les actions correctives, avec un brouillon de post-mortem. Et un premier pas vers un terrain sans Kubernetes : un connecteur pour Azure, dans l\'API.</p></div><div><span>fait · v0.6.0</span><b>Le Mécano et vos gestes</b><p>Le Mécano au Compagnon : l\'état du parc, ses constats et un plan ouvert en pull requests brouillons sur vos dépôts. Depuis la console, vos équipes notent chaque résultat, mettent un rôle en pause et s\'entraînent sur leur poste ; des tableaux de bord Grafana suivent le staff. Le Doc dit son niveau de confiance, chaque rôle peut porter un surnom, et les releases sont signées.</p></div><div><span>fait · v0.7.0</span><b>Le Guide et la Corde</b><p>Les assistants de vos équipes posent leurs questions au Guide par la Corde, avec leur Dossard ; son banc ; l\'autocomplétion de la console.</p></div><div><span>fait · v0.8.0</span><b>Le Pisteur, et le Guide dans la console</b><p>Le Pisteur passe votre plateforme d\'agents au crible, sans modèle : 15 contrôles, rien de modifié. Vos équipes conversent avec le Guide dans leur terminal, par la Corde. Les charts publiés épinglent leurs images par digest.</p></div><div class="now"><span>maintenant · v0.9.0</span><b>La liste du matériel et le Dossard</b><p>Seul ce que votre Git épingle équipe un agent : ses serveurs MCP et ses instructions, et l\'Intendant en propose les entrées. Chaque agent de TakeCare porte son Dossard, vérifié par la passerelle à chaque appel.</p></div><div><span>ensuite · v0.10.0</span><b>Le Coach</b><p>Le Coach à l\'Apprenti, sur Kubernetes d\'abord : sur vos derniers pics, il repère ce qui a cédé ou aurait cédé, sans rien toucher.</p></div><div><span>puis · v0.11.0</span><b>Le Nutri</b><p>Le Nutri à l\'Apprenti, sur Kubernetes d\'abord : le gaspillage du cluster chiffré, et le coût des agents de TakeCare mesuré par la passerelle, sans rien toucher.</p></div><div><span>puis · v0.12.0</span><b>Le Psy</b><p>Le juge au banc : il note les passes des rôles sur des grilles qu\'une personne peut vérifier, avec un autre modèle que celui qu\'il juge.</p></div><div><span>puis · v0.13.0</span><b>Les rejeux</b><p>Le Psy rejoue les incidents des scénarios et distingue l\'erreur d\'un agent du manque de données ; le Guide rejoue les questions déjà posées par vos équipes.</p></div><div><span>puis · v0.14.0</span><b>Les Archives et la Réserve</b><p>Les deux mémoires de l\'Intendant : les passages de vos rôles, que lit le Kiné, et ce que les garde-fous ont appris sur vos agents ; une Carte qui tient à l\'échelle de centaines d\'applications.</p></div><div><span>puis · v0.15.0</span><b>Vos outils</b><p>GitHub, GitLab, Confluence et Jira branchés en lecture, tout autre serveur MCP déclaré pas à pas ; une installation qui choisit les familles de rôles, le modèle de chaque agent et les outils de vos équipes.</p></div><div><span>puis · v0.16.0</span><b>La console</b><p>Le camp dans votre terminal, l\'explication des codes de TakeCare, et un site relu de bout en bout.</p></div><div><span>puis · v1.0</span><b>La 1.0 : des rôles homologués</b><p>Les rôles livrés, Coach et Nutri compris, notés au banc par le Psy, sur des grilles et des terrains d\'essai.</p></div>',
  '<div><span>done · v0.3.0</span><b>The Intendant</b><p>The Map kept: the cluster\'s inventory, discovery through the connectors and an agent pass, proposals your teams review, and their digest posted when they change.</p></div><div><span>done · v0.4.0</span><b>The corrections</b><p>The Ranger\'s rules applied to what tools return too, the operator\'s rights tightened, Intendant surveys that are no longer lost, a publication never posted twice; kagent 0.10.6 and agentgateway 1.7.0.</p></div><div><span>done · v0.5.0</span><b>The Talkie and the Kiné</b><p>The takecare console for your teams: the staff\'s state, the Map reviewed and validated on a branch of their Git, the install questionnaire. The Kiné at Practitioner: after each incident, the recurrences and the corrective actions, with a post-mortem draft. And a first step towards a ground without Kubernetes: a connector for Azure, in the API.</p></div><div><span>done · v0.6.0</span><b>The Mécano and your actions</b><p>The Mécano at Practitioner: the state of the fleet, its findings and a plan opened as draft pull requests on your repositories. From the console, your teams give their verdict on each result, pause a role and train on their own machine; Grafana dashboards follow the staff. The Doc states its confidence level, each role can carry a nickname, and the releases are signed.</p></div><div><span>done · v0.7.0</span><b>The Guide and the Rope</b><p>Your teams\' assistants ask the Guide their questions through the Rope, with their Bib; its bench; shell completion for the console.</p></div><div><span>done · v0.8.0</span><b>The Pisteur, and the Guide in the console</b><p>The Pisteur puts your agent platform through its paces, without a model: 15 checks, nothing changed. Your teams talk with the Guide in their terminal, through the Rope. The released charts pin their images by digest.</p></div><div class="now"><span>now · v0.9.0</span><b>The equipment list and the Bib</b><p>Only what your Git pins equips an agent: its MCP servers and its instructions, and the Intendant proposes the entries. Each TakeCare agent carries its Bib, checked by the gateway at every call.</p></div><div><span>next · v0.10.0</span><b>The Coach</b><p>The Coach at Apprentice, on Kubernetes first: over your last peaks, it spots what gave way or would have, without touching anything.</p></div><div><span>then · v0.11.0</span><b>The Nutri</b><p>The Nutri at Apprentice, on Kubernetes first: the cluster\'s waste priced, and the cost of TakeCare\'s own agents measured by the gateway, without touching anything.</p></div><div><span>then · v0.12.0</span><b>The Psy</b><p>The judge on the bench: it scores the roles\' runs on grids a person can check, with a different model from the one it judges.</p></div><div><span>then · v0.13.0</span><b>The replays</b><p>The Psy replays the scenarios\' incidents and tells an agent\'s mistake apart from missing data; the Guide replays questions your teams already asked.</p></div><div><span>then · v0.14.0</span><b>The Archives and the Vault</b><p>The Intendant\'s two memories: your roles\' passages, read by the Kiné, and what the guardrails learned about your agents; a Map that holds at the scale of hundreds of applications.</p></div><div><span>then · v0.15.0</span><b>Your tools</b><p>GitHub, GitLab, Confluence and Jira connected read-only, any other MCP server declared step by step; an install that picks the role families, each agent\'s model and your teams\' tools.</p></div><div><span>then · v0.16.0</span><b>The console</b><p>The camp in your terminal, TakeCare\'s codes explained, and a site read again end to end.</p></div><div><span>then · v1.0</span><b>1.0: homologated roles</b><p>The delivered roles, the Coach and the Nutri included, scored on the bench by the Psy, on grids and test grounds.</p></div>'),
 ('<div><span>plus tard</span><b>Le Mécano Maître, et ce qui n\'est pas dans la 1.0</b><p>Le Bip, le Psy qui relit la production. Ordre de la feuille de route actuelle ; il peut bouger.</p></div>',
  '<div><span>later</span><b>The Mécano\'s Expert level, and what is not in 1.0</b><p>The Pager, the Psy reading production. The current roadmap order; it may change.</p></div>'),
 ('<div><p class="eyebrow">Maintenu par Agaetis</p><p style="margin-top:.6rem">Notre métier, c\'est de faire tourner la production de nos clients. TakeCare, c\'est l\'outil qu\'on voulait avoir pour '
  'mieux le faire. On le construit en open source, et on accompagne ceux qui veulent le déployer.</p></div>\n'
  '    <a class="btn" href="${VITRINE}" target="_blank" rel="noopener">Se faire accompagner ↗</a>',
  '<div><p class="eyebrow">Maintained by Agaetis</p><p style="margin-top:.6rem">Our job is running our customers\' production. TakeCare is the tool we wanted to have to do it better. We build it in '
  'the open, and we support those who want to deploy it.</p></div>\n'
  '    <a class="btn" href="${VITRINE}" target="_blank" rel="noopener">Get support ↗</a>'),
 ('aria-label="Les familles de cartes"', 'aria-label="The card families"'),
 ('<div class="sec-head"><p class="eyebrow">Le deck · ${R.length} cartes</p><h2>Toutes les cartes du jeu.</h2><p class="lead">Sept agents et trois garde-fous, chacun sur sa ligne : ses outils, son rapport, ses consignes. Puis les lieux, les terrains, les exercices et les humains. Chaque carte ouvre sa fiche ; un rôle livré porte le plus haut niveau qu\'il sait tenir, et en gris, ce qui n\'est pas encore codé.</p></div>',
  '<div class="sec-head"><p class="eyebrow">The deck · ${R.length} cards</p><h2>Every card in the game.</h2><p class="lead">Seven agents and three guardrails, each on its row: its tools, its report, its instructions. Then the places, the grounds, the exercises and the humans. Every card opens its sheet; a delivered role carries the highest level it can hold, and greyed out: not coded yet. The card artwork is in French for now.</p></div>'),
 ('<p class="lab">Le cycle de chaque agent : il travaille avec ses outils, vous remet son rapport, et ce que vous validez devient sa consigne.</p>',
  '<p class="lab">Each agent\'s cycle: it works with its tools, hands you its report, and what you validate becomes its instruction.</p>'),
 ('const state = r.since ? (r.part?"Disponible en partie depuis v":"Disponible depuis v")+r.since : r.next ? "Prévu · "+NEXT[r.next].toLowerCase()+(r.ver?" · v"+r.ver:"") : "";',
  'const state = r.since ? (r.part?"Partly available since v":"Available since v")+r.since : r.next ? "Planned · "+NEXT[r.next].toLowerCase()+(r.ver?" · v"+r.ver:"") : "";'),
 ('const stats = [["Type",famc?"Carte de famille":TY[t][0]], r.p?["Pilier",PIL[r.p].name]:null, famc?null:["Nom métier",r.job], owner?["Son agent",',
  'const stats = [["Type",famc?"Family card":TY[t][0]], r.p?["Pillar",PIL[r.p].name]:null, famc?null:["Job",r.job], owner?["Its agent",'),
 ('state?["État",`<a href="#feuille-de-route">', 'state?["State",`<a href="#feuille-de-route">'),
 ('const API = ["Apprentice","Practitioner","Expert"], RL = ["Constat","Proposition","Compte rendu"];', 'const API = ["Apprentice","Practitioner","Expert"], RL = ["Finding","Proposal","Report"];'),
 ('<h2>${famc?"Les trois temps":"Ses paliers"}</h2>', '<h2>${famc?"The three beats":"Its levels"}</h2>'),
 ('<span class="k">${r.fam==="rapport"?RL[j]:["Apprenti","Compagnon","Maître"][j]+` <code class="api">${API[j]}</code>`}</span>', '<span class="k">${r.fam==="rapport"?RL[j]:API[j]}</span>'),
 ('alt="Carte : ${esc(r.nick)}, ${esc(r.job)}">', 'alt="Card: ${esc(r.nick)}, ${esc(r.job)}">'),
 ('<div class="crumb"><a href="#deck">Le deck</a><span>/</span><span>${famc?"Les familles":TYP[t]}</span><span>/</span><span>${i+1} sur ${list.length}</span></div>',
  '<div class="crumb"><a href="#deck">The deck</a><span>/</span><span>${famc?"The families":TYP[t]}</span><span>/</span><span>${i+1} of ${list.length}</span></div>'),
 ('<span class="pg-f">${famc?"Les familles":TYP[t]}</span>', '<span class="pg-f">${famc?"The families":TYP[t]}</span>'),
 ('<p class="fsub" style="margin-top:.7rem">Côté cluster, la ressource <code>${kd.kind}</code> : son YAML est dans la <a href="#reference">Référence</a>${REF.kinds[kd.kind]?`, avec <a href="#champs-${kd.kind}">ses champs</a>`:""}.</p>`:""}',
  '<p class="fsub" style="margin-top:.7rem">In the cluster, the <code>${kd.kind}</code> resource: its YAML is in the <a href="#reference">Reference</a>${REF.kinds[kd.kind]?`, with <a href="#champs-${kd.kind}">its fields</a>`:""}.</p>`:""}'),
 ('<div class="blk"><h2>Sur votre terrain</h2>', '<div class="blk"><h2>On your ground</h2>'),
 ('<p class="fsub" style="margin-top:.6rem">Aujourd\'hui, TakeCare tourne sur Kubernetes ; les autres terrains sont prévus (ADR 0018).</p>',
  '<p class="fsub" style="margin-top:.6rem">Today, TakeCare runs on Kubernetes; the other grounds are planned (ADR 0018).</p>'),
 ('<div class="blk"><h2>Son circuit</h2>${box3([["Remis par",r.remise],["Validé par",r.validee],["Ensuite",r.ensuite]])}', '<div class="blk"><h2>Its route</h2>${box3([["Handed in by",r.remise],["Validated by",r.validee],["Then",r.ensuite]])}'),
 ('<div class="blk"><h2>En bref</h2>', '<div class="blk"><h2>In short</h2>'),
 ('<div class="blk"><h2>Sa ligne</h2>', '<div class="blk"><h2>Its row</h2>'),
 ('<div class="blk"><h2>Ses cartes</h2>', '<div class="blk"><h2>Its cards</h2>'),
 ('<div class="blk"><h2>Dans le jeu</h2>', '<div class="blk"><h2>In the game</h2>'),
 ('<div class="blk"><h2>Dans le cluster</h2>', '<div class="blk"><h2>In the cluster</h2>'),
 ('<div class="blk"><h2>En action</h2><div class="scene2"><span class="sc-t">// scène</span>', '<div class="blk"><h2>In action</h2><div class="scene2"><span class="sc-t">// scene</span>'),
 ('<div class="blk"><h2>Ses badges</h2><div class="pins">${pins(r)}</div><p class="fsub">Un badge par terrain ; les étoiles suivent le palier livré.</p></div>',
  '<div class="blk"><h2>Its badges</h2><div class="pins">${pins(r)}</div><p class="fsub">One badge per ground; the stars follow the level shipped.</p></div>'),
 ('<h2>Les agents sur ce terrain</h2>${r.next?`<p class="fsub">Aucun agent n\'y a encore de badge.</p>`', '<h2>The agents on this ground</h2>${r.next?`<p class="fsub">No agent has a badge here yet.</p>`'),
 (':"À venir"]))}', ':"Coming"]))}'),
 ('const pinAlt = (n,lv) => lv ? `${n}, niveau ${LV[lv]}` : `${n}, à venir`;', 'const pinAlt = (n,lv) => lv ? `${n}, ${LV[lv]} level` : `${n}, coming`;'),
 ('<h2>${role?"Joue avec":"Avec"}</h2>', '<h2>${role?"Plays with":"With"}</h2>'),
 ('<div class="sec-head"><p class="eyebrow">Lexique</p><h2>Du jeu au cluster.</h2><p class="lead">Le vocabulaire des cartes sert à parler du système sans jargon. Voici ce qu\'il y a derrière chaque '
  'mot. Les ressources elles-mêmes, YAML compris, sont dans la <a href="#reference">Référence</a>.</p></div>',
  '<div class="sec-head"><p class="eyebrow">Lexicon</p><h2>From the game to the cluster.</h2><p class="lead">The card vocabulary is a way to talk about the system without jargon. Here is what lies '
  'behind each word. The resources themselves, YAML included, are in the <a href="#reference">Reference</a>.</p></div>'),
 ("<thead><tr><th>Dans le jeu</th><th>Ce que c'est</th><th>Dans le cluster</th></tr></thead>", '<thead><tr><th>In the game</th><th>What it is</th><th>In the cluster</th></tr></thead>'),
 ('["exo","de l\'outillage, sans ressource Kubernetes"]', '["exo","tooling, no Kubernetes resource"]'),
 ('<tr class="lgh"><th colspan="3">Hors deck</th></tr>', '<tr class="lgh"><th colspan="3">Off deck</th></tr>'),
 ('<div class="sec-head" style="margin-top:3.5rem"><p class="eyebrow">Les rôles</p><h2>Qui fait quoi, techniquement.</h2></div>',
  '<div class="sec-head" style="margin-top:3.5rem"><p class="eyebrow">The roles</p><h2>Who does what, technically.</h2></div>'),
 ('<thead><tr><th>Rôle</th><th>Type</th><th>Dans le cluster</th></tr></thead>', '<thead><tr><th>Role</th><th>Type</th><th>In the cluster</th></tr></thead>'),
 ('const mb = [["Doc · Kiné",["doc","kine"],"Un modèle puissant","Une enquête longue, beaucoup d\'outils à interroger, un raisonnement à tenir."],["Guide",["guide"],"Un modèle rapide","Des réponses '
  'tirées de vos procédures, éventuellement sur un modèle hébergé chez vous."],["Coach · Nutri",["coach","nutri"],"Un modèle économe","Des analyses régulières de chiffres, où le coût compte plus que '
  'la finesse."],["Psy",["psy"],"Un autre modèle","Celui qui juge les réponses ne doit pas être celui qui les a écrites."]];',
  'const mb = [["Doc · Kiné",["doc","kine"],"A powerful model","A long investigation, many tools to query, a line of reasoning to hold."],["Guide",["guide"],"A fast model","Answers drawn from your '
  'procedures, possibly on a model hosted on your premises."],["Coach · Nutri",["coach","nutri"],"A thrifty model","Regular analyses of figures, where cost matters more than '
  'finesse."],["Psy",["psy"],"A different model","The one judging the answers must not be the one that wrote them."]];'),
 ('<div class="sec-head"><p class="eyebrow">Architecture</p><h2>Tout passe par la passerelle.</h2><p class="lead">Dix rôles, une seule plateforme. L\'opérateur traduit les ressources TakeCare, kagent fait tourner les agents, et tous leurs appels (modèles, outils, entre agents) traversent agentgateway. Le Ranger y pose les règles, le Psy relit les traces, l\'Intendant tient le matériel validé et la Carte.</p></div>',
  '<div class="sec-head"><p class="eyebrow">Architecture</p><h2>Everything goes through the gateway.</h2><p class="lead">Ten roles, a single platform. The operator translates the TakeCare resources, kagent runs the agents, and all their calls (models, tools, between agents) cross agentgateway. The Ranger sets the rules there, the Psy reads the traces, the Intendant keeps the validated equipment and the Map.</p></div>'),
 ('<p class="legend"><span><i class="dot live"></i>disponible</span><span><i class="dot"></i>pointillés : prévu</span></p>',
  '<p class="legend"><span><i class="dot live"></i>available</span><span><i class="dot"></i>dashed: planned</span></p>'),
 ('aria-label="Architecture de TakeCare Agents : déclencheurs, opérateur, agents kagent, agentgateway, modèles et connecteurs MCP, traces et matériel validé"',
  'aria-label="TakeCare Agents architecture: triggers, operator, kagent agents, agentgateway, models and MCP connectors, traces and validated equipment"'),
 ('text-anchor="start">DÉCLENCHEURS</text>', 'text-anchor="start">TRIGGERS</text>'),
 ('text-anchor="middle">une alerte</text>', 'text-anchor="middle">an alert</text>'),
 ('text-anchor="middle">une échéance</text>', 'text-anchor="middle">a deadline</text>'),
 ('text-anchor="middle">une question</text>', 'text-anchor="middle">a question</text>'),
 ('text-anchor="middle">traduit les ressources</text>', 'text-anchor="middle">translates the resources</text>'),
 ('text-anchor="start">Les agents</text><text class="ts" x="440" y="80" text-anchor="start">kagent · ils se parlent en A2A</text>',
  'text-anchor="start">The agents</text><text class="ts" x="440" y="80" text-anchor="start">kagent · they talk over A2A</text>'),
 ('text-anchor="middle">tâche</text>', 'text-anchor="middle">task</text>'),
 ('text-anchor="middle">résultat</text>', 'text-anchor="middle">result</text>'),
 ('text-anchor="middle">le seul point de contrôle</text><text class="tc" x="850" y="118" text-anchor="middle">appels de modèles</text><text class="tc" x="850" y="144" text-anchor="middle">appels '
  'd\'outils MCP</text><text class="tc" x="850" y="170" text-anchor="middle">appels entre agents</text>',
  'text-anchor="middle">the single control point</text><text class="tc" x="850" y="118" text-anchor="middle">model calls</text><text class="tc" x="850" y="144" text-anchor="middle">MCP tool '
  'calls</text><text class="tc" x="850" y="170" text-anchor="middle">agent-to-agent calls</text>'),
 ('text-anchor="middle">Balises du Ranger</text><text class="tl" x="850" y="240" text-anchor="middle">mêmes règles pour tous</text>',
  'text-anchor="middle">Ranger Markers</text><text class="tl" x="850" y="240" text-anchor="middle">same rules for all</text>'),
 ('text-anchor="middle">outils</text><text class="tl" x="734" y="168" text-anchor="middle">du niveau</text>',
  'text-anchor="middle">tools</text><text class="tl" x="734" y="168" text-anchor="middle">of the level</text>'),
 ('text-anchor="middle">Modèle par rôle</text><text class="ts" x="1085" y="88" text-anchor="middle">Mistral, Claude, OpenAI,</text><text class="ts" x="1085" y="106" text-anchor="middle">Gemini, '
  'vLLM… au choix</text>',
  'text-anchor="middle">Model per role</text><text class="ts" x="1085" y="88" text-anchor="middle">Mistral, Claude, OpenAI,</text><text class="ts" x="1085" y="106" text-anchor="middle">Gemini, vLLM… '
  'your choice</text>'),
 ('text-anchor="middle">Connecteurs MCP</text>', 'text-anchor="middle">MCP connectors</text>'),
 ('text-anchor="start">Traces OpenTelemetry</text><text class="ts" x="440" y="394" text-anchor="start">une par action, conventions GenAI, OTLP</text><text class="tp" x="440" y="418" '
  'text-anchor="start">relues par le Psy, avec un modèle juge</text>',
  'text-anchor="start">OpenTelemetry traces</text><text class="ts" x="440" y="394" text-anchor="start">one per action, GenAI conventions, OTLP</text><text class="tp" x="440" y="418" '
  'text-anchor="start">read by the Psy, with a judge model</text>'),
 ('text-anchor="start">Matériel validé et Carte</text><text class="ts" x="780" y="394" text-anchor="start">dans votre Git · Sacs, compétences, consignes, Carte</text><text class="tp" x="780" y="418" text-anchor="start">tenus par l\'Intendant, validés par vos équipes</text>',
  'text-anchor="start">Validated equipment and Map</text><text class="ts" x="780" y="394" text-anchor="start">in your Git · Bags, skills, prompts, Map</text><text class="tp" x="780" y="418" text-anchor="start">kept by the Intendant, validated by your teams</text>'),
 ('text-anchor="start">Dossards vérifiés</text>', 'text-anchor="start">Bibs checked</text>'),
 ('${br("kubernetes","opérateur")}<p>Traduit les ressources TakeCare en configuration des briques et en RBAC, déclenche le travail des agents et publie leurs résultats. Il n\'installe rien et ne raisonne pas. Un cluster d\'administration supervise plusieurs clusters de charge, chacun derrière son front mTLS. Des alertes d\'autres outils lui parviendront par le Bip (prévu).</p>',
  '${br("kubernetes","operator")}<p>Translates the TakeCare resources into building-block configuration and RBAC, triggers the agents\' work and publishes their results. It installs nothing and does no reasoning. An administration cluster supervises several workload clusters, each behind its mTLS front. Alerts from other tools will reach it through the Pager (planned).</p>'),
 ('<div class="layer"><div><b>Les agents</b><span>kagent, en A2A</span></div>', '<div class="layer"><div><b>The agents</b><span>kagent, over A2A</span></div>'),
 ("<p>kagent fait tourner les sept agents, et ils se parlent en A2A : le Kiné part des enquêtes du Doc, par exemple. Chacun a sa ressource, son niveau et son modèle. Disponibles : le Doc, l'Intendant (son inventaire, ses propositions et leur résumé), le Kiné (ses revues après chaque incident), le Mécano (ses maintenances et ses pull requests brouillons) et le Guide, qui répond par la Corde aux assistants IA de vos équipes et, dans leur terminal, aux personnes que vous nommez.</p>",
  "<p>kagent runs the seven agents, and they talk over A2A: the Kiné starts from the Doc's investigations, for instance. Each has its resource, its level and its model. Available: the Doc, the Intendant (its inventory, its proposals and their digest), the Kiné (its reviews after each incident), the Mécano (its maintenances and its draft pull requests) and the Guide, which answers through the Rope your teams' AI assistants and, in their terminal, the people you name.</p>"),
 ('<div class="layer hl"><div><b>agentgateway</b><span>le seul point de contrôle</span></div>', '<div class="layer hl"><div><b>agentgateway</b><span>the single control point</span></div>'),
 ("<p>Chaque appel de modèle (la clé du fournisseur n'est jamais exposée, le coût est mesuré), chaque appel d'outil (autorisé outil par outil), chaque appel entre agents. Le Ranger y pose les "
  'Balises : les mêmes règles pour tous les agents. Le Pisteur vérifie, sans modèle, que rien ne la contourne et que rien n\'est trop ouvert. Y faire passer aussi les agents de vos éditeurs est à venir.</p>',
  "<p>Every model call (the provider's key is never exposed, the cost is measured), every tool call (allowed tool by tool), every call between agents. The Ranger sets the Markers there: the same "
  "rules for every agent. The Pisteur checks, without a model, that nothing bypasses it and nothing is left too open. Routing your vendors' agents through it too is coming.</p>"),
 ('<div><b>Le modèle</b><span>compatible OpenAI, au choix</span></div>', '<div><b>The model</b><span>OpenAI-compatible, your choice</span></div>'),
 ('<p>Tout fournisseur compatible OpenAI, ou votre vLLM, déclaré dans TakeCarePlatform. À ce jour, un seul modèle a été mesuré au banc : <code>gemini-3.7-flash</code>.</p>',
  '<p>Any OpenAI-compatible provider, or your vLLM, declared in TakeCarePlatform. So far, a single model has been measured on the bench: <code>gemini-3.7-flash</code>.</p>'),
 ('<div><b>Les connecteurs</b><span>TakeCareConnector, en MCP</span></div>', '<div><b>The connectors</b><span>TakeCareConnector, over MCP</span></div>'),
 ("<p>Tout ce qu'un agent lit ou écrit est un serveur MCP derrière la passerelle, la Carte comprise. Le niveau décide des outils autorisés ; la passerelle vérifie aussi les arguments d'un outil quand une règle le demande : le Mécano, premier rôle qui écrit, n'ouvre que des pull requests brouillons, par le serveur propose, sur les seuls dépôts listés. Un terrain sans Kubernetes se déclare aussi : le type de connecteur cloud, avec Azure pour première portée, ses abonnements et ses groupes de ressources (dans l'API ; son serveur viendra plus tard).</p>",
  "<p>Everything an agent reads or writes is an MCP server behind the gateway, the Map included. The level decides which tools are allowed; the gateway also checks a tool's arguments when a rule asks for it: the Mécano, the first role that writes, only opens draft pull requests, through the propose server, on only the listed repositories. A ground without Kubernetes can be declared too: the cloud connector type, with Azure as its first reach, its subscriptions and resource groups (in the API; its server comes later).</p>"),
 ('<div><b>Le matériel validé et la Carte</b><span>dans votre Git</span></div>',
  '<div><b>The validated equipment and the Map</b><span>in your Git</span></div>'),
 ("<p>L'Intendant recense les agents et les connecteurs en circulation, propose chaque entrée, que vos équipes transforment en pull request dans leur Git, et tient la Carte de l'infra. Seul ce que vos équipes ont validé équipe un agent (liste des versions validées : prévue).</p>",
  '<p>The Intendant lists the agents and connectors in circulation, proposes each entry, which your teams turn into a pull request in their Git, and keeps the Map of the infra. Only what your teams have validated equips an agent (list of validated versions: planned).</p>'),
 ('<div><b>La télémétrie</b><span>OpenTelemetry, dès le premier jour</span></div>', '<div><b>Telemetry</b><span>OpenTelemetry, from day one</span></div>'),
 ('${br(null,"Jaeger (démo)")}', '${br(null,"Jaeger (demo)")}'),
 ("<p>Une trace par action, selon les conventions GenAI. Le Psy les relit avec un modèle juge, jamais celui qu'il juge. En option, six tableaux de bord Grafana suivent le staff : son état, les enquêtes, les revues, les maintenances, les coûts et les garde-fous.</p>",
  '<p>One trace per action, following the GenAI conventions. The Psy reads them with a judge model, never the one it judges. Optionally, six Grafana dashboards follow the staff: its state, the investigations, the reviews, the maintenances, the costs and the guardrails.</p>'),
 ('<p class="note">Le chart <code>takecare</code> installe l\'opérateur, ses CRD et les briques tierces, avec un profil <code>prod</code> ou <code>demo</code>. <b>Disponible :</b> l\'opérateur, le Doc, le Ranger, l\'Intendant, le Kiné, le Mécano, le Guide et sa Corde, le Pisteur, la Carte, la passerelle, les connecteurs, la télémétrie, les tableaux de bord et la console takecare. Le reste est prévu. Les choix et leurs raisons sont dans les <a href="${REPO}/tree/main/docs/adr" target="_blank" rel="noopener">ADR du dépôt</a>.</p>',
  '<p class="note">The <code>takecare</code> chart installs the operator, its CRDs and the third-party building blocks, with a <code>prod</code> or <code>demo</code> profile. <b>Available:</b> the operator, the Doc, the Ranger, the Intendant, the Kiné, the Mécano, the Guide and its Rope, the Pisteur, the Map, the gateway, the connectors, telemetry, the dashboards and the takecare console. The rest is planned. The choices and their reasons are in the <a href="${REPO}/tree/main/docs/adr" target="_blank" rel="noopener">repository\'s ADRs</a>.</p>'),
 ('<div class="sec-head" style="margin-top:4rem"><p class="eyebrow">Un modèle par rôle</p><h2>Chaque rôle a son travail, donc son modèle.</h2><p class="lead">Le modèle se choisit rôle par rôle (ADR '
  '0004), et la passerelle mesure le coût de chaque appel. Les profils ci-dessous sont une illustration, <b>à mesurer</b> : seule la règle du Psy est écrite dans les specs.</p></div>',
  '<div class="sec-head" style="margin-top:4rem"><p class="eyebrow">A model per role</p><h2>Each role has its job, so its model.</h2><p class="lead">The model is chosen role by role (ADR 0004), and '
  "the gateway measures the cost of every call. The profiles below are an illustration, <b>still to be measured</b>: only the Psy's rule is written in the specs.</p></div>"),
 ('<div class="sec-head"><p class="eyebrow">Getting started · mode démo</p><h2>Le Doc en action, sur votre poste.</h2><p class="lead">Le même produit, sur un cluster k3d à vous, avec un décor '
  "(<code>billing-api</code>) et trois incidents qu'on rejoue. La commande <code>takecare</code> l'installe sans le dépôt, depuis les images et les charts signés de sa version, et ne touche jamais "
  "à votre contexte kube : son cluster a son propre kubeconfig, dans le dossier d'état de la commande.</p></div>",
  '<div class="sec-head"><p class="eyebrow">Getting started · demo mode</p><h2>The Doc in action, on your machine.</h2><p class="lead">The same product, on a k3d cluster of your own, with a scenery '
  "(<code>billing-api</code>) and three incidents we replay. The <code>takecare</code> command installs it without the repository, from the signed images and charts of its version, and never touches "
  "your kube context: its cluster has its own kubeconfig, in the command's state directory.</p></div>"),
 ('<span class="c"># une clé de modèle, ou un fichier .env ignoré par git</span>', '<span class="c"># a model key, or a .env file ignored by git</span>'),
 ('<span class="c"># cluster, TakeCare, décor, Doc, Kiné, Mécano</span>', '<span class="c"># cluster, TakeCare, scenery, Doc, Kiné, Mécano</span>'),
 ('<span class="c"># le diagnostic, la revue du Kiné, leur consommation</span>', '<span class="c"># the diagnosis, the Kiné\'s review, their usage</span>'),
 ('<span class="c"># une maintenance du Mécano, avec son score</span>', '<span class="c"># a Mécano maintenance, with its score</span>'),
 ('<span class="c"># le banc de précision, sur l\'incident en cours</span>', '<span class="c"># the accuracy bench, on the current incident</span>'),
 ('<span class="c"># le décor remis en état</span>', '<span class="c"># the scenery restored</span>'),
 ('<span class="c"># on range tout</span>', '<span class="c"># tidy everything up</span>'),
 ('<span class="c"># macOS ; Linux et Windows : l\'archive de la release</span>', '<span class="c"># macOS; Linux and Windows: the release archive</span>'),
 ('<span class="c"># la clé de modèle : l\'environnement, ou votre fichier de réglages en 0600</span>',
  '<span class="c"># the model key: the environment, or your settings file at mode 0600</span>'),
 ('<span class="c"># d\'où vient chaque réglage, les secrets masqués</span>', '<span class="c"># where each setting comes from, secrets masked</span>'),
 ('<span class="c"># les signatures vérifiées, puis le cluster, TakeCare, le décor, les rôles</span>',
  '<span class="c"># the signatures checked, then the cluster, TakeCare, the scenery, the roles</span>'),
 ('<span class="c"># la panne ; l\'heure attendue de l\'alerte</span>', '<span class="c"># the failure; when the alert is expected</span>'),
 ('<span class="c"># l\'alerte, l\'enquête, le diagnostic, sa publication</span>', '<span class="c"># the alert, the investigation, the diagnosis, its publication</span>'),
 ('<span class="c"># le diagnostic noté, puis votre verdict</span>', '<span class="c"># the diagnosis scored, then your verdict</span>'),
 ('<span class="c"># un autre incident</span>', '<span class="c"># another incident</span>'),
 ('<p class="note">Trois incidents : <code>proxy-timeout</code>, <code>bad-config-rollout</code> et <code>missing-secret-key</code>. Relancé, <code>up</code> ne change rien de ce qui est à jour ; '
  "<code>down</code> nomme ce qu'il supprime et demande avant. La commande n'écrit que dans le cluster qu'elle a créé, et votre verdict y reste. La clé de modèle va de l'environnement ou de "
  "votre fichier de réglages au Secret du cluster, jamais dans un autre fichier, un journal ou à l'écran. Ce fichier est <code>~/.config/takecare/env</code> "
  "(<code>~/Library/Application Support/takecare/env</code> sur macOS), en mode <code>0600</code>, ou celui que nomme <code>--env-file</code> ; un <code>.env</code> du dossier courant n'est pas lu.</p>",
  '<p class="note">Three incidents: <code>proxy-timeout</code>, <code>bad-config-rollout</code> and <code>missing-secret-key</code>. Run again, <code>up</code> changes nothing that is current; '
  "<code>down</code> names what it deletes and asks first. The command writes only into the cluster it created, and your verdict stays there. The model key goes from the environment or "
  "your settings file to the cluster's Secret, never to another file, a log or the screen. That file is <code>~/.config/takecare/env</code> "
  "(<code>~/Library/Application Support/takecare/env</code> on macOS), at mode <code>0600</code>, or the one <code>--env-file</code> names; a <code>.env</code> in the current directory is not read.</p>"),
 ('<span class="c"># l\'archive de votre plateforme et le fichier de sommes signé, ici Linux amd64</span>',
  '<span class="c"># your platform\'s archive and the signed checksums file, here Linux amd64</span>'),
 ('<p class="note">Chaque release joint la commande pour Linux, macOS et Windows, en <code>amd64</code> et <code>arm64</code> (une archive <code>.zip</code> pour Windows), avec le fichier de sommes et sa signature cosign. '
  "La formule Homebrew vérifie l'archive contre ce fichier de sommes, dont la release a vérifié la signature. Avec Go, sur tout système : ",
  '<p class="note">Each release attaches the command for Linux, macOS and Windows, on <code>amd64</code> and <code>arm64</code> (a <code>.zip</code> archive for Windows), with the checksums file and its cosign signature. '
  'The Homebrew formula checks the archive against that checksums file, whose signature the release verified. With Go, on any system: '),
 ('<p class="eyebrow" style="margin-bottom:.8rem">Prérequis</p><ul class="todo" style="--x:0"><li>Docker, avec au moins 6 Go de mémoire (la pile en prend environ 4 Gio au repos et au plus 4,89 Gio au banc du Guide, le plus lourd)</li>'
  "<li>k3d 5.9.0 ou plus, Helm 4.3.1 ou plus (Helm 4 seulement) et cosign v3, dans le <code>PATH</code> : <code>up</code> les vérifie d'abord, et nomme ce qui manque</li><li>Une clé pour un modèle compatible OpenAI</li></ul>",
  '<p class="eyebrow" style="margin-bottom:.8rem">Prerequisites</p><ul class="todo" style="--x:0"><li>Docker, with at least 6 GB of memory (the stack uses about 4 GiB idle and up to 4.89 GiB during the Guide\'s bench, the heaviest)</li>'
  '<li>k3d 5.9.0 or later, Helm 4.3.1 or later (Helm 4 only) and cosign v3, on your <code>PATH</code>: <code>up</code> checks them first, and names what is missing</li><li>A key for an OpenAI-compatible model</li></ul>'),
 ('<p class="eyebrow" style="margin-bottom:.8rem">En option : Slack</p><p style="color:var(--mute);font-size:.94rem"><code>takecare training</code> ne poste pas sur Slack : les diagnostics restent dans le '
  "journal du serveur de publication, et <code>takecare training follow</code> les montre à mesure qu'ils sont publiés. Pour les voir partir sur Slack, lancez la démo depuis le dépôt (ci-dessous) avec "
  "<code>TAKECARE_SLACK_BOT_TOKEN</code> et <code>TAKECARE_SLACK_ONCALL_CHANNEL</code> (et <code>TAKECARE_SLACK_REVIEW_CHANNEL</code> pour le canal de relecture d'un Apprenti).</p>",
  '<p class="eyebrow" style="margin-bottom:.8rem">Optional: Slack</p><p style="color:var(--mute);font-size:.94rem"><code>takecare training</code> does not post to Slack: diagnoses stay in the '
  "publishing server's log, and <code>takecare training follow</code> shows them as they are published. To see them go to Slack, run the demo from the repository (below) with "
  "<code>TAKECARE_SLACK_BOT_TOKEN</code> and <code>TAKECARE_SLACK_ONCALL_CHANNEL</code> (and <code>TAKECARE_SLACK_REVIEW_CHANNEL</code> for an Apprentice's review channel).</p>"),
 ('<p class="eyebrow" style="margin-bottom:.8rem">En production</p><p style="color:var(--mute);font-size:.94rem">Deux charts : <a href="${REPO}/blob/main/charts/takecare-crds/README.md" target="_blank" rel="noopener"><code>takecare-crds</code></a> d\'abord (jamais désinstallé tant que TakeCare tourne), puis <a href="${REPO}/blob/main/charts/takecare/README.md" target="_blank" rel="noopener"><code>takecare</code></a> avec <code>values-prod.yaml</code>, chaque valeur à fournir marquée <code>REQUIRED</code>. Lisez le README de chaque chart avant d\'installer ; les charts sont publiés depuis la 0.1.0, et signés avec cosign, comme les images, depuis la 0.6.0 : le README donne la commande qui le vérifie. Depuis la 0.7.0, la Corde du Guide est désactivée par défaut (<code>rope.enabled</code>) ; elle exige les NetworkPolicies du chart, et <code>takecare-crds</code>, mis à jour d\'abord, apporte ses ressources.</p>',
  '<p class="eyebrow" style="margin-bottom:.8rem">In production</p><p style="color:var(--mute);font-size:.94rem">Two charts: <a href="${REPO}/blob/main/charts/takecare-crds/README.md" target="_blank" rel="noopener"><code>takecare-crds</code></a> first (never uninstalled while TakeCare runs), then <a href="${REPO}/blob/main/charts/takecare/README.md" target="_blank" rel="noopener"><code>takecare</code></a> with <code>values-prod.yaml</code>, every value to provide marked <code>REQUIRED</code>. Read each chart\'s README before installing; the charts are published since 0.1.0, and signed with cosign, as the images are, since 0.6.0: the README gives the command that checks it. Since 0.7.0, the Guide\'s Rope is off by default (<code>rope.enabled</code>); it needs the chart\'s NetworkPolicies, and <code>takecare-crds</code>, upgraded first, brings its kinds.</p>'),
 ('<div class="sec-head" style="margin-top:4rem"><p class="eyebrow">Depuis le dépôt · contributeurs</p><h2>La démo depuis le code.</h2><p class="lead">Avec un clone du dépôt, <code>make</code> lance la même démo, '
  "et ce que <code>takecare training</code> n'offre pas : les images construites depuis le code, les écrans, la maintenance du Mécano, les bancs et Slack. Son kubeconfig est <code>bin/takecare-demo.kubeconfig</code>.</p></div>",
  '<div class="sec-head" style="margin-top:4rem"><p class="eyebrow">From the repository · contributors</p><h2>The demo from the code.</h2><p class="lead">With a clone of the repository, <code>make</code> runs the same demo, '
  'and what <code>takecare training</code> does not offer: images built from the code, the screens, the Mécano\'s maintenance, the benches and Slack. Its kubeconfig is <code>bin/takecare-demo.kubeconfig</code>.</p></div>'),
 ('<p class="note">Il faut en plus kubectl et make ; Helm 4 est téléchargé par le Makefile. Sans <code>DEMO_IMAGES=build</code>, <code>make demo-up</code> installe les images de la dernière release, depuis <code>ghcr.io/agaetis-it</code> ; '
  "avec, il construit les images depuis le code et les importe dans le cluster. Un second <code>make demo-up</code> ne change rien et prend quelques secondes. Avec les variables Slack, les diagnostics partent sur Slack ; sans, "
  "<code>make demo-verdict</code> les lit dans l'enquête.</p>",
  '<p class="note">It also needs kubectl and make; Helm 4 is downloaded by the Makefile. Without <code>DEMO_IMAGES=build</code>, <code>make demo-up</code> installs the images of the latest release, from <code>ghcr.io/agaetis-it</code>; '
  'with it, it builds the images from the code and imports them into the cluster. A second <code>make demo-up</code> changes nothing and takes a few seconds. With the Slack variables, diagnoses go to Slack; without them, '
  '<code>make demo-verdict</code> reads them from the investigation.</p>'),
 ('target="_blank" rel="noopener">La commande takecare, en détail ↗</a>', 'target="_blank" rel="noopener">The takecare command, in detail ↗</a>'),
 ('target="_blank" rel="noopener">Le README, à jour ↗</a>', 'target="_blank" rel="noopener">The README, up to date ↗</a>'),
 ('sub:"Le Camp de base : modèles, passerelle, moteur, télémétrie. Une seule instance, rendue par le chart. Le matériel des agents vient du Git du client, par une liste approuvée (ADR 0019, prévue)."',
  'sub:"Base camp: models, gateway, engine, telemetry. A single instance, rendered by the chart. The agents\' equipment comes from the customer\'s Git, through an approved list (ADR 0019, planned)."'),
 ('sub:"Le Doc : son niveau, son périmètre, ses connecteurs, où partent ses diagnostics."', 'sub:"The Doc: its level, its scope, its connectors, where its diagnoses go."'),
 ('sub:"Une enquête par alerte : sa phase, son diagnostic, son coût et sa trace."', 'sub:"One investigation per alert: its phase, its diagnosis, its cost and its trace."'),
 ('sub:"Un accès du Sac : un serveur MCP derrière la passerelle, avec ses outils classés read, propose ou act."',
  'sub:"One access in the Bag: an MCP server behind the gateway, with its tools classed read, propose or act."'),
 ('sub:"Le Ranger : son niveau, et de quoi sont faites ses Balises : masquage, filtrage, plafonds, modèles autorisés."', 'sub:"The Ranger: its level, and what its Markers are made of: masking, filtering, caps, allowed models."'),
 ('sub:"Le Pisteur : son niveau, son périmètre, son rythme, les vérifications coupées et le seuil de gravité. Garde-fou voisin du Ranger, il regarde la plateforme d\'agents comme un attaquant et dit où elle cède ; à l\'Apprenti, il lit et signale, sans rien changer."',
  'sub:"The Pisteur: its level, its scope, its schedule, the checks switched off and the severity floor. A guardrail next to the Ranger, it looks at the agent platform the way an attacker would and says where it gives way; at Apprentice, it reads and reports, and changes nothing."'),
 ('sub:"L\'Intendant : son niveau, son périmètre, ses connecteurs. Il relève le terrain par les connecteurs de cluster, recense les agents et les connecteurs en circulation, et propose les entrées de la Carte ; au Compagnon, un résumé des propositions part vers la relecture."',
  'sub:"The Intendant: its level, its scope, its connectors. It surveys the ground through the cluster connectors, takes stock of the agents and connectors in circulation, and proposes the Map\'s entries; at Practitioner, a digest of the proposals goes to review."'),
 ('sub:"Un relevé de l\'Intendant, à la demande ou sur un déclencheur : son statut porte les propositions d\'entrées de la Carte et l\'inventaire des agents et des connecteurs."',
  'sub:"One survey by the Intendant, on demand or on a trigger: its status carries the proposed Map entries and the inventory of agents and connectors."'),
 ('sub:"Le Kiné : son niveau, son périmètre, ses connecteurs (l\'historique des enquêtes d\'abord) et le rythme de sa revue périodique, ou aucune (<code>none</code>). Il crée une revue par incident une fois ses enquêtes dues, et une à chaque échéance."',
  'sub:"The Kiné: its level, its scope, its connectors (the history of investigations first) and the schedule of its periodic review, or none (<code>none</code>). It creates one review per incident once its investigations are due, and one at each due time."'),
 ('sub:"Une revue du Kiné, après un incident, à échéance ou à la demande : son statut porte le problème, ses récurrences, les actions correctives avec leur état et, au Compagnon, un brouillon de post-mortem ; son usage et sa trace aussi."',
  'sub:"One review by the Kiné, after an incident, on schedule or on demand: its status carries the problem, its recurrences, the corrective actions with their state and, at Practitioner, a post-mortem draft; its usage and trace too."'),
 ('sub:"Le Mécano : son niveau, son périmètre, ses connecteurs (le cluster et le code d\'abord), le rythme de sa maintenance et les dépôts où son plan peut ouvrir une pull request."',
  'sub:"The Mécano: its level, its scope, its connectors (the cluster and the code first), the schedule of its maintenance and the repositories its plan may open a pull request on."'),
 ('sub:"Une maintenance du Mécano, à échéance ou à la demande : son statut porte l\'inventaire (versions en service et déclarées dans Git, écarts, API retirées, certificats, synchronisation GitOps), les constats et, au Compagnon, le plan et ses pull requests."',
  'sub:"One maintenance by the Mécano, on schedule or on demand: its status carries the inventory (versions running and declared in Git, drift, removed APIs, certificates, GitOps sync), the findings and, at Practitioner, the plan and its pull requests."'),
 ('sub:"Le verdict d\'une personne sur une enquête du Doc, une revue du Kiné ou une maintenance du Mécano : juste, en partie ou faux, avec une note ; créé avec sa propre identité Kubernetes, jamais modifié."',
  'sub:"A person\'s verdict on a Doc\'s investigation, a Kiné\'s review or a Mécano\'s maintenance: right, partly or wrong, with a note; created with their own Kubernetes identity, never changed."'),
 ('sub:"La liste approuvée, une seule, nommée main : les émetteurs OIDC acceptés et les appelants du Guide, chacun avec son émetteur, son sujet et sa nature (Assistant ou Person). Appliquée par votre GitOps, l\'opérateur ne fait que la lire ; la Corde du Guide sert les appelants qu\'elle liste."',
  'sub:"The approved list, only one, named main: the accepted OIDC issuers and the Guide\'s callers, each with its issuer, its subject and its kind (Assistant or Person). Applied by your GitOps, the operator only reads it; the Guide\'s Rope serves the callers it lists."'),
 ('sub:"La liste d\'équipement, une seule, nommée main : les serveurs MCP admis, chacun par son add-on ou son URL avec les empreintes des jeux d\'outils relus, et les empreintes des instructions de chaque rôle. Appliquée par votre GitOps, l\'opérateur ne fait que la lire ; en Audit, par défaut, il dit ce que Enforce refuserait. En Enforce, un rôle n\'est équipé que de ce que la liste contient, et sa condition Equipped nomme ce qui a été laissé de côté."',
  'sub:"The equipment list, only one, named main: the allowed MCP servers, each by its add-on or its URL with the digests of the tool sets reviewed, and the digests of each role\'s instructions. Applied by your GitOps, the operator only reads it; under Audit, the default, it says what Enforce would refuse. Under Enforce, a role is equipped only with what the list holds, and its Equipped condition names what was left out."'),
 ('sub:"Le Guide : son niveau, son terrain, ses connecteurs (la connaissance d\'abord) et sa Corde, avec les assistants et les personnes de la liste approuvée qu\'elle sert et leurs limites. L\'opérateur rend son agent, ses routes et la route de la Corde avec le contrôle du Dossard, et répond par la Corde aux assistants qu\'il sert. Depuis la 0.8, les personnes que le Guide nomme conversent aussi avec lui par takecare guide."',
  'sub:"The Guide: its level, its ground, its connectors (knowledge first) and its Rope, with the assistants and persons of the approved list it serves and their limits. The operator renders its agent, its routes and the Rope\'s route with the Bib\'s check, and answers through the Rope the assistants it serves. Since 0.8, the persons the Guide names also talk with it through takecare guide."'),
 ('sub:"Une conversation avec le Guide : un appel d\'un assistant par la Corde, ou la conversation d\'une personne. Créée par l\'opérateur, ses questions et ses réponses masquées, gardée 30 jours après son dernier tour."',
  'sub:"A conversation with the Guide: one call of an assistant through the Rope, or a person\'s conversation. Created by the operator, its questions and answers masked, kept 30 days after its last turn."'),
 ('sub:"Le Terrain d\'entraînement de la démo : le décor billing-api et l\'incident à rejouer."', 'sub:"The demo\'s Training ground: the billing-api scenery and the incident to replay."'),
 ('aria-label="Retourner la carte ${x.kind}"', 'aria-label="Flip the ${x.kind} card"'),
 ('data-kind="${x.kind}">Copier</button>', 'data-kind="${x.kind}">Copy</button>'),
 ('href="#champs-${x.kind}">Champs ›</a>', 'href="#champs-${x.kind}">Fields ›</a>'),
 ('<div class="sec-head"><p class="eyebrow">Référence · takecare.agaetis.fr/v1alpha1</p><h2>Retournez la carte : derrière, la ressource.</h2><p class="lead">Chaque ressource Kubernetes a sa carte. '
  "Cliquez pour voir son YAML, tiré des specs du dépôt. L'API est en <code>v1alpha1</code> : elle bougera.</p></div>",
  '<div class="sec-head"><p class="eyebrow">Reference · takecare.agaetis.fr/v1alpha1</p><h2>Flip the card: behind it, the resource.</h2><p class="lead">Every Kubernetes resource has its card. Click '
  "to see its YAML, taken from the repository's specs. The API is <code>v1alpha1</code>: it will change.</p></div>"),
 ('<div class="sec-head" style="margin-top:4rem"><p class="eyebrow">Prévues</p><h2>Les prochaines cartes de l\'API.</h2><p class="lead">Une ressource par rôle, sur le même modèle que TakeCareDoc. '
  "Leur dos s'écrira avec leur spec.</p></div>",
  '<div class="sec-head" style="margin-top:4rem"><p class="eyebrow">Planned</p><h2>The next cards of the API.</h2><p class="lead">One resource per role, on the same model as TakeCareDoc. Their back '
  'will be written with their spec.</p></div>'),
 ('f.r?\'<span class="rq">requis</span>\':""', 'f.r?\'<span class="rq">required</span>\':""'),
 ('`<span class="df">défaut <code>${esc(fv(f.def))}</code></span>`', '`<span class="df">default <code>${esc(fv(f.def))}</code></span>`'),
 ('<p class="eyebrow">Les champs</p><h2>Champ par champ, ressource par ressource.</h2><p class="lead">Tiré des CRD du dépôt : ce que l\'API accepte vraiment, avec ses valeurs permises et ses '
  'défauts. Les descriptions sont celles du code, en anglais.</p>',
  '<p class="eyebrow">The fields</p><h2>Field by field, resource by resource.</h2><p class="lead">Taken from the repository\'s CRDs: what the API really accepts, with its allowed values and its '
  "defaults. The descriptions are the code's own.</p>"),
 ('aria-label="Ressources"', 'aria-label="Resources"'),
 ('<dl><div><dt>Portée</dt><dd>${x.scope==="Cluster"?"cluster":"namespace"}</dd></div><div><dt>Nom court</dt>',
  '<dl><div><dt>Scope</dt><dd>${x.scope==="Cluster"?"cluster":"namespace"}</dd></div><div><dt>Short name</dt>'),
 ('<div><dt>Catégories</dt>', '<div><dt>Categories</dt>'),
 ('<thead><tr><th>Champ</th><th>Type</th><th>Description</th></tr></thead>', '<thead><tr><th>Field</th><th>Type</th><th>Description</th></tr></thead>'),
 ("<summary>Le statut, écrit par l'opérateur <span>${x.status.length} champs</span></summary>", '<summary>The status, written by the operator <span>${x.status.length} fields</span></summary>'),
 ('\'<span class="rq">requis en prod</span>\'', '\'<span class="rq">required in prod</span>\''),
 ('<p class="eyebrow">Les charts</p><h2>Les valeurs, une par une.</h2><p class="lead">Deux charts : <code>takecare-crds</code> d\'abord, puis <code>takecare</code>. En production, '
  '<code>values-prod.yaml</code> refuse de s\'installer tant qu\'une valeur marquée <span class="rq">requis en prod</span> manque.</p>',
  '<p class="eyebrow">The charts</p><h2>The values, one by one.</h2><p class="lead">Two charts: <code>takecare-crds</code> first, then <code>takecare</code>. In production, '
  '<code>values-prod.yaml</code> refuses to install while a value marked <span class="rq">required in prod</span> is missing.</p>'),
 ('<span class="sr">Filtrer les valeurs</span><input type="search" id="rq" placeholder="Filtrer : slack, otlp, proxy…" autocomplete="off">',
  '<span class="sr">Filter the values</span><input type="search" id="rq" placeholder="Filter: slack, otlp, proxy…" autocomplete="off">'),
 ('<thead><tr><th>Clé</th><th>Type et défaut</th><th>Description</th></tr></thead>', '<thead><tr><th>Key</th><th>Type and default</th><th>Description</th></tr></thead>'),
 ('<p class="note">Généré depuis le dépôt, commit <code>${esc(REF.commit.split("|")[0])}</code> du ${new '
  'Date(REF.commit.split("|")[1]).toLocaleDateString("fr-FR",{day:"numeric",month:"long",year:"numeric"})}. Pour tout le contexte (prérequis, profils, exigences de sécurité), lisez le README de '
  'chaque chart :',
  '<p class="note">Generated from the repository, commit <code>${esc(REF.commit.split("|")[0])}</code> of ${new '
  'Date(REF.commit.split("|")[1]).toLocaleDateString("en-GB",{day:"numeric",month:"long",year:"numeric"})}. For the full context (prerequisites, profiles, security requirements), read each chart\'s '
  'README:'),
 ("Et <code>kubectl get takecare -A</code> liste tout le staff, avec le niveau et l'état de chaque rôle.</p>",
  "And <code>kubectl get takecare -A</code> lists the whole staff, with each role's level and state.</p>"),
 ('c.textContent="Copié ✓"', 'c.textContent="Copied ✓"'),
 ('c.textContent="Copier"', 'c.textContent="Copy"'),
 ('<div class="sec-head"><p class="eyebrow">Contribuer</p><h2>Un projet maison, qui a besoin de vous pour grandir.</h2><p class="lead">On n\'est pas éditeur : TakeCare grandira avec ceux qui '
  "l'utilisent. Les specs et les décisions s'écrivent et se relisent avant le code, et tout se fait en PR relue.</p></div>",
  '<div class="sec-head"><p class="eyebrow">Contribute</p><h2>A home-grown project that needs you to grow.</h2><p class="lead">We are not a software vendor: TakeCare will grow with the people who '
  'use it. Specs and decisions are written and reviewed before the code, and everything goes through reviewed PRs.</p></div>'),
 ('<div class="panel"><b>Pour commencer</b><p>Trois issues prêtes à prendre, marquées « good first issue ».</p>',
  '<div class="panel"><b>To get started</b><p>Three issues ready to pick up, labelled "good first issue".</p>'),
 ('${iss(69,"Démo : le scénario bad-config-rollout")}${iss(70,"Démo : le scénario missing-secret-key")}${iss(71,"Lancer la démo depuis les images publiées, sur Linux amd64")}',
  '${iss(69,"Demo: the bad-config-rollout scenario")}${iss(70,"Demo: the missing-secret-key scenario")}${iss(71,"Run the demo from the published images, on Linux amd64")}'),
 ('target="_blank" rel="noopener">Toutes les issues ↗</a>', 'target="_blank" rel="noopener">All issues ↗</a>'),
 ('<div class="panel"><b>Brancher un nouvel outil</b><p>Tout passe par des connecteurs MCP derrière la passerelle : un serveur pour votre outil de tickets, de supervision ou votre cloud élargit le '
  'terrain de tous les agents.</p><ul class="issues">${iss(72,"Un connecteur de logs (Loki)","help wanted")}',
  '<div class="panel"><b>Plug in a new tool</b><p>Everything goes through MCP connectors behind the gateway: a server for your ticketing tool, your monitoring or your cloud widens the terrain of '
  'every agent.</p><ul class="issues">${iss(72,"A logs connector (Loki)","help wanted")}'),
 ('target="_blank" rel="noopener">La spec des connecteurs ↗</a>', 'target="_blank" rel="noopener">The connectors spec ↗</a>'),
 ('<div class="panel"><b>Proposer un scénario de panne</b><p>Une panne que vous connaissez par cœur peut devenir un scénario rejoué, comme <code>proxy-timeout</code> dans la démo. C\'est aussi ce '
  'qui nourrit le banc de précision du Doc.</p>',
  '<div class="panel"><b>Propose a failure scenario</b><p>A failure you know by heart can become a replayed scenario, like <code>proxy-timeout</code> in the demo. It also feeds the Doc\'s accuracy '
  'bench.</p>'),
 ('target="_blank" rel="noopener">La spec de la démo ↗</a>', 'target="_blank" rel="noopener">The demo spec ↗</a>'),
 ('<div class="panel"><b>Lire avant d\'écrire</b><p>Les specs (<code>docs/specs/</code>), les décisions (<code>docs/adr/</code> : une décision qui change donne un nouvel ADR, jamais une réécriture) '
  'et <code>AGENTS.md</code>, le règlement du dépôt. Tout est en anglais, sauf les noms des rôles.</p>',
  '<div class="panel"><b>Read before you write</b><p>The specs (<code>docs/specs/</code>), the decisions (<code>docs/adr/</code>: a decision that changes gets a new ADR, never a rewrite) and '
  "<code>AGENTS.md</code>, the repository's rulebook. Everything is in English, except the role names.</p>"),
 ('target="_blank" rel="noopener">Les specs ↗</a><a class="btn" href="${REPO}/tree/main/docs/adr" target="_blank" rel="noopener">Les ADR ↗</a>',
  'target="_blank" rel="noopener">The specs ↗</a><a class="btn" href="${REPO}/tree/main/docs/adr" target="_blank" rel="noopener">The ADRs ↗</a>'),
 ('<div class="sec-head" style="margin-top:3rem"><p class="eyebrow">Développer</p><h2>Tout passe par <code class="h2c">make</code>.</h2><p class="lead">Go, Docker et make suffisent : chaque version '
  "est épinglée dans <code>hack/versions.env</code>, les outils s'installent dans <code>./bin</code>, et Helm y tourne avec sa propre configuration, jamais la vôtre.</p></div>",
  '<div class="sec-head" style="margin-top:3rem"><p class="eyebrow">Develop</p><h2>Everything goes through <code class="h2c">make</code>.</h2><p class="lead">Go, Docker and make are enough: every '
  'version is pinned in <code>hack/versions.env</code>, the tools install into <code>./bin</code>, and Helm runs there with its own configuration, never yours.</p></div>'),
 ('<span class="c"># toutes les cibles</span>', '<span class="c"># every target</span>'),
 ('<span class="c"># unitaires, golden, envtest, charts</span>', '<span class="c"># unit, golden, envtest, charts</span>'),
 ('<span class="c"># golangci-lint, shellcheck, markdownlint, en-têtes SPDX</span>', '<span class="c"># golangci-lint, shellcheck, markdownlint, SPDX headers</span>'),
 ('<span class="c"># dérive des charts + helm lint, deux profils</span>', '<span class="c"># chart drift + helm lint, two profiles</span>'),
 ('<span class="c"># licences des dépendances, NOTICE régénéré</span>', '<span class="c"># dependency licenses, NOTICE regenerated</span>'),
 ('<span class="c"># recherche de secrets</span>', '<span class="c"># secret scanning</span>'),
 ('<p class="note"><b>Les règles du jeu :</b> <a href="${REPO}/blob/main/CONTRIBUTING.md" target="_blank" rel="noopener">CONTRIBUTING.md</a> pour l\'environnement et la revue, avec signature DCO. '
  'Une faille ? Signalez-la en privé, comme l\'explique <a href="${REPO}/blob/main/SECURITY.md" target="_blank" rel="noopener">SECURITY.md</a>. Chacun suit le <a '
  'href="${REPO}/blob/main/CODE_OF_CONDUCT.md" target="_blank" rel="noopener">code de conduite</a>. Licence Apache 2.0, copyright Agaetis ; les règles de provenance (en-têtes SPDX, pas de copyleft '
  'fort) sont dans <code>docs/licensing.md</code>.</p>',
  '<p class="note"><b>The ground rules:</b> <a href="${REPO}/blob/main/CONTRIBUTING.md" target="_blank" rel="noopener">CONTRIBUTING.md</a> for the environment and review, with DCO sign-off. Found a '
  'vulnerability? Report it privately, as <a href="${REPO}/blob/main/SECURITY.md" target="_blank" rel="noopener">SECURITY.md</a> explains. Everyone follows the <a '
  'href="${REPO}/blob/main/CODE_OF_CONDUCT.md" target="_blank" rel="noopener">code of conduct</a>. Apache 2.0 license, copyright Agaetis; the provenance rules (SPDX headers, no strong copyleft) are '
  'in <code>docs/licensing.md</code>.</p>'),
 ('pick(h,\'<p class="eyebrow">La pile</p>\').replace(\'<section>\',\'<section class="tight">\') + pick(h,\'Maintenu par Agaetis\');',
  'pick(h,\'<p class="eyebrow">The stack</p>\').replace(\'<section>\',\'<section class="tight">\') + pick(h,\'Maintained by Agaetis\');'),
 ('cp.textContent="Copié"', 'cp.textContent="Copied"'),
 ('cp.textContent="Sélectionné"', 'cp.textContent="Selected"'),
 ('c.textContent="Sélectionné"', 'c.textContent="Selected"'),
 ('<a class="lang" id="lang" href="__OTHERLANG__" hreflang="en" lang="en" title="English version">EN</a>',
  '<a class="lang" id="lang" href="__OTHERLANG__" hreflang="fr" lang="fr" title="Version française">FR</a>'),
 ('<a href="#mentions">Mentions légales</a></div>', '<a href="#mentions">Legal notice</a></div>'),
 ('    <div class="sec-head"><p class="eyebrow">Mentions légales</p><h2>Qui publie ce site.</h2><p class="lead">Le site du projet open source TakeCare Agents. Il ne collecte aucune donnée '
  'personnelle.</p></div>',
  '    <div class="sec-head"><p class="eyebrow">Legal notice</p><h2>Who publishes this site.</h2><p class="lead">The site of the TakeCare Agents open source project. It collects no personal '
  'data.</p></div>'),
 ('${b("Éditeur",`<p><b>AGAETIS</b>, société par actions simplifiée au capital de 166&nbsp;100&nbsp;€<br>9 allée Évariste Galois, 63170 Aubière, France<br>RCS Clermont-Ferrand 490&nbsp;280&nbsp;435 '
  '· TVA intracommunautaire FR53490280435<br>Téléphone : 04&nbsp;73&nbsp;35&nbsp;47&nbsp;51 · <a href="mailto:contact@agaetis.fr">contact@agaetis.fr</a></p>`)}',
  '${b("Publisher",`<p><b>AGAETIS</b>, a French simplified joint-stock company (SAS) with a share capital of €166,100<br>9 allée Évariste Galois, 63170 Aubière, France<br>Registered with the '
  'Clermont-Ferrand Trade and Companies Register (RCS) under number 490 280 435 · EU VAT FR53490280435<br>Phone: +33 4 73 35 47 51 · <a '
  'href="mailto:contact@agaetis.fr">contact@agaetis.fr</a></p>`)}'),
 ('${b("Directeur de la publication",`<p>Nicolas Roux, directeur général d\'Agaetis.</p>`)}', '${b("Publication director",`<p>Nicolas Roux, Managing Director (directeur général) of Agaetis.</p>`)}'),
 ('${b("Hébergeur",`<p><b>GitHub, Inc.</b> (GitHub Pages)<br>88 Colin P Kelly Jr St, San Francisco, CA 94107, États-Unis<br>',
  '${b("Host",`<p><b>GitHub, Inc.</b> (GitHub Pages)<br>88 Colin P Kelly Jr St, San Francisco, CA 94107, United States<br>'),
 ('${b("Données personnelles",`<p>Ce site ne dépose aucun cookie, ne mesure pas l\'audience et ne contient aucun formulaire. Les polices, les images et la vidéo sont servies par le site lui-même. '
  'Comme tout hébergeur, GitHub enregistre techniquement les connexions au site (adresse IP), selon sa propre <a '
  'href="https://docs.github.com/site-policy/privacy-policies/github-general-privacy-statement" target="_blank" rel="noopener">déclaration de confidentialité ↗</a>. Pour toute question : <a '
  'href="mailto:contact@agaetis.fr">contact@agaetis.fr</a>.</p>`)}',
  '${b("Personal data",`<p>This site sets no cookies, measures no audience and has no forms. Fonts, images and video are served by the site itself. Like any host, GitHub technically logs connections '
  'to the site (IP address), under its own <a href="https://docs.github.com/site-policy/privacy-policies/github-general-privacy-statement" target="_blank" rel="noopener">privacy statement ↗</a>. Any '
  'question: <a href="mailto:contact@agaetis.fr">contact@agaetis.fr</a>.</p>`)}'),
 ('${b("Propriété intellectuelle",`<p>Le logiciel TakeCare Agents est open source, sous <a href="${REPO}/blob/main/LICENSE" target="_blank" rel="noopener">licence Apache 2.0 ↗</a>, copyright '
  "Agaetis. Les textes, illustrations, vidéos et le nom TakeCare appartiennent à Agaetis ; les illustrations ont été réalisées pour Agaetis avec l'aide d'outils d'IA. Les logos et marques cités "
  'appartiennent à leurs propriétaires.</p>`)}',
  '${b("Intellectual property",`<p>The TakeCare Agents software is open source, under the <a href="${REPO}/blob/main/LICENSE" target="_blank" rel="noopener">Apache 2.0 license ↗</a>, copyright '
  'Agaetis. The texts, illustrations, videos and the TakeCare name belong to Agaetis; the illustrations were made for Agaetis with the help of AI tools. The logos and brands mentioned belong to '
  'their owners.</p>`)}'),
 (' talkie:"La commande takecare, sur le poste de chaque membre de l\'équipe : elle lit le cluster avec ses propres droits et ne change que des fichiers de son Git, commités sur une branche locale. Dans un cluster, elle n\'écrit que les gestes de la personne, avec son identité : son verdict (TakeCareVerdict) et la pause d\'un rôle, 24 heures au plus ; et le cluster d\'entraînement qu\'elle crée elle-même. Livrés : status, discover, review (les propositions de l\'Intendant changées en fichiers de la Carte, et les maintenances du Mécano), validate, init (le questionnaire d\'installation), verdict, pause et resume, training (le Terrain d\'entraînement sur votre poste), completion (l\'autocomplétion zsh, bash et fish, installée par Homebrew), et guide, pour converser avec le Guide par la Corde, avec son propre jeton. Le banc d\'entraînement et la relance d\'une enquête viendront ensuite. Spec 13.",\n'
  ' bip:"Un add-on de TakeCare (ADR 0018) : chaque source d\'alertes est convertie puis poussée dans l\'Alertmanager de TakeCare, avec les étiquettes qui permettent au Doc de regrouper et de router. Pas encore codé.",\n corde:"L\'endpoint A2A du Guide, servi par l\'opérateur derrière une Gateway à part, la seule exposée hors du cluster, en TLS (ADR 0027) : chaque appel d\'un assistant porte son Dossard, vérifié à chaque appel contre la liste approuvée ; aucun outil d\'action ne passe par la Corde. Désactivée par défaut (rope.enabled), elle exige les NetworkPolicies. Spec 16.",\n',
  ' talkie:"The takecare command, on each team member\'s machine: it reads the cluster with their own rights and only changes files in their Git, committed on a local branch. In a cluster, it writes only the person\'s own actions, with their identity: their verdict (TakeCareVerdict) and a role\'s pause, 24 hours at most; and the training cluster it creates itself. Delivered: status, discover, review (the Intendant\'s proposals turned into Map files, and the Mécano\'s maintenances), validate, init (the install questionnaire), verdict, pause and resume, training (the training ground on your machine), completion (zsh, bash and fish completion, installed by Homebrew), and guide, to talk with the Guide through the Rope, with your own token. The training bench and the rerun of an investigation come later. Spec 13.",\n'
  ' bip:"A TakeCare add-on (ADR 0018): each alert source is converted, then pushed into TakeCare\'s Alertmanager, with the labels that let the Doc group and route. Not coded yet.",\n corde:"The Guide\'s A2A endpoint, served by the operator behind a Gateway of its own, the only one exposed outside the cluster, in TLS (ADR 0027): each assistant\'s call carries its Bib, checked at every call against the approved list; no action tool goes through the Rope. Off by default (rope.enabled), it needs NetworkPolicies. Spec 16.",\n'),
 ('text-anchor="middle">Bip · vos outils</text>',
  'text-anchor="middle">Pager · your tools</text>'),
 ('text-anchor="middle">Corde · assistants</text>',
  'text-anchor="middle">Rope · assistants</text>'),
 ('text-anchor="middle">au Guide</text>',
  'text-anchor="middle">to the Guide</text>'),
 ('<span class="c"># le banc de l\'Intendant, sur la démo</span>',
  '<span class="c"># the Intendant\'s bench, on the demo</span>'),
 ('<span class="c"># le banc du Kiné, sur un diagnostic enregistré</span>',
  '<span class="c"># the Kiné\'s bench, on a recorded diagnosis</span>'),
 ('<span class="c"># le banc du Mécano, sur le dépôt en retard</span>',
  '<span class="c"># the Mécano\'s bench, on the repository behind</span>'),
 # the deck: the cluster side of the new cards
 (' jumelles:"Le relevé de l\'Intendant, un TakeCareSurvey : l\'inventaire du cluster par les connecteurs de cluster, les agents et les connecteurs en circulation, et une passe agent. Sur Kubernetes ; le type de connecteur cloud, pour Azure, est dans l\'API et son serveur viendra plus tard. Spec 10.",',
  ' jumelles:"The Intendant\'s survey, a TakeCareSurvey: the cluster inventory through the cluster connectors, the agents and connectors in circulation, and an agent pass. On Kubernetes; the cloud connector type, for Azure, is in the API and its server comes later. Spec 10.",'),
 (' chrono:"Prévu avec le Coach, en 0.10, d\'abord sur Kubernetes. Spec 19.",', ' chrono:"Planned with the Coach, in 0.10, on Kubernetes first. Spec 19.",'),
 (' balance:"Prévue avec le Nutri, en 0.11, d\'abord sur Kubernetes : OpenCost pour le cluster, la passerelle pour le coût des agents de TakeCare. Spec 20.",',
  ' balance:"Planned with the Nutri, in 0.11, on Kubernetes first: OpenCost for the cluster, the gateway for the cost of TakeCare\'s agents. Spec 20.",'),
 (' boussole:"Les connecteurs du Guide, en lecture seule : vos runbooks par un connecteur de type knowledge, et le cluster par le connecteur kubernetes. Spec 16.",',
  ' boussole:"The Guide\'s connectors, read-only: your runbooks through a knowledge connector, and the cluster through the kubernetes connector. Spec 16.",'),
 (' moniteur:"Les connecteurs kubernetes et prometheus du Doc, en lecture seule, derrière la passerelle : l\'état du cluster, ses événements et ses métriques pendant l\'enquête. Spec 02.",',
  ' moniteur:"The Doc\'s kubernetes and prometheus connectors, read-only, behind the gateway: the cluster\'s state, its events and its metrics during the investigation. Spec 02.",'),
 (' table:"Le connecteur history : le Kiné relit les enquêtes du Doc et les maintenances du Mécano, avec vos post-mortems et vos tickets. Spec 11.",',
  ' table:"The history connector: the Kiné reads the Doc\'s investigations and the Mécano\'s maintenance runs, with your post-mortems and your tickets. Spec 11.",'),
 (' catalogues:"Le relevé sans modèle du Mécano : les images et les charts en service, les fins de support, les API retirées, les certificats, et ce que déclare votre Git. Spec 12.",',
  ' catalogues:"The Mécano\'s model-free collector: the images and charts in service, end of support, removed APIs, certificates, and what your Git declares. Spec 12.",'),
 (' releve:"Le statut d\'un TakeCareSurvey : l\'inventaire et les entrées proposées pour la Carte et, depuis la 0.9, pour la liste du matériel, avec leur résumé, posté quand elles changent. Spec 10, spec 18.",',
  ' releve:"A TakeCareSurvey\'s status: the inventory and the entries proposed for the Map and, since 0.9, for the equipment list, with their digest, posted when they change. Spec 10, spec 18.",'),
 (' trace:"Le journal de la passerelle, rendu par le Ranger : chaque appel de modèle, d\'outil ou entre agents, ce qui a été masqué, filtré ou refusé, et son coût. Spec 09.",',
  ' trace:"The gateway\'s journal, rendered by the Ranger: each model, tool or agent-to-agent call, what was masked, filtered or refused, and its cost. Spec 09.",'),
 (' observation:"Prévue avec le Psy : en 0.12, ses notes au banc, sur des grilles qu\'une personne peut vérifier ; sa relecture de la production viendra après. Spec 15.",',
  ' observation:"Planned with the Psy: in 0.12, its scores on the bench, on grids a person can check; its reading of production comes after. Spec 15.",'),
 (' bulletin:"Les constats du TakeCarePisteur, dans son statut et une ConfigMap, avec les Balises qu\'il propose ; ce qu\'il ne peut pas lire est signalé comme non vu. Spec 17.",',
  ' bulletin:"The TakeCarePisteur\'s findings, in its status and one ConfigMap, with the Markers it proposes; what it cannot read is reported as a blind spot. Spec 17.",'),
 (' score:"Prévu avec le Coach, en 0.10 : un enregistrement TakeCarePeakReview par revue de vos pics. Spec 19.",', ' score:"Planned with the Coach, in 0.10: one TakeCarePeakReview record per review of your peaks. Spec 19.",'),
 (' pesee:"Prévue avec le Nutri, en 0.11 : un enregistrement TakeCareCostReview par pesée. Spec 20.",', ' pesee:"Planned with the Nutri, in 0.11: one TakeCareCostReview record per weigh-in. Spec 20.",'),
 (' itineraire:"Une TakeCareConversation : la réponse du Guide, pas à pas sur vos runbooks, avec ses sources. Spec 16.",', ' itineraire:"A TakeCareConversation: the Guide\'s answer, step by step through your runbooks, with its sources. Spec 16.",'),
 (' ordonnance:"Le diagnostic d\'une TakeCareInvestigation : la cause probable, les pistes écartées, le niveau de confiance et les sources, publié par le connecteur de publication. Spec 02.",',
  ' ordonnance:"A TakeCareInvestigation\'s diagnosis: the likely cause, the leads ruled out, the confidence level and the sources, published through the report connector. Spec 02.",'),
 (' bilan:"Une TakeCareReview : le problème, ses récurrences et les actions correctives ; au Compagnon, un brouillon de post-mortem. Spec 11.",', ' bilan:"A TakeCareReview: the problem, its recurrences and the corrective actions; at Practitioner, a post-mortem draft. Spec 11.",'),
 (' visite:"Une TakeCareMaintenance : l\'inventaire et ses constats ; au Compagnon, le plan et ses pull requests brouillons. Spec 12.",', ' visite:"A TakeCareMaintenance: the inventory and its findings; at Practitioner, the plan and its draft pull requests. Spec 12.",'),
 (' registre:"TakeCareEquipmentList, une seule, nommée main : les serveurs MCP et les jeux d\'instructions admis, chacun épinglé aux empreintes relues. En Audit par défaut ; en Enforce, ce qui n\'y est pas n\'équipe aucun agent. L\'Intendant en propose les entrées. Spec 18, ADR 0029.",',
  ' registre:"TakeCareEquipmentList, a single one, named main: the admitted MCP servers and instruction sets, each pinned to the reviewed digests. Audit by default; under Enforce, what it does not hold equips no agent. The Intendant proposes its entries. Spec 18, ADR 0029.",'),
 (' therapie:"Prévue avec le Psy : les critères de qualité qu\'il applique, validés par vos collègues. Spec 15.",', ' therapie:"Planned with the Psy: the quality criteria it applies, validated by your colleagues. Spec 15.",'),
 (' permis:"Prévu avec le niveau Compagnon du Pisteur et ses attaques sur une copie d\'un agent : ce qu\'il a le droit d\'attaquer. Spec 17.",',
  ' permis:"Planned with the Pisteur\'s Practitioner level and its attacks on a copy of an agent: what it is allowed to attack. Spec 17.",'),
 (' kubernetes:"Les connecteurs des add-ons kubernetes (types cluster et logs) et prometheus (type metrics), en lecture seule : l\'état du cluster, ses événements, les journaux de ses pods et ses métriques. Spec 05.",',
  ' kubernetes:"The connectors of the kubernetes add-on (types cluster and logs) and the prometheus add-on (type metrics), read-only: the cluster\'s state, its events, its pods\' logs and its metrics. Spec 05.",'),
 (' azure:"Le type de connecteur cloud est dans l\'API, avec les abonnements qu\'il a le droit de lire (spec.reach) ; son serveur viendra plus tard. ADR 0018, ADR 0021.",',
  ' azure:"The cloud connector type is in the API, with the subscriptions it may read (spec.reach); its server comes later. ADR 0018, ADR 0021.",'),
 (' aws:"Prévu : le terrain s\'ajoutera au connecteur de type cloud. Pas encore codé. ADR 0018.",', ' aws:"Planned: the ground will join the cloud connector type. Not coded yet. ADR 0018.",'),
 (' gcp:"Prévu : le terrain s\'ajoutera au connecteur de type cloud. Pas encore codé. ADR 0018.",', ' gcp:"Planned: the ground will join the cloud connector type. Not coded yet. ADR 0018.",'),
 (' vsphere:"Prévu. Pas encore codé. ADR 0018."', ' vsphere:"Planned. Not coded yet. ADR 0018."'),
 # Getting started: the Talkie
 ('<p class="eyebrow">Le Talkie · la console de vos collègues</p><h2>Garder le contact avec vos agents ?</h2><p class="lead">Vos collègues les suivent et leur répondent, du camp au terrain. La démo lancée, la même commande <code>takecare</code> parle à vos agents, avec vos propres droits.</p>',
  '<p class="eyebrow">The Talkie · your colleagues\' console</p><h2>Keep in touch with your agents?</h2><p class="lead">Your colleagues follow them and answer them, from the camp to the ground. With the demo running, the same <code>takecare</code> command talks to your agents, with your own rights.</p>'),
 ('alt="Carte : ${esc(byK.talkie.nick)}"', 'alt="Card: ${esc(byK.talkie.nick)}"'),
 ('<a href="#carte-talkie">La fiche du Talkie ›</a>', '<a href="#carte-talkie">The Talkie\'s sheet ›</a>'),
 ('<span class="c"># l\'état du staff : la plateforme, chaque rôle, ses connecteurs</span>', '<span class="c"># the staff\'s state: the platform, each role, its connectors</span>'),
 ('<span class="c"># le dernier relevé de l\'Intendant</span>', '<span class="c"># the Intendant\'s newest survey</span>'),
 ('<span class="c"># ses propositions changées en fichiers de la Carte, sur une branche locale</span>', '<span class="c"># its proposals turned into Map files, on a local branch</span>'),
 ('takecare verdict investigation &lt;enquête&gt; right   <span class="c"># votre verdict sur un diagnostic du Doc</span>',
  'takecare verdict investigation &lt;run&gt; right       <span class="c"># your verdict on a diagnosis of the Doc</span>'),
 ('<span class="c"># une pause, 24 heures au plus</span>', '<span class="c"># a pause, 24 hours at most</span>'),
 ('<span class="c"># la pause levée</span>', '<span class="c"># the pause lifted</span>'),
 ('<span class="c"># converser avec le Guide, avec votre propre jeton</span>', '<span class="c"># talk with the Guide, with your own token</span>'),
 ('<p class="note">Chaque commande lit le cluster avec vos propres droits. Dans un cluster, elle n\'écrit que vos gestes, avec votre identité : un verdict, la pause d\'un rôle ; et le cluster d\'entraînement qu\'elle crée elle-même. Sur la démo, <code>takecare training verdict</code> enregistre déjà votre verdict sur le diagnostic du Doc.</p>',
  '<p class="note">Each command reads the cluster with your own rights. In a cluster, it writes only your own actions, with your identity: a verdict, a role\'s pause; and the training cluster it creates itself. On the demo, <code>takecare training verdict</code> already records your verdict on the Doc\'s diagnosis.</p>')]
