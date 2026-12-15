//go:build linux

package sandboxstart

import "ataniq/internal/leadsandbox/profile"

// BindTable is the bind table a start of the inputs builds, row by row with
// each row's concrete host source: the profile's inputs made from the file's
// values with the code of the start's validate step (checkedProfileInputs),
// then profile.Inputs.Binds, as the start does. It reads no file and starts
// nothing. It is exported for the tests of other packages that must hold a
// host path to every source a lead's sandbox binds (the reach of the scratch
// leads in package leaddaemon), so that they read the holder's own table and
// not a copy of its inputs. The caller sets AgentEnv as the holder does. uid
// and gid are the calling user's.
//
// The render gate row (profile.RenderGateInside, read-only, from
// sources.render_gate_dir) is in the table exactly when the inputs name the
// folder. Only a managed start's inputs may: a scratch start refuses the key
// at its first step, so its table never has the row, and the holder of a
// managed start refuses a folder that is not the host layout's
// RenderSocketDir (HolderConfig.RenderGateDir). BindTable itself refuses
// neither: it is the table of the inputs as given.
func BindTable(in Inputs, uid, gid uint32) ([]profile.Bind, error) {
	pin, err := in.checkedProfileInputs(uid, gid)
	if err != nil {
		return nil, err
	}
	return pin.Binds()
}
