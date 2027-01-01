package home

// The API: what the dashboard shows, as JSON under /v1, and the live feed
// (/v1/stream), served by `garrison api` at api.garrison.<domain> for the front end
// at app.garrison.<domain> and for scripts and tests. Its description, OpenAPI 3,
// is made from the same table that routes it (/v1/openapi.json), so the two
// cannot drift; Swagger UI at api.garrison.<domain> reads it. Updates come as
// Server-Sent Events; everything sent is REST. Traefik's sign-in names the
// person, as for the dashboard: the sign-in's cookie holds for every name
// under the domain.

import (
	"net/http"
	"slices"
	"sort"
	"strings"

	"garrison/control-plane/internal/events"
)

// apiRoute is one route of the API, and how the description tells it.
type apiRoute struct {
	Method, Path string
	Tag, Summary string
	Params       []apiParam
	// Body is the JSON object the route takes, by field (In "body").
	Body []apiParam
	// Returns names the answer's schema: "Event", "[]Event", "stream" for
	// Server-Sent Events, "audio" for MP3, "image" for a JPEG, "websocket" for a WebSocket, or
	// "" for any JSON. A Body of one field of Type "audio" is the request's
	// whole body, a recording.
	Returns string
	handler handler
	// on says whether the route is served: a part of the dashboard that is
	// not set up (no agent service, no deployer) has none.
	on func(s *Server) bool
}

type apiParam struct{ Name, In, Type, Desc string }

// feedParams are the feed's filters, which the list and the stream take.
var feedParams = []apiParam{
	{"ns", "query", "string", "only this unit's events"},
	{"view", "query", "string", "changes, deploys, agents, lessons or problems"},
	{"q", "query", "string", "only events with this text in their title, person, agent or repo"},
	{"after", "query", "integer", "only events after this ID"},
}

// secretParams name a secret: its unit and name.
var secretParams = []apiParam{
	{"ns", "path", "string", "the unit"},
	{"name", "path", "string", "the secret's name"},
}

// providerParams name an LLM provider.
var providerParams = []apiParam{{"name", "path", "string", "the provider, e.g. openrouter"}}

// changeParams name a change: its unit, repo and number.
var changeParams = []apiParam{
	{"ns", "path", "string", "the change's unit"},
	{"repo", "path", "string", "its repo"},
	{"n", "path", "integer", "its number"},
}

