package hostlayout

// production is the release column of the table. It is in every build,
// because the dev build's refusals name production paths.
var production = Layout{
	LibDir:             "/usr/lib/ataniq",
	ConfigDir:          "/etc/ataniq",
	ManagedConfig:      "/etc/ataniq/managed.json",
	RecordPath:         "/etc/ataniq/managed-activation.json",
	RecordSigPath:      "/etc/ataniq/managed-activation.json.sig",
	RecordSignersPath:  "/etc/ataniq/activation-signers",
	ProductionPinsPath: "",
	SeatPins:           "/etc/ataniq/seat-pins",
	Desks:              "/etc/ataniq/desks",
	RosterAnchor:       "/etc/ataniq/roster-anchor",
	Ceilings:           "/etc/ataniq/ceilings",
	RosterDeny:         "/etc/ataniq/roster-deny",
	LauncherDigests:    "/etc/ataniq/launcher/digests",
	LauncherInstances:  "/etc/ataniq/launcher/instances",
	LauncherProjects:   "/etc/ataniq/launcher/projects",
	LauncherState:      "/var/lib/ataniq-launcher",
	LauncherRun:        "/run/ataniq-launcher",
	LauncherSock:       "/run/ataniq-launcher-sock",
	HomeGate:           "/run/ataniq-home",
	InstanceRun:        "/run/ataniq",
	DeskState:          "/var/lib/ataniq-desk",
	WitnessGuard:       "/var/lib/authority-host",
	RecordingsDir:      "/var/lib/ataniq-recordings",
	RecordingSwitchDir: "/etc/ataniq/recording",

	RenderStateDir:             "/var/lib/ataniq-render",
	RenderSocketDir:            "/run/ataniq-render",
	RenderOperatorSocketDir:    "/run/ataniq-render-operator",
	RenderWitnessStateDir:      "/var/lib/ataniq-render-witness",
	RenderWitnessSocketDir:     "/run/ataniq-render-witness",
	RenderAnchorRelaySocketDir: "/run/ataniq-render-anchor-relay",
	RenderSignersPath:          "/etc/ataniq/render-signers",
	RenderPacksDir:             "/etc/ataniq/render-packs",
	RenderGatePeersPath:        "/etc/ataniq/render-gate-peers",
	RenderAnchorPinsPath:       "/etc/ataniq/render-anchor-pins",

	SandboxInputs: "/etc/ataniq/sandbox-inputs",
	AgentsDir:     "/usr/lib/ataniq-agents",

	DaemonExe:   "ataniqd",
	HomeExe:     "ataniq-home",
	LauncherExe: "ataniq-launcher",
	HolderExe:   "ataniq-holder",
	WitnessExe:  "ataniq-witness",

	RenderExe:        "ataniq-render",
	RenderWitnessExe: "ataniq-render-witness",

	ProbeExe: "ataniq-probe",
	HookExe:  "ataniq-hook",
	DeskExe:  "ataniq-desk",

	DaemonUser:  "ataniqd",
	HomeUser:    "ataniq-home",
	WitnessUser: "ataniq-witness",

	RenderUser:            "ataniq-render",
	RenderWitnessUser:     "ataniq-render-witness",
	RenderAnchorRelayUser: "ataniq-render-anchor-relay",
	RenderEgressUser:      "ataniq-render-egress",

	HolderUserPrefix:   "ataniq-h",
	WorkloadUserPrefix: "ataniq-w",
	DeskUser:           "ataniq-desk-owner",

	HomeGateGroup: "ataniq-homegate",
	LaunchGroup:   "ataniq-launch",
	DeskGroup:     "ataniq-desk",

	RenderGateGroup: "ataniq-render-gate",

	UnitPrefix:  "ataniq-m2-",
	SlicePrefix: "ataniq-",
	WitnessUnit: "ataniq-witness.service",

	DaemonUnit:     "ataniqd.service",
	HomeUnit:       "ataniq-home.service",
	LauncherUnit:   "ataniq-launcher.service",
	LauncherSocket: "ataniq-launcher.socket",

	RenderUnit:               "ataniq-render.service",
	RenderSocketUnit:         "ataniq-render.socket",
	RenderOperatorSocketUnit: "ataniq-render-operator.socket",
	RenderWitnessUnit:        "ataniq-render-witness.service",
	RenderAnchorRelayUnit:    "ataniq-render-anchor-relay.service",
	RenderEgressUnit:         "ataniq-render-egress.service",
	RenderEgressSocketUnit:   "ataniq-render-egress.socket",
	RenderWitnessSocketUnit:  "ataniq-render-witness.socket",
}
