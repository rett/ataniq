package leaddaemon

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/leadregistry"
	"ataniq/internal/leadrole"
	"ataniq/internal/unitid"
)

// The managed view source returns the current row's holder only for a launch
// whose secret this daemon process has as released: one that it drove to
// released itself or, in the dev launch build, one that it took back over a
// planned restart. Any other restarted daemon has no secret and views no lead.
// The source is the same in every build; the release build releases nothing and
// takes nothing back. Resolution reads the directory, registry and memory and
// writes nothing. No error or formatted value holds the secret, holder unit
// name, control group, ticket, binding or intent.
type managedViewHolders struct {
	launches deskcontrol.Directory
	reg      interface {
		Dispatches(leadrole.Role) ([]leadregistry.DispatchEntry, error)
	}
	secrets interface {
		releasedSecret(holder string) ([]byte, bool)
	}
	dial    func(ctx context.Context, holder, cgroup, socket string) (holderDialer, error)
	nonce   io.Reader
	timeout time.Duration
}

var _ ViewHolders = managedViewHolders{}

func (h managedViewHolders) String() string   { return "leaddaemon.managedViewHolders{redacted}" }
func (h managedViewHolders) GoString() string { return h.String() }

var (
	errViewNotARow       = errors.New("leaddaemon: the target is not a current row of the principal's directory")
	errViewNeverLaunched = errors.New("leaddaemon: the target has no launch")
	errViewNoSecret      = errors.New("leaddaemon: no source of launch secrets for views")
	errViewNoHolder      = errors.New("leaddaemon: no matching observed holder for the launch")
	errViewNotReleased   = errors.New("leaddaemon: no released secret for the holder")
)

func (h managedViewHolders) ViewHolder(_ context.Context, p clientapi.Principal, target string) (ViewHolder, error) {
	row, ok := h.launches.Launch(p, deskcontrol.Target(target))
	if !ok {
		return ViewHolder{}, errViewNotARow
	}
	launch, ok := parseDeskLaunch(row)
	if !ok {
		return ViewHolder{}, errViewNeverLaunched
	}
	if h.reg == nil || h.secrets == nil || h.dial == nil {
		return ViewHolder{}, errViewNoSecret
	}
	// The managed directory already qualifies its lead role with the project.
	project, lead, ok := targetLead(deskcontrol.Target(target))
	role, err := leadrole.Parse(project + "/" + strings.TrimPrefix(lead, project+"/"))
	if !ok || err != nil || role.Project() != project {
		return ViewHolder{}, errViewNoHolder
	}
	entries, err := h.reg.Dispatches(role)
	if err != nil {
		return ViewHolder{}, errViewNoHolder
	}
	var name, cgroup string
	var binding wire.LaunchBinding
	for _, e := range entries {
		if e.Purpose != unitid.Holder || e.Launch.Epoch != launch.Epoch || e.Launch.Intent != launch.Intent {
			continue
		}
		if name != "" || !e.Open() || e.Stage != leadregistry.StageObserved || e.Name == "" || e.ControlGroupPath == "" {
			return ViewHolder{}, errViewNoHolder
		}
		binding, err = bindingOf(e.Binding)
		if err != nil || binding.Launch() != launch || binding.Role != role.String() {
			return ViewHolder{}, errViewNoHolder
		}
		name, cgroup = e.Name, e.ControlGroupPath
	}
	if name == "" {
		return ViewHolder{}, errViewNoHolder
	}
	secret, ok := h.secrets.releasedSecret(name)
	clear(secret)
	if !ok {
		return ViewHolder{}, errViewNotReleased
	}
	return ViewHolder{
		Launch: binding.Launch(), Lead: binding.Role,
		Ticket: func(ctx context.Context, ticket string, bind wire.AttachBinding) error {
			secret, ok := h.secrets.releasedSecret(name)
			defer clear(secret)
			if !ok {
				return errViewNotReleased
			}
			d, err := h.dial(ctx, name, cgroup, managedControlSocket)
			if err != nil {
				return err
			}
			defer d.Close()
			holder, err := pk4NewHolder(pk4Config{
				Dial: d.Dial, Binding: binding, Secret: secret, Nonce: h.nonce,
				Local: wire.VersionRange{Min: wire.ControlVersion, Max: wire.LaunchAuthVersion}, Timeout: h.timeout,
			})
			if err != nil {
				return err
			}
			defer clear(holder.secret)
			return holder.viewTicket(ctx, ticket, bind)
		},
		Dial: func(ctx context.Context) (net.Conn, error) {
			secret, ok := h.secrets.releasedSecret(name)
			clear(secret)
			if !ok {
				return nil, errViewNotReleased
			}
			d, err := h.dial(ctx, name, cgroup, managedAttachSocket)
			if err != nil {
				return nil, err
			}
			defer d.Close()
			return d.Dial(ctx)
		},
	}, nil
}