func (s *Server) apiRoutes() []apiRoute {
	always := func(*Server) bool { return true }
	hasChanges := func(s *Server) bool { return s.Changes != nil }
	hasUnits := func(s *Server) bool { return s.Units != nil }
	hasPeople := func(s *Server) bool { return s.People != nil && s.Invites != nil }
	hasSecrets := func(s *Server) bool { return s.Secrets != nil }
	hasTokens := func(s *Server) bool { return s.Tokens != nil }
	hasBuilds := func(s *Server) bool { return s.Builds != nil }
	hasModels := func(s *Server) bool { return s.Providers != nil && s.Secrets != nil }
	hasMachine := func(s *Server) bool { return s.Machine != nil }
	hasDomains := func(s *Server) bool { return s.Domains != nil && s.Apps != nil }
	hasPush := func(s *Server) bool { return s.Push != nil }
	hasChats := func(s *Server) bool { return s.Chats != nil && s.ChatAgents != nil }
	return []apiRoute{
		{Method: "GET", Path: "/v1/me", Tag: "people", Summary: "Who is signed in, and what they see: root admin, their units and repos", Returns: "Me", handler: s.apiMe, on: always},
		{Method: "GET", Path: "/v1/push", Tag: "inbox", Summary: "The person's devices that are told of what is new in the inbox, and the key a browser subscribes with (Web Push)", Returns: "",
			handler: s.apiPush, on: hasPush},
		{Method: "POST", Path: "/v1/push", Tag: "inbox", Summary: "Tell the person on this browser, with the subscription it gave; again with the same one to change what of", Returns: "",
			Body: []apiParam{{"endpoint", "body", "string", "the push service's address for the browser"}, {"p256dh", "body", "string", "the browser's public key, base64url"}, {"auth", "body", "string", "its secret, base64url"},
				{"name", "body", "string", "the device, as the person knows it"}, {"kinds", "body", "array", "what of: waits (questions, changes), done (an agent wrote), alerts (alerts, failed deploys)"}},
			handler: s.apiPushKeep, on: hasPush},
		{Method: "DELETE", Path: "/v1/push/{id}", Tag: "inbox", Summary: "Tell the person no more on that device of theirs", Returns: "",
			Params: []apiParam{{"id", "path", "string", "the device's ID"}}, handler: s.apiPushDrop, on: hasPush},
		{Method: "POST", Path: "/v1/push/{id}/try", Tag: "inbox", Summary: "Send a message to that device of the person's now, to see that it arrives", Returns: "",
			Params: []apiParam{{"id", "path", "string", "the device's ID"}}, handler: s.apiPushTry, on: hasPush},
		{Method: "GET", Path: "/v1/events", Tag: "feed", Summary: "The feed's events the person may see, newest first", Returns: "[]Event",
			Params:  append(slices.Clone(feedParams), apiParam{"before", "query", "integer", "only events before this ID: the next page"}, apiParam{"limit", "query", "integer", "at most this many, up to 500; 100 by default"}),
			handler: s.apiList, on: always},
		{Method: "GET", Path: "/v1/events/{id}", Tag: "feed", Summary: "One event and its thread: its pull request's and commits' events, a routine's calls", Returns: "",
			Params: []apiParam{{"id", "path", "integer", "the event's ID"}}, handler: s.apiEvent, on: always},
		{Method: "GET", Path: "/v1/stream", Tag: "feed", Summary: "The live feed: each new event the person may see, as it is recorded, as Server-Sent Events (event: event, id: its ID, data: the event as JSON; event: reset when too many came at once). Starts after `after`, Last-Event-ID or now; ends after 15 minutes, and EventSource connects again",
			Returns: "stream", Params: feedParams, handler: s.stream, on: always},
		{Method: "GET", Path: "/v1/running", Tag: "agents", Summary: "The agents working now that the person may see", Returns: "",
			handler: s.apiRunning, on: func(s *Server) bool { return s.Running != nil }},
		{Method: "GET", Path: "/v1/runs/{id}", Tag: "agents", Summary: "One agent's turn step by step: thinking, what it said, each tool call with its result, its tokens and model", Returns: "",
			Params: []apiParam{{"id", "path", "integer", "the turn's ID"}}, handler: s.apiTrace, on: func(s *Server) bool { return s.Traces != nil }},
		{Method: "POST", Path: "/v1/runs/{id}/eval", Tag: "agents", Summary: "Make the turn an eval: propose it as a case, as the person, with the tools' real answers and the chat before, to the unit's own evals.yaml (garrison's turns: the agent's, in garrison/config). Answers the change; what must hold of the turn is written in it", Returns: "",
			Params: []apiParam{{"id", "path", "integer", "the turn's ID"}}, handler: s.apiMakeEval, on: func(s *Server) bool { return s.Traces != nil && s.Evals != nil }},
		{Method: "GET", Path: "/v1/inbox", Tag: "inbox", Summary: "Everything waiting for the person: questions agents asked them, changes theirs to approve or merge (or their own, waiting), and what is broken in their units", Returns: "Inbox",
			handler: s.apiInbox, on: always},
		{Method: "GET", Path: "/v1/changes/{ns}/{repo}/{n}", Tag: "changes", Summary: "One change (a pull request) as the person sees it: its files, approvals, checks, and whether it is theirs or approved by them", Returns: "Change",
			Params: changeParams, handler: s.apiChange, on: hasChanges},
		{Method: "GET", Path: "/v1/changes/{ns}/{repo}/{n}/diff", Tag: "changes", Summary: "What the change does, file by file and line by line (at most 3000 lines; a file past that is marked cut)", Returns: "Diff",
			Params: changeParams, handler: s.apiChangeDiff, on: hasChanges},
		{Method: "POST", Path: "/v1/changes/{ns}/{repo}/{n}/approve", Tag: "changes", Summary: "Approve the change as the person; the Git server decides whether they may. Answers the change as it is then", Returns: "Change",
			Params: changeParams, handler: s.apiAct("approve"), on: hasChanges},
		{Method: "POST", Path: "/v1/changes/{ns}/{repo}/{n}/merge", Tag: "changes", Summary: "Merge the change as the person, once it has its approvals and checks; while only its build still runs, it is merged as soon as that passed (auto)", Returns: "Change",
			Params: changeParams, handler: s.apiAct("merge"), on: hasChanges},
		{Method: "POST", Path: "/v1/changes/{ns}/{repo}/{n}/approve-and-merge", Tag: "changes", Summary: "Approve the change and merge it once the checks the approval starts have passed (up to 40 seconds)", Returns: "Change",
			Params: changeParams, handler: s.apiAct("approve-and-merge"), on: hasChanges},
		{Method: "POST", Path: "/v1/changes/{ns}/{repo}/{n}/hold", Tag: "changes", Summary: "Do not merge the change by itself any more, which a push to refs/for/main or a merge during its build asked for", Returns: "Change",
			Params: changeParams, handler: s.apiAct("hold"), on: hasChanges},
		{Method: "GET", Path: "/v1/apps", Tag: "apps", Summary: "The apps the person may see, their environments and whether they run; snapshot says whether they may take one", Returns: "",
			handler: s.apiApps, on: func(s *Server) bool { return s.Apps != nil }},
		{Method: "POST", Path: "/v1/apps/{unit}/{stack}/snapshot", Tag: "apps", Summary: "Take a snapshot of an environment's data now, for the unit's people and root admins; message says what was done", Returns: "",
			Params:  []apiParam{{"unit", "path", "string", "the app's unit"}, {"stack", "path", "string", "the environment's stack, as /v1/apps names it"}},
			handler: s.apiSnapshot, on: func(s *Server) bool { return s.Apps != nil && s.Snapshots != nil }},
		{Method: "GET", Path: "/v1/apps/{unit}/{stack}/vms/{vm}/screen", Tag: "apps", Summary: "A VM's screen: a WebSocket (subprotocol plain.kubevirt.io) carrying its VNC, for the unit's people and root admins, from Garrison's front end",
			Returns: "websocket", Params: []apiParam{{"unit", "path", "string", "the app's unit"}, {"stack", "path", "string", "the environment's stack, as /v1/apps names it"}, {"vm", "path", "string", "the VM, as /v1/apps lists it"}},
			handler: s.apiVMScreen, on: func(s *Server) bool { return s.Screens != nil && s.Apps != nil }},
		{Method: "GET", Path: "/v1/apps/{unit}/{stack}/vms/{vm}/console", Tag: "apps", Summary: "A VM's serial console: a WebSocket (subprotocol plain.kubevirt.io) carrying its bytes, for the unit's people and root admins, from Garrison's front end",
			Returns: "websocket", Params: []apiParam{{"unit", "path", "string", "the app's unit"}, {"stack", "path", "string", "the environment's stack, as /v1/apps names it"}, {"vm", "path", "string", "the VM, as /v1/apps lists it"}},
			handler: s.apiVMConsole, on: func(s *Server) bool { return s.Screens != nil && s.Apps != nil }},
		{Method: "POST", Path: "/v1/apps/{unit}/{stack}/vms/{vm}/{action}", Tag: "apps", Summary: "Start, stop or restart a VM, for the unit's people and root admins; one stopped stays stopped across deploys until started; message says what was done",
			Returns: "", Params: []apiParam{{"unit", "path", "string", "the app's unit"}, {"stack", "path", "string", "the environment's stack, as /v1/apps names it"}, {"vm", "path", "string", "the VM, as /v1/apps lists it"}, {"action", "path", "string", "start, stop or restart"}},
			handler: s.apiVMAction, on: func(s *Server) bool { return s.Screens != nil && s.Apps != nil }},
		{Method: "POST", Path: "/v1/apps/{unit}/{stack}/links", Tag: "apps", Summary: "Make a link that opens the app for whoever has it, without an account, for the unit's people and root admins: a guest of this app only, until the link ends or is taken back. The link is answered once", Returns: "",
			Params:  []apiParam{{"unit", "path", "string", "the app's unit"}, {"stack", "path", "string", "the environment's stack, as /v1/apps names it"}},
			Body:    []apiParam{{"days", "body", "integer", "how long it works, 1 to 90 days; 7 if left out"}, {"file", "body", "string", "of a file browser: the one file of the unit's library the link opens, and nothing else, e.g. videos/strawberries.mp4"}},
			handler: s.apiShare, on: func(s *Server) bool { return s.Links != nil && s.Apps != nil }},
		{Method: "DELETE", Path: "/v1/apps/links/{id}", Tag: "apps", Summary: "Take a link back, for the people of its unit and root admins: it and its guests are turned away within seconds", Returns: "",
			Params: []apiParam{{"id", "path", "integer", "the link's ID, as /v1/apps lists it"}}, handler: s.apiUnshare, on: func(s *Server) bool { return s.Links != nil && s.Apps != nil }},
		{Method: "GET", Path: "/v1/domains", Tag: "apps", Summary: "The units' own domains the person may see: what each stands for (app; the whole unit without), whether its DNS records lead here (state right, missing, elsewhere, unknown or refused, with detail in words), the records to set, and whether its apps answer there (live); units are those the person may propose one for", Returns: "",
			handler: s.apiDomains, on: hasDomains},
		{Method: "POST", Path: "/v1/domains", Tag: "apps", Summary: "Propose a domain of the unit's own for one of its apps or for all of it, for the unit's people and root admins, as a change in the unit's config for a person to approve; answers its number", Returns: "",
			Body: []apiParam{{"unit", "body", "string", "the unit"}, {"domain", "body", "string", "the domain, e.g. freshdry.example"}, {"app", "body", "string", "the app it stands for; empty for the whole unit"}}, handler: s.apiProposeDomain, on: hasDomains},
		{Method: "DELETE", Path: "/v1/domains/{unit}/{domain}", Tag: "apps", Summary: "Propose to give a unit's domain up, as a change in the unit's config; answers its number", Returns: "",
			Params: []apiParam{{"unit", "path", "string", "the unit"}, {"domain", "path", "string", "the domain"}}, handler: s.apiProposeDomain, on: hasDomains},
		{Method: "GET", Path: "/v1/storage", Tag: "storage", Summary: "Where data is: each machine's ZFS pools with their drives (model, kind nvme, ssd, hdd or file, an NVMe's PCIe link), use and health, and the volumes and shares of the person's units (every unit's for a root admin), each with its machine and pool; for root admins also spares, the disks nothing uses", Returns: "",
			handler: s.apiStorage, on: func(s *Server) bool { return s.Storage != nil }},
		{Method: "POST", Path: "/v1/storage/pools", Tag: "storage", Summary: "Propose a ZFS pool on disks of one machine that nothing uses, for root admins, as a change (its number in garrison/config) to merge", Returns: "",
			Body: []apiParam{{"machine", "body", "string", "the disks' machine"}, {"disks", "body", "array", "the disks' ids, as /v1/storage's spares have them"}, {"layout", "body", "string", "empty for one disk, or mirror, raidz1 or raidz2"},
				{"name", "body", "string", "the pool's name; suggested from its disks if empty"}, {"erase", "body", "array", "the ids of those disks that hold something, agreed to be erased"}},
			handler: s.apiNewPool, on: func(s *Server) bool { return s.Storage != nil && s.NewPool != nil }},
		{Method: "GET", Path: "/v1/machine", Tag: "storage", Summary: "The main machine's own system, for root admins: what it runs and, where that is Talos, the versions it may go to, the one asked for later and the last update with how it went", Returns: "",
			handler: s.apiMachine, on: hasMachine},
		{Method: "POST", Path: "/v1/machine/update", Tag: "storage", Summary: "Propose an update of the machine's Talos as a change (its number in garrison/config) for a root admin to merge", Returns: "",
			Body:    []apiParam{{"version", "body", "string", "one of the offered versions, e.g. v1.15.1"}, {"at", "body", "string", "the earliest moment, as 2027-01-02T03:00:00Z; at once if empty"}},
			handler: s.apiUpdateMachine, on: hasMachine},
		{Method: "GET", Path: "/v1/units", Tag: "units", Summary: "The person's units, as unit.md lists them (markdown, and html with every text escaped)", Returns: "Unit",
			handler: s.apiUnit, on: hasUnits},
		{Method: "GET", Path: "/v1/units/{unit}", Tag: "units", Summary: "A unit as it is now (its unit.md, as the person may see it), and who decides on its changes: agents or people", Returns: "Unit",
			Params: []apiParam{{"unit", "path", "string", "the unit"}}, handler: s.apiUnit, on: hasUnits},
		{Method: "POST", Path: "/v1/units/{unit}/decide", Tag: "units", Summary: "Switch who decides, for the unit's admins: people at once (done), agents as a change to approve (change, its number in the unit's config)", Returns: "",
			Params: []apiParam{{"unit", "path", "string", "the unit"}}, Body: []apiParam{{"decide", "body", "string", "agents or people"}},
			handler: s.apiDecide, on: func(s *Server) bool { return s.Units != nil && s.Autonomy != nil }},
		{Method: "GET", Path: "/v1/agents", Tag: "agents", Summary: "What the agents did, turn by turn, by agent: each agent's latest five turns (more says there are others), or one agent's last hundred", Returns: "",
			Params: []apiParam{{"agent", "query", "string", "only this agent, unit/name"}}, handler: s.apiAgents, on: func(s *Server) bool { return s.Traces != nil }},
		{Method: "GET", Path: "/v1/people", Tag: "people", Summary: "Everyone who signs in (for root admins), the units the person may invite into, and the open links they see", Returns: "",
			handler: s.apiPeople, on: hasPeople},
		{Method: "POST", Path: "/v1/invites", Tag: "people", Summary: "Make a link for a new person, into a unit with a role if it names one; the link is answered once, for the person to send by hand", Returns: "Link",
			Body:    []apiParam{{"unit", "body", "string", "the unit, or empty for none (root admins)"}, {"role", "body", "string", "admin or member, with a unit"}, {"note", "body", "string", "whom it is for"}},
			handler: s.apiInvite, on: hasPeople},
		{Method: "DELETE", Path: "/v1/invites/{id}", Tag: "people", Summary: "Make an open link stop working: the person's own, their units', or any for a root admin", Returns: "",
			Params: []apiParam{{"id", "path", "integer", "the link's ID, as /v1/people lists it"}}, handler: s.apiRevoke, on: hasPeople},
		{Method: "POST", Path: "/v1/people/{username}/reset", Tag: "people", Summary: "Make a link for someone to set a new password, for root admins; answered once", Returns: "Link",
			Params: []apiParam{{"username", "path", "string", "whose"}}, handler: s.apiReset, on: hasPeople},
		{Method: "GET", Path: "/v1/changes/{ns}/{repo}/{n}/builds", Tag: "changes", Summary: "The builds of the change's head commit (.garrison/build.yaml), newest first, with their steps", Returns: "",
			Params: changeParams, handler: s.apiChangeBuilds, on: hasBuilds},
		{Method: "GET", Path: "/v1/builds/{ns}/{repo}/{id}", Tag: "changes", Summary: "One build of a repo, its steps and its log (the last 256 KiB)", Returns: "",
			Params: []apiParam{{"ns", "path", "string", "the unit"}, {"repo", "path", "string", "the repo"}, {"id", "path", "integer", "the build's ID"}}, handler: s.apiBuild, on: hasBuilds},
		{Method: "GET", Path: "/v1/builds/{ns}/{repo}/{id}/stream", Tag: "changes", Summary: "A build as it runs, as Server-Sent Events: log (more output; data: a JSON string; id: the log's length so far), build (its state and steps changed; data: the build), end (it is over). Starts at the log's byte `from` (the log_size of GET /v1/builds/...) or Last-Event-ID",
			Returns: "stream", Params: []apiParam{{"ns", "path", "string", "the unit"}, {"repo", "path", "string", "the repo"}, {"id", "path", "integer", "the build's ID"}, {"from", "query", "integer", "the log's byte to start at"}}, handler: s.apiBuildStream, on: hasBuilds},
		{Method: "GET", Path: "/v1/tokens", Tag: "people", Summary: "The person's own tokens for git over HTTPS, without their secrets, and how to clone with one", Returns: "",
			handler: s.apiTokens, on: hasTokens},
		{Method: "POST", Path: "/v1/tokens", Tag: "people", Summary: "Make the person a token for git over HTTPS; its secret is in this answer only. days ends it; repos makes it one for a program: it reads those alone and proposes changes to them, which a person merges", Returns: "",
			Body: []apiParam{{"name", "body", "string", "what it is for, e.g. laptop"}}, handler: s.apiMakeToken, on: hasTokens},
		{Method: "DELETE", Path: "/v1/tokens/{id}", Tag: "people", Summary: "Delete one of the person's tokens: git stops taking it at once", Returns: "",
			Params: []apiParam{{"id", "path", "integer", "the token's ID, as /v1/tokens lists it"}}, handler: s.apiDeleteToken, on: hasTokens},
		{Method: "GET", Path: "/v1/secrets", Tag: "secrets", Summary: "The units whose secrets the person manages, and the names of one's secrets (the first, or ns): values are never read back", Returns: "",
			Params: []apiParam{{"ns", "query", "string", "the unit"}}, handler: s.apiSecrets, on: hasSecrets},
		{Method: "PUT", Path: "/v1/secrets/{ns}/{name}", Tag: "secrets", Summary: "Set a secret, encrypted into the unit's config; apps that use it get it as they redeploy", Returns: "",
			Params: secretParams, Body: []apiParam{{"value", "body", "string", "its value"}}, handler: s.apiSecret("set"), on: hasSecrets},
		{Method: "DELETE", Path: "/v1/secrets/{ns}/{name}", Tag: "secrets", Summary: "Delete a secret", Returns: "",
			Params: secretParams, handler: s.apiSecret("delete"), on: hasSecrets},
		{Method: "POST", Path: "/v1/secrets/{ns}/logins", Tag: "secrets", Summary: "Set a site's login (secret login-<login>), which the gateway's browser types in for the agents logins.yaml names", Returns: "",
			Params:  []apiParam{{"ns", "path", "string", "the unit"}},
			Body:    []apiParam{{"login", "body", "string", "its name"}, {"site", "body", "string", "the site's address"}, {"username", "body", "string", ""}, {"password", "body", "string", ""}},
			handler: s.apiSecret("login"), on: hasSecrets},
		{Method: "POST", Path: "/v1/secrets/{ns}/apikeys", Tag: "secrets", Summary: "Set a service's API key (secret apikey-<key>), which the agent service adds to the requests of the agents apikeys.yaml names", Returns: "",
			Params:  []apiParam{{"ns", "path", "string", "the unit"}},
			Body:    []apiParam{{"key", "body", "string", "its name"}, {"site", "body", "string", "the service's address"}, {"header", "body", "string", "the header it goes in"}, {"value", "body", "string", "the key"}},
			handler: s.apiSecret("apikey"), on: hasSecrets},
		{Method: "GET", Path: "/v1/models", Tag: "models", Summary: "The LLM providers, the models offered and turned on, the default and each agent's, for root admins", Returns: "",
			handler: s.apiModels, on: hasModels},
		{Method: "POST", Path: "/v1/models/providers", Tag: "models", Summary: "Add a provider with its key: the key is stored, and providers.yaml proposed as a change (its number)", Returns: "",
			Body:    []apiParam{{"name", "body", "string", "e.g. openrouter"}, {"url", "body", "string", "its OpenAI-style API"}, {"key", "body", "string", "the API key"}, {"include", "body", "array", "which of its models to offer, as patterns"}},
			handler: s.apiModelsDo("add"), on: hasModels},
		{Method: "PUT", Path: "/v1/models/providers/{name}/key", Tag: "models", Summary: "Set a provider's key; the agents use it within a minute", Returns: "",
			Params: providerParams, Body: []apiParam{{"key", "body", "string", "the API key"}}, handler: s.apiModelsDo("key"), on: hasModels},
		{Method: "DELETE", Path: "/v1/models/providers/{name}/key", Tag: "models", Summary: "Delete a provider's key", Returns: "",
			Params: providerParams, handler: s.apiModelsDo("delete"), on: hasModels},
		{Method: "POST", Path: "/v1/models/choice", Tag: "models", Summary: "Propose the default model and each agent's, in one change (its number) for a root admin to review", Returns: "",
			Body:    []apiParam{{"default", "body", "string", "<provider>/<model>"}, {"agents", "body", "object", "agent name: <provider>/<model>, or empty for the default"}, {"sees", "body", "string", "the model that looks at pictures people send in a chat, <provider>/<model>, or empty for none; left out: as it is"}},
			handler: s.apiModelsDo("choose"), on: hasModels},
		{Method: "GET", Path: "/v1/chats/agents", Tag: "chats", Summary: "The agents the person may talk to in a unit (its specialists); without unit, the Garrison-wide ones (the commander, beside every page)", Returns: "",
			Params: []apiParam{{"unit", "query", "string", "the unit"}}, handler: s.apiChatAgents, on: hasChats},
		{Method: "GET", Path: "/v1/chats", Tag: "chats", Summary: "The person's chats with agents, the latest first: private, only theirs", Returns: "",
			Params: []apiParam{{"agent", "query", "string", "only those with this agent, unit/name"}}, handler: s.apiChats, on: hasChats},
		{Method: "POST", Path: "/v1/chats", Tag: "chats", Summary: "Start a chat with an agent the person may talk to", Returns: "",
			Body: []apiParam{{"agent", "body", "string", "<unit>/<agent>, as /v1/chats/agents names it"}}, handler: s.apiNewChat, on: hasChats},
		{Method: "GET", Path: "/v1/chats/{id}", Tag: "chats", Summary: "A chat and its messages, the agent's with the steps it took; what the agent wrote counts as read then", Returns: "",
			Params: append(slices.Clone(chatParams), apiParam{"peek", "query", "string", "1: it does not count as read"}), handler: s.apiChat, on: hasChats},
		{Method: "POST", Path: "/v1/chats/{id}/messages", Tag: "chats", Summary: "Say something in the chat: the agent answers as the person, and its answer streams back as Server-Sent Events (step: what it does; text: a piece of its answer; retract: drop the text so far, it was a step; done: the stored answer; failed). The turn goes on, and is stored, if the caller goes; 409 while it still answers",
			Returns: "stream", Params: chatParams, Body: []apiParam{{"text", "body", "string", "what the person says"}, {"pictures", "body", "array", "up to 6 pictures, JPEG or PNG, each in base64; text may then be empty"}}, handler: s.apiChatSay, on: hasChats},
		{Method: "GET", Path: "/v1/chats/{id}/pictures/{picture}", Tag: "chats", Summary: "A picture the person sent in the chat, as JPEG, without what the camera wrote into it", Returns: "image",
			Params: append(slices.Clone(chatParams), apiParam{"picture", "path", "string", "its id, as the messages name it"}), handler: s.apiChatPicture, on: hasChats},
		{Method: "GET", Path: "/v1/chats/{id}/turn", Tag: "chats", Summary: "The agent's turn running in the chat, from its start, as POST .../messages streams it; 204 when it is not answering",
			Returns: "stream", Params: chatParams, handler: s.apiChatTurn, on: hasChats},
		{Method: "POST", Path: "/v1/speech", Tag: "voice", Summary: "Speak a text aloud with the installation's text-to-speech service (TTS_URL), as MP3: an agent's answer read to the person. Markdown is read as plain text, code blocks are left out", Returns: "audio",
			Body:    []apiParam{{"text", "body", "string", "what to say, at most 4000 characters"}, {"voice", "body", "string", "a voice of the service; its default if empty"}},
			handler: s.apiSpeech, on: func(s *Server) bool { return s.Voice != nil && s.Voice.TTS != "" }},
		{Method: "POST", Path: "/v1/transcribe", Tag: "voice", Summary: "Write down what a recording says, with the installation's speech-to-text service (STT_URL, a Whisper ASR web service): what the person said to an agent", Returns: "Transcript",
			Params:  []apiParam{{"language", "query", "string", "the language spoken, e.g. en or de; found by itself if empty"}},
			Body:    []apiParam{{"audio", "body", "audio", "the recording, as the browser makes it (WebM, Ogg, MP4, WAV), at most 10 MB"}},
			handler: s.apiTranscribe, on: func(s *Server) bool { return s.Voice != nil && s.Voice.STT != "" }},
	}
}

