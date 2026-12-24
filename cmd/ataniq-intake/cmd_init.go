package main

import (
	"os"

	"ataniq/internal/mirror"
)

// cmdInit creates the exchange mirror of a project.
func (e *env) cmdInit(args []string) int {
	fs := flagSet("init")
	var c common
	c.bind(fs)
	fs.BoolVar(&c.readers, "readers", false, "")
	if code, done := e.parse("init", fs, args); done {
		return code
	}
	if err := e.check(c); err != nil {
		return e.fail("init", err)
	}
	path, err := mirror.Path(c.state, c.project)
	if err != nil {
		return e.fail("init", usagef("%v", err))
	}
	mode, opts := os.FileMode(0o700), []mirror.Option(nil)
	if c.readers {
		// A chmod without the setgid bit would take away the bit that the
		// new folder inherits.
		mode, opts = readersMode, []mirror.Option{mirror.ForReaders()}
	}
	// The mirrors folder is the only folder that init makes besides the
	// mirror. Create checks that it is a real folder that the owner owns.
	parent := mirrorsDir(c.state)
	has, err := exists(parent)
	if err != nil {
		return e.fail("init", err)
	}
	// undo removes the folder when it is new: with a wrong mode it would
	// refuse the next init for readers too. Remove deletes only an empty one.
	undo := func() {
		if c.readers && !has {
			_ = os.Remove(parent)
		}
	}
	if !has {
		if err := os.Mkdir(parent, 0o700); err != nil {
			return e.fail("init", err)
		}
		if err := e.deps.chmod(parent, mode); err != nil {
			undo()
			return e.fail("init", err)
		}
	}
	if c.readers {
		if err := readersFolder(c.state, parent, !has); err != nil {
			undo()
			return e.fail("init", err)
		}
	}
	if has, err := exists(path); err != nil {
		return e.fail("init", err)
	} else if has {
		return e.fail("init", refusalf("the mirror of this project exists already"))
	}
	m, err := mirror.Create(e.ctx, e.deps.Git, path, opts...)
	if err != nil {
		undo()
		return e.fail("init", err)
	}
	p := &printer{w: e.stdout}
	p.f("Created the exchange mirror of project %s.", c.project)
	p.f("Mirror: %s", safeText(m.Path()))
	if c.readers {
		p.f("Readers: the group of the state root may read all of it.")
	}
	p.f("Next: fetch a lead's branches into it with '%s fetch'.", program)
	return finish(p)
}

// readersFolder checks the mirrors folder for --readers, also one that init has
// just made: the kernel drops the setgid bit from the chmod of a caller outside
// the folder's group and reports no error.
func readersFolder(state, mirrors string, made bool) error {
	st, err := openFolder("state", state)
	if err != nil {
		return err
	}
	fi, err := folderInfo(mirrors)
	if err != nil {
		return refusalf("the mirrors folder: %v", err)
	}
	if made && fi.Mode()&os.ModeSetgid == 0 {
		return refusalf("the new mirrors folder did not keep the setgid bit: the calling account must be a member of the state root's group")
	}
	return checkReadersFolder(fi, st)
}

// finish returns the exit status after the output was written.
func finish(p *printer) int {
	if p.err != nil {
		return exitFailed
	}
	return exitOK
}
