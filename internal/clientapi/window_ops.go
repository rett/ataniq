package clientapi

import "encoding/json"

const (
	OpWindowClose = "window.close"
	OpDeskLock    = "desk.lock"
)

// RevocationReceipt reports a completed close or lock and journal health.
type RevocationReceipt struct {
	Effect  string `json:"effect"`
	Journal string `json:"journal"`
}

func (RevocationReceipt) settled() {}

// WindowTarget names the full directory identity the desk selected.
type WindowTarget struct {
	Target string
	Launch string
}

type WindowParams struct {
	Targets []WindowTarget
	Ops     []string
	Nonce   string
}

// DecodeWindowRequest accepts the broker's unversioned request. Each nested
// target is also a closed object. An absent launch cannot mean a first launch.
func DecodeWindowRequest(raw json.RawMessage) (WindowParams, bool) {
	fields, ok := strictObject(raw, "targets", "ops", "nonce")
	var req WindowParams
	var refs []json.RawMessage
	if !ok || json.Unmarshal(fields["nonce"], &req.Nonce) != nil || !controlHex(req.Nonce, 16, 64) ||
		json.Unmarshal(fields["targets"], &refs) != nil || len(refs) == 0 || json.Unmarshal(fields["ops"], &req.Ops) != nil || len(req.Ops) == 0 {
		return WindowParams{}, false
	}
	for _, ref := range refs {
		values, ok := strictObject(ref, "target", "launch_id")
		target, targetOK := strictString(values["target"])
		launch, launchOK := strictString(values["launch_id"])
		if !ok || !targetOK || target == "" || !launchOK || (launch != "" && !validDirectoryLaunch(launch)) {
			return WindowParams{}, false
		}
		req.Targets = append(req.Targets, WindowTarget{target, launch})
	}
	return req, true
}

func DecodeWindowStatusParams(raw json.RawMessage) (string, bool) {
	fields, ok := strictObject(raw, "v", "launch")
	launch, valid := strictString(fields["launch"])
	return launch, ok && strictVersion(fields["v"]) && valid && (launch == "" || validDirectoryLaunch(launch))
}

func EmptyWindowParams(raw json.RawMessage) bool {
	if raw == nil {
		return true
	}
	_, ok := strictObject(raw)
	return ok
}
