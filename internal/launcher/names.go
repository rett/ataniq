package launcher

import "time"

// The relative names the launcher owns. Every host path is Config.Root joined
// with a hostlayout path and, below it, one of these.
const (
	// brokerSocketName is the socket in Layout.LauncherSock.
	brokerSocketName = "broker.sock"
	// goFolderName is the folder of go-files in Layout.LauncherRun.
	goFolderName = "go"
	// consumedFileName, consumedHeadName and consumedLockName are the record,
	// its run anchor and its lock.
	consumedFileName = "consumed.v1.jsonl"
	consumedHeadName = "consumed.head"
	consumedLockName = "consumed.lock"
	// tornFileName is where a torn tail of the record is moved.
	tornFileName = consumedFileName + ".torn"
	// recordFileName is the signed line's copy in a launch folder.
	recordFileName = "launch.record"
	// holderFolderName and hookFolderName are the folders of the launches
	// under Layout.InstanceRun/<inst16>/.
	holderFolderName = "holder"
	hookFolderName   = "hook"
	// holderStateFolderName is the holder's own state folder in a launch
	// folder, beside ctl/. It is not stateFolderMode's folder, which is the
	// launcher's own state.
	holderStateFolderName = "state"
)

// BrokerSocketName is the name of the broker socket in Layout.LauncherSock.
const BrokerSocketName = brokerSocketName

// The modes of what the launcher makes.
const (
	stateFolderMode  = 0o700
	runFolderMode    = 0o700
	goFolderMode     = 0o755
	consumedFileMode = 0o600
	goFileMode       = 0o644
	launchFolderMode = 0o755
	recordFileMode   = 0o440
	ctlFolderMode    = 0o2750
	hookFolderMode   = 0o2750
	ptySlaveMode     = 0o620
	// holderStateFolderMode is the holder's state folder: its user and group
	// only, no setgid.
	holderStateFolderMode = 0o700
)

// The limits and timeouts.
const (
	// maxConfigFile is the most bytes of a digests, instance or projects file.
	maxConfigFile = 64 << 10
	// maxExecutable is the most bytes of an executable the launcher reads.
	maxExecutable = 512 << 20
	// maxConsumedLine is the most bytes of a line of the consumed record,
	// without its LF.
	maxConsumedLine = 4 << 10
	// idleTimeout closes a connection that sends no request for that long.
	idleTimeout = 30 * time.Second
	// frameTimeout bounds the rest of a frame once its first byte arrived.
	frameTimeout = 5 * time.Second
	// removeDepth is the most folders a retire holds open below a launch
	// folder; a deeper one is moved up first.
	removeDepth = 4
)

// The unprivileged id range rules: systemd's dynamic range is never used.
const (
	maxID         = 1<<31 - 1
	dynamicIDLow  = 61184
	dynamicIDHigh = 65519
)

// The environment of every managed unit, exactly.
var unitEnv = []string{"LANG=C", "PATH=/usr/bin:/bin"}
