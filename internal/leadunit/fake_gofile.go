package leadunit

import (
	"context"
	"fmt"
	"path"
	"time"
)

var _ Fencer = (*Fake)(nil)

// PlaceGoFile makes the go-file at p exist, as the launcher does just before
// it sends the start of a bound unit. It refuses, with an error wrapping
// [ErrInvalidSpec], a path that [Spec.Validate] would refuse for
// [Spec.GoFile] apart from the rule on its base name: it must be absolute and
// clean, with no NUL and no newline. The set of go-files is changed by this
// method, [Fake.RemoveGoFile], [Fake.Fence] and [Fake.Reboot] only.
func (f *Fake) PlaceGoFile(p string) error {
	if err := validGoFilePath(p); err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.goFiles[p] = true
	return nil
}

// RemoveGoFile removes the go-file at p and reports whether it was there.
func (f *Fake) RemoveGoFile(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	was := f.goFiles[p]
	delete(f.goFiles, p)
	return was
}

// GoFilePresent reports whether the go-file at p exists.
func (f *Fake) GoFilePresent(p string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.goFiles[p]
}

// Fence implements [Fencer]: it removes every present go-file whose base name
// is unit, then answers as [Fake.Inspect] does, with an entry of
// [MethodFence] in the call log. It sends no signal and stops nothing, so a
// unit that is running stays loaded and running. With
// [Fake.MakeUnavailable] of [MethodFence] it returns [ErrUnavailable] and
// leaves the go-files as they are.
func (f *Fake) Fence(ctx context.Context, unit string) (st State, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call := Call{Method: MethodFence, Unit: unit}
	defer func() {
		call.Err = err
		if st.InvocationID != "" {
			call.Invocation = st.InvocationID
		}
		f.log(call)
	}()
	if err := f.enter(ctx, &call); err != nil {
		return State{}, err
	}
	if err := ValidateUnitName(unit); err != nil {
		return State{}, err
	}
	for p := range f.goFiles {
		if path.Base(p) == unit {
			delete(f.goFiles, p)
		}
	}
	return f.state(unit), nil
}

// conditionMet reports whether the start job of spec may run its unit now: a
// bound spec needs its go-file, any other spec has no condition. The caller
// holds f.mu.
func (f *Fake) conditionMet(spec Spec) bool {
	return spec.Bound == nil || f.goFiles[spec.GoFile]
}

// heldStarts is what a loaded, bound unit that is being stopped has pulled in:
// the start requests of units bound to it, held until it unloads, and its own
// spec, which the pulled-in start of the unit runs.
type heldStarts struct {
	parent   Spec
	children []Spec
}

// holdable returns the loaded unit named parent when a start under it is held
// and not refused: the unit was launched from a bound spec. The caller has
// found the parent not live.
func (f *Fake) holdable(parent string) *fakeUnit {
	if p := f.units[parent]; p != nil && p.bound {
		return p
	}
	return nil
}

// hold records the start of child as held under the loaded bound unit p. A
// second start of the same name is the same job.
func (f *Fake) hold(p *fakeUnit, child Spec) {
	h := f.held[p.name]
	if h == nil {
		h = &heldStarts{parent: p.spec.clone()}
		f.held[p.name] = h
	}
	for _, c := range h.children {
		if c.Unit == child.Unit {
			return
		}
	}
	h.children = append(h.children, child.clone())
}

// pullIn runs when the unit name has unloaded and start requests were held
// under it. Systemd would have queued a start of the unit, as BindsTo= is a
// requirement dependency: the pulled-in start runs the unit again under its
// one-use name only if its go-file is present, and fails its condition
// otherwise. The held starts then run by their own rules: with the parent
// loaded again they launch, their own conditions allowing; without it they
// are dropped, with [ErrParentNotLive]. Each is logged as a [MethodStart] at
// time at. The caller holds f.mu.
func (f *Fake) pullIn(name string, at time.Time) {
	h := f.held[name]
	if h == nil {
		return
	}
	delete(f.held, name)
	call := Call{At: at, Method: MethodStart, Unit: name, PulledIn: true}
	switch {
	case !f.parentLive(h.parent.Parent):
		call.Err = fmt.Errorf("%w: %s", ErrParentNotLive, h.parent.Parent)
	case !f.conditionMet(h.parent):
		call.ConditionFailed = true
	default:
		call.Invocation = f.launch(h.parent).InvocationID
	}
	f.log(call)
	for _, c := range h.children {
		call := Call{At: at, Method: MethodStart, Unit: c.Unit}
		switch {
		case f.units[c.Unit] != nil:
			call.Err = ErrUnitExists
		case !f.parentLive(c.Parent):
			call.Err = fmt.Errorf("%w: %s", ErrParentNotLive, c.Parent)
		case !f.conditionMet(c):
			call.ConditionFailed = true
		default:
			call.Invocation = f.launch(c).InvocationID
		}
		f.log(call)
	}
}