// chatParams name a chat.
var chatParams = []apiParam{{"id", "path", "integer", "the chat's ID"}}

// me is what /v1/me answers.
type me struct {
	Person string   `json:"person"`
	Root   bool     `json:"root"`  // a root admin: sees everything
	Units  []string `json:"units"` // they are a member of
	Repos  []string `json:"repos"` // unit/repo they may read
	// Speech and Transcribe say whether /v1/speech and /v1/transcribe are
	// served: the chats offer to read answers aloud and to talk.
	Speech     bool `json:"speech"`
	Transcribe bool `json:"transcribe"`
}

func (s *Server) apiMe(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	m := me{Person: v.Person, Root: v.All, Units: []string{}, Repos: []string{},
		Speech: s.Voice != nil && s.Voice.TTS != "", Transcribe: s.Voice != nil && s.Voice.STT != ""}
	for u, ok := range v.Members {
		if ok {
			m.Units = append(m.Units, u)
		}
	}
	for rp, ok := range v.Repos {
		if ok {
			m.Repos = append(m.Repos, rp)
		}
	}
	sort.Strings(m.Units)
	sort.Strings(m.Repos)
	writeJSON(w, m)
}

// APIHandler serves the API. Origins are the front ends that may call it
// from a browser with the person's sign-in (CORS), e.g. https://app.garrison.<domain>.
func (s *Server) APIHandler(origins ...string) http.Handler {
	mux := http.NewServeMux()
	for _, rt := range s.apiRoutes() {
		if rt.on(s) {
			mux.Handle(rt.Method+" "+rt.Path, s.signedInOr(rt.handler, s.apiFirstVisit))
		}
	}
	mux.HandleFunc("GET /v1/openapi.json", func(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.openAPI()) })
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	return cors(origins, mux)
}

