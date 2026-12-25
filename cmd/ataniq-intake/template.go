package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path/filepath"

	"ataniq/internal/exchange/safefs"
	"ataniq/internal/exchange/sandboxplan"
	"ataniq/internal/intake/policy"
)

// readSmallFile reads the file at path, which may be relative, through safefs:
// a symlink as the file or as its folder is refused, and more than max bytes
// are an error. what names the file in an error.
func readSmallFile(what, path string, max int64) ([]byte, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	root, err := safefs.OpenRoot(filepath.Dir(abs))
	if err != nil {
		return nil, fmt.Errorf("%s: cannot open its folder: %w", what, err)
	}
	defer root.Close()
	data, err := root.ReadFile(filepath.Base(abs), max)
	if err != nil {
		return nil, fmt.Errorf("%s: cannot read it: %w", what, err)
	}
	return data, nil
}

// loadTemplate reads the sandbox template at path and returns it as a
// planner, with the bytes it parsed. The file is the owner's. It is opened
// by readSmallFile, so a symlink as the file is refused, and at most
// sandboxplan.MaxTemplateBytes are read. The template says which commands run
// and the command trusts it: it is not a statement that the commands confine
// anything.
func loadTemplate(path string) (sandboxplan.Planner, []byte, error) {
	data, err := readSmallFile("sandbox template", path, sandboxplan.MaxTemplateBytes)
	if err != nil {
		return nil, nil, err
	}
	t, err := sandboxplan.ParseTemplate(data)
	if err != nil {
		return nil, nil, err
	}
	return t, data, nil
}

// planner loads the sandbox template named by --sandbox. A template that
// cannot be used is a refusal: the command never runs anything unsandboxed.
// The file must not be in the state root, where a lead could change it.
func (e *env) planner(path, state string) (sandboxplan.Planner, error) {
	p, _, err := e.loadPlanner(path, state)
	return p, err
}

// loadPlanner is planner, and also returns the bytes the planner was parsed
// from.
func (e *env) loadPlanner(path, state string) (sandboxplan.Planner, []byte, error) {
	if path == "" {
		return nil, nil, usagef("--sandbox is required: the command never runs anything unsandboxed")
	}
	if e.deps.LoadPlanner == nil {
		return nil, nil, refusalf("no sandbox template loader: nothing was run")
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		return nil, nil, usagef("--sandbox: %v", err)
	}
	if err := notInState("sandbox", filepath.Dir(abs), state); err != nil {
		return nil, nil, err
	}
	p, data, err := e.deps.LoadPlanner(abs)
	if err != nil {
		return nil, nil, refusalf("no usable sandbox template, nothing was run: %v", err)
	}
	if p == nil {
		return nil, nil, refusalf("no usable sandbox template, nothing was run")
	}
	return p, data, nil
}

// policyPlanner loads the sandbox template named by --sandbox, as planner
// does, and binds it to the policy: the SHA-256 of the bytes the planner was
// parsed from must be the policy's template_sha256. The bytes are those of
// the one read that the planner came from, never a second read of the file.
// Another template is "refused: template", before anything runs. Every
// subcommand that takes --policy and a template loads the template here.
func (e *env) policyPlanner(path, state string, pol *policy.Policy) (sandboxplan.Planner, error) {
	p, data, err := e.loadPlanner(path, state)
	if err != nil {
		return nil, err
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != pol.TemplateSHA256() {
		return nil, refusalf("refused: template: the SHA-256 of the sandbox template is not the policy's template_sha256; nothing was run")
	}
	return p, nil
}