// apiFirstVisit answers someone whose account in the Git server is not
// made yet: the front end sends them to the dashboard, whose first visit's
// page waits for it.
func (s *Server) apiFirstVisit(w http.ResponseWriter, r *http.Request, who string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusForbidden)
	writeJSON(w, map[string]string{"error": "Welcome, " + who + ": your account is being made, which takes up to a minute; https://garrison." + s.Domain + "/ shows when it is there.",
		"first_visit": "https://garrison." + s.Domain + "/"})
}

// cors lets the browser call the API from origins only, with the person's
// cookies; a preflight is answered here, before the sign-in.
func cors(origins []string, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// A browser names the page that sends; a page of any other site
		// (an app under the same domain too) may not act for the person.
		// Scripts send no Origin.
		if o := r.Header.Get("Origin"); o != "" && r.Method != http.MethodGet && r.Method != http.MethodOptions && !slices.Contains(origins, o) {
			apiError(w, http.StatusForbidden, "only Garrison's own front end may act from a browser")
			return
		}
		if o := r.Header.Get("Origin"); o != "" && slices.Contains(origins, o) {
			h := w.Header()
			h.Set("Access-Control-Allow-Origin", o)
			h.Set("Access-Control-Allow-Credentials", "true")
			h.Add("Vary", "Origin")
			if r.Method == http.MethodOptions {
				h.Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE")
				h.Set("Access-Control-Allow-Headers", "Content-Type, Last-Event-ID")
				h.Set("Access-Control-Max-Age", "600")
				w.WriteHeader(http.StatusNoContent)
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

// openAPI describes the routes served, as OpenAPI 3.0.
func (s *Server) openAPI() map[string]any {
	ref := func(name string) map[string]any { return map[string]any{"$ref": "#/components/schemas/" + name} }
	paths := map[string]any{}
	for _, rt := range s.apiRoutes() {
		if !rt.on(s) {
			continue
		}
		var params []any
		for _, p := range rt.Params {
			params = append(params, map[string]any{"name": p.Name, "in": p.In, "required": p.In == "path", "description": p.Desc, "schema": map[string]any{"type": p.Type}})
		}
		var content map[string]any
		switch {
		case rt.Returns == "stream":
			content = map[string]any{"text/event-stream": map[string]any{"schema": map[string]any{"type": "string"}}}
		case rt.Returns == "websocket":
			content = nil
		case rt.Returns == "image":
			content = map[string]any{"image/jpeg": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}
		case rt.Returns == "audio":
			content = map[string]any{"audio/mpeg": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}
		case strings.HasPrefix(rt.Returns, "[]"):
			content = map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/" + rt.Returns[2:]}}}}
		case rt.Returns != "":
			content = map[string]any{"application/json": map[string]any{"schema": map[string]any{"$ref": "#/components/schemas/" + rt.Returns}}}
		default:
			content = map[string]any{"application/json": map[string]any{"schema": map[string]any{"type": "object"}}}
		}
		op := map[string]any{"tags": []string{rt.Tag}, "summary": rt.Summary,
			"responses": map[string]any{
				"200": map[string]any{"description": "OK", "content": content},
				"401": map[string]any{"description": "not signed in"},
			}}
		if rt.Returns == "websocket" {
			op["responses"] = map[string]any{"101": map[string]any{"description": "the WebSocket is open"}, "401": map[string]any{"description": "not signed in"}}
		}
		if rt.Method != "GET" {
			refused := func(why string) map[string]any {
				return map[string]any{"description": why + ": error says why in plain words", "content": map[string]any{"application/json": map[string]any{"schema": ref("Error")}}}
			}
			rs := op["responses"].(map[string]any)
			rs["400"], rs["403"] = refused("what cannot be, e.g. a name that cannot be a secret's"), refused("not the person's to do")
			if strings.HasPrefix(rt.Path, "/v1/changes/") {
				rs["409"] = refused("refused, e.g. not theirs to approve or checks missing")
			}
		}
		if len(rt.Body) == 1 && rt.Body[0].Type == "audio" {
			op["requestBody"] = map[string]any{"required": true, "description": rt.Body[0].Desc, "content": map[string]any{"audio/*": map[string]any{
				"schema": map[string]any{"type": "string", "format": "binary"}}}}
		} else if len(rt.Body) > 0 {
			props := map[string]any{}
			for _, b := range rt.Body {
				p := map[string]any{"type": b.Type, "description": b.Desc}
				if b.Type == "array" {
					p["items"] = map[string]any{"type": "string"}
				}
				props[b.Name] = p
			}
			op["requestBody"] = map[string]any{"required": true, "content": map[string]any{"application/json": map[string]any{
				"schema": map[string]any{"type": "object", "properties": props}}}}
		}
		if len(params) > 0 {
			op["parameters"] = params
		}
		item, _ := paths[rt.Path].(map[string]any)
		if item == nil {
			item = map[string]any{}
			paths[rt.Path] = item
		}
		item[strings.ToLower(rt.Method)] = op
	}
	str := map[string]any{"type": "string"}
	integer := map[string]any{"type": "integer"}
	when := map[string]any{"type": "string", "format": "date-time"}
	boolean := map[string]any{"type": "boolean"}
	return map[string]any{
		"openapi": "3.0.3",
		"info": map[string]any{"title": "Garrison", "version": "1",
			"description": "What Garrison's dashboard shows, for its front end, scripts and tests. Each person sees only what they may: the sign-in names them. Updates come live from /v1/stream (Server-Sent Events); everything sent is REST."},
		"servers": []any{map[string]any{"url": "https://api.garrison." + s.Domain}},
		"paths":   paths,
		"components": map[string]any{"schemas": map[string]any{
			"Event": map[string]any{"type": "object", "description": "One entry of the feed. Events never change: a new status is a new event.", "properties": map[string]any{
				"id": integer, "at": when, "updated": when, "source": str, "kind": str, "status": str, "unit": str, "repo": str, "audience": str,
				"actor": str, "agent": str, "started_by": str, "title": str, "detail": str, "link": str, "commit": str, "pr": integer, "key": str}},
			"Me": map[string]any{"type": "object", "properties": map[string]any{
				"person": str, "root": map[string]any{"type": "boolean"},
				"units": map[string]any{"type": "array", "items": str}, "repos": map[string]any{"type": "array", "items": str}}},
			"Inbox": map[string]any{"type": "object", "properties": map[string]any{
				"questions": map[string]any{"type": "array", "items": ref("Event")},
				"changes":   map[string]any{"type": "array", "items": ref("Change")},
				"broken":    map[string]any{"type": "array", "items": ref("Event")}}},
			"Change": map[string]any{"type": "object", "description": "A change: a pull request, as the person sees it", "properties": map[string]any{
				"unit": str, "repo": str, "number": integer, "title": str, "body": str, "author": str, "base": str, "url": str, "created": when,
				"files":     map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"path": str, "status": str, "what": str}}},
				"approvals": map[string]any{"type": "array", "items": str},
				"checks":    map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"name": str, "state": str, "detail": str}}},
				"merged":    boolean, "closed": boolean, "no_approval": boolean, "mine": boolean, "approved": boolean}},
			"Diff": map[string]any{"type": "object", "description": "What a change does, file by file", "properties": map[string]any{
				"files": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
					"path": str, "old_path": str, "status": str, "binary": boolean, "added": integer, "removed": integer, "cut": boolean,
					"hunks": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
						"header": str,
						"lines": map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{
							"kind": map[string]any{"type": "string", "enum": []string{"add", "del", "same"}}, "old": integer, "new": integer, "text": str}}}}}}}}}}},
			"Error": map[string]any{"type": "object", "properties": map[string]any{"error": str}},
			"Transcript": map[string]any{"type": "object", "description": "What a recording says", "properties": map[string]any{
				"text": str, "language": map[string]any{"type": "string", "description": "the language heard, e.g. en"}}},
			"Unit": map[string]any{"type": "object", "description": "A unit as it is now, or the person's units", "properties": map[string]any{
				"unit": str, "markdown": str, "html": str, "decide": str, "may_decide": boolean}},
			"Link": map[string]any{"type": "object", "description": "A link just made, shown once: the person sends it by hand", "properties": map[string]any{
				"link": str, "for": str}},
		}},
	}
}
