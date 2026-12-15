package rbstate

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"slices"

	"ataniq/internal/renderbroker/rbjson"
	"ataniq/internal/renderbroker/rbpack"
	"ataniq/internal/renderbroker/rbrecord"
	"ataniq/internal/renderbroker/rbsig"
)

// Qualification (formats.md section 5) and its policy-disagreement exit
// (section 1).
//
// While the store's policy agrees with the witness, the broker checks a
// render-qualify/1 record in this order, every failure an unsigned error:
//  1. the schema (MALFORMED);
//  2. the clock is not behind the witnessed floor (CLOCK_ROLLBACK): every
//     path that writes refuses such a clock first;
//  3. the owner SSHSIG in namespace render-qualify, under the current pin
//     (OWNER_*);
//  4. the pack is installed under that name and digest (PACK_NOT_INSTALLED);
//  5. the pack is supported (PACK_UNSUPPORTED, section 8);
//  6. the model and origins lie within the pack (QUALIFICATION_EXCEEDS_PACK).
//
// It then stores the record under its record digest and the witness takes
// the new policy in the same write. Storing it again is idempotent.
//
// While the policy disagrees, an unwitnessed configuration judges nothing:
// after the schema and the clock, the only qualification accepted is one
// whose complete signed bytes equal a witnessed record (vector 72c). It is
// accepted on those bytes and its schema, before the owner-pin and pack
// checks (vectors 69b, 69c), and steps the store toward the witness without
// changing the witnessed policy. Any other record answers STORE_STALE (vectors
// 69m, 69r). When the step restores agreement after a deferred startup, the
// deferred startup checks and recovery run in the same operation.

// qualifyNamespace is the fixed SSHSIG namespace of render-qualify/1.
const qualifyNamespace = "render-qualify"

// refusal is a change refused with an answer code; nothing is written.
type refusal rbrecord.Code

func (r refusal) Error() string { return string(r) }

// refusedBy answers a failed write: BROKER_DOWN for a write that took the
// broker down (halt), the code of a refusal, CLOCK_ROLLBACK or STORE_STALE
// for the write's own refusals, and BROKER_DOWN for a domain the broker
// could not read or write.
func refusedBy(err error) Answer {
	var r refusal
	var h *halted
	switch {
	case errors.As(err, &h):
		return failed(err)
	case errors.As(err, &r):
		return Refuse(rbrecord.Code(r))
	case errors.Is(err, ErrClockRollback):
		return Refuse(rbrecord.ClockRollback)
	case errors.Is(err, ErrPolicyStale):
		return Refuse(rbrecord.StoreStale)
	}
	return failed(err)
}

// Qualify stores an owner qualification record (section 5).
func (b *Broker) Qualify(record []byte) Answer {
	end, down := b.beginPolicy()
	if down != nil {
		return *down
	}
	defer end()
	q, wire, err := ParseQualification(record)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	digest, err := rbjson.RecordDigest(wire)
	if err != nil {
		return Refuse(rbrecord.Malformed)
	}
	var restored bool
	now, unlock := b.clocked()
	err = b.CommitGlobal(now, func(s *StoreDoc, w *WitnessDoc) error {
		if PolicyAgrees(s, w) {
			if code := b.VerifyQualification(s.Config, q, wire); code != "" {
				return refusal(code)
			}
			if _, exists := s.Qualifications[digest]; exists {
				return nil
			}
		} else {
			witnessed, ok := w.Policy.Qualifications[digest]
			if !ok || !sameRecord(witnessed, wire) {
				return refusal(rbrecord.StoreStale)
			}
			restored = true
		}
		s.Qualifications[digest] = wire
		restored = restored && PolicyAgrees(s, w)
		return nil
	})
	unlock()
	if err != nil {
		return refusedBy(err)
	}
	ok := answer("qualified")
	if restored {
		return b.resume(ok)
	}
	return ok
}

// ParseQualification reads a render-qualify/1 record strictly (section 2.1
// and the closed schema of section 4.2) and returns it with its canonical
// bytes, signature included.
func ParseQualification(record []byte) (*rbrecord.Qualify, []byte, error) {
	rec, err := rbrecord.Decode(record)
	if err != nil {
		return nil, nil, err
	}
	q, ok := rec.(*rbrecord.Qualify)
	if !ok {
		return nil, nil, fmt.Errorf("%w: not a render-qualify/1 record", rbjson.ErrMalformed)
	}
	wire, err := rbjson.Canonicalize(record)
	if err != nil {
		return nil, nil, err
	}
	return q, wire, nil
}

// VerifyQualification checks a qualification record under config: the owner
// signature under its pin, the pack installed under the record's name and
// digest, the pack supported, and the model and origins within the pack. It
// answers the first failing code, or "" when the record verifies. The same
// check decides admission (section 4.2) and which stored records an operator
// change prunes, so stored records are re-verified at every use.
func (b *Broker) VerifyQualification(config Config, q *rbrecord.Qualify, wire []byte) rbrecord.Code {
	message, err := rbjson.RecordBytes(wire)
	if err != nil {
		return rbrecord.Malformed
	}
	if err := rbsig.VerifySSHSIG(config.OwnerPin, qualifyNamespace, message, q.Signature); err != nil {
		return ownerCode(err)
	}
	pack, code := b.InstalledPack(config, string(q.Pack.Name), string(q.Pack.SHA256))
	if code != "" {
		return code
	}
	if !slices.Contains(pack.Models, q.Model) || !within(q.Origins.Submit, pack.Hosts) ||
		!within(q.Origins.Poll, pack.Hosts) || !within(q.Origins.Download, pack.DownloadHosts) {
		return rbrecord.QualificationExceedsPack
	}
	return ""
}

// verifiesStored tells whether a stored qualification record verifies under
// config. A stored value that is not a qualification record does not.
func (b *Broker) verifiesStored(config Config, stored []byte) bool {
	q, wire, err := ParseQualification(stored)
	return err == nil && b.VerifyQualification(config, q, wire) == ""
}

// ownerCode maps an rbsig verification failure to its answer code.
func ownerCode(err error) rbrecord.Code {
	for _, e := range []error{rbsig.ErrOwnerNamespace, rbsig.ErrOwnerPrincipal, rbsig.ErrOwnerKey} {
		if errors.Is(err, e) {
			return rbrecord.Code(e.Error())
		}
	}
	return rbrecord.OwnerSignature
}

func within(list, allowed []string) bool {
	for _, item := range list {
		if !slices.Contains(allowed, item) {
			return false
		}
	}
	return true
}

// Pack is an installed, supported generator pack: its executable rules and
// the model ids and hosts its generator.json declares, with the operation,
// enforced unit and limits an envelope must lie within (section 5 step 11),
// and the facts admission reads (section 6): the submit path, the media type
// of each output format, the output bytes reserved per image and the result
// lifetime.
type Pack struct {
	Rules         *rbpack.Rules
	Models        []string
	Hosts         []string
	DownloadHosts []string
	Operation     string
	Unit          string
	MaxPerRequest int64
	MaxMPTier     int64
	MaxReferences int64
	OutputFormats []string

	SubmitPath            string
	MediaTypes            map[string]string
	MaxOutputBytes        int64
	ResultLifetimeSeconds int64

	// Exchange is what the provider operation reads (section 7).
	Exchange Exchange
}

// Exchange is the provider operation of a pack (submit-poll-fetch/1), as
// LoadRules has checked it: the header names that carry the key on submit
// and poll (fetch carries none), the poll path and query name, the response
// paths, the pending and ready states, and the path of the usage field whose
// role is cost.
type Exchange struct {
	SubmitAuth, PollAuth string
	PollPath, QueryName  string

	JobIDPath, PollingURLPath, StatusPath, ResultURLsPath string
	Pending                                               []string
	Ready                                                 string
	CostPath                                              string
}

// InstalledPack resolves the pack config installs under name with digest:
// PACK_NOT_INSTALLED unless the configuration installs exactly that digest
// under that name and a pack directory has that skill-manifest/1 digest;
// PACK_UNSUPPORTED unless its rules are supported (section 8).
//
// The pack directories come in through Deps.Packs. Their provider is
// responsible for the no-follow acquisition of section 2.4; a link or a
// special file the walk still meets makes the directory unusable.
func (b *Broker) InstalledPack(config Config, name, digest string) (*Pack, rbrecord.Code) {
	if installed, ok := config.InstalledPacks[name]; !ok || installed != digest {
		return nil, rbrecord.PackNotInstalled
	}
	return b.LoadedPack(digest)
}

// LoadedPack resolves the pack directory with the skill-manifest/1 digest,
// whatever the configuration installs: PACK_NOT_INSTALLED when no directory
// has it and PACK_UNSUPPORTED unless its rules are supported.
func (b *Broker) LoadedPack(digest string) (*Pack, rbrecord.Code) {
	for _, dir := range slices.Sorted(maps.Keys(b.deps.Packs)) {
		fsys := b.deps.Packs[dir]
		if d, err := ManifestDigest(dir, fsys); err != nil || d != digest {
			continue
		}
		pack, err := loadPack(fsys)
		if err != nil {
			return nil, rbrecord.PackUnsupported
		}
		return pack, ""
	}
	return nil, rbrecord.PackNotInstalled
}

// ManifestDigest is the skill-manifest/1 digest of a pack directory, walked
// without following links (section 2.4).
func ManifestDigest(root string, fsys fs.FS) (string, error) {
	var entries []rbpack.ManifestEntry
	err := fs.WalkDir(fsys, ".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return err
		}
		e := rbpack.ManifestEntry{Path: path}
		switch t := d.Type(); {
		case t&fs.ModeSymlink != 0:
			e.Type = "symlink"
		case d.IsDir():
			e.Type = "dir"
		case t.IsRegular():
			info, err := d.Info()
			if err != nil {
				return err
			}
			if e.Content, err = fs.ReadFile(fsys, path); err != nil {
				return err
			}
			e.Type, e.Mode = "file", uint32(info.Mode().Perm())
		default:
			e.Type = "special"
		}
		entries = append(entries, e)
		return nil
	})
	if err != nil {
		return "", err
	}
	_, digest, err := rbpack.BuildManifest(root, entries)
	return digest, err
}

// loadPack reads a pack's supported rules and the models and hosts its
// generator.json declares, which LoadRules has checked.
func loadPack(fsys fs.FS) (*Pack, error) {
	rules, err := rbpack.LoadRules(fsys)
	if err != nil {
		return nil, err
	}
	raw, err := fs.ReadFile(fsys, "generator.json")
	if err != nil {
		return nil, err
	}
	root, err := rbjson.Parse(raw)
	if err != nil {
		return nil, err
	}
	p := &Pack{Rules: rules}
	models, _ := root["models"].([]any)
	for _, m := range models {
		o, _ := m.(map[string]any)
		id, _ := o["id"].(string)
		p.Models = append(p.Models, id)
	}
	service, _ := root["service"].(map[string]any)
	p.Hosts = stringList(service["hosts"])
	p.DownloadHosts = stringList(service["download_hosts"])
	operation, _ := root["operation"].(map[string]any)
	p.Operation, _ = operation["kind"].(string)
	units, _ := root["units"].(map[string]any)
	p.Unit, _ = units["enforced"].(string)
	p.MaxPerRequest, _ = units["max_per_request"].(int64)
	limits, _ := root["limits"].(map[string]any)
	p.MaxMPTier, _ = limits["max_mp_tier"].(int64)
	p.MaxReferences, _ = limits["max_references"].(int64)
	p.OutputFormats = stringList(limits["output_formats"])
	p.MaxOutputBytes, _ = limits["max_output_bytes"].(int64)
	p.ResultLifetimeSeconds, _ = limits["result_lifetime_seconds"].(int64)
	p.MediaTypes = map[string]string{}
	mediaTypes, _ := limits["media_types"].(map[string]any)
	for format, media := range mediaTypes {
		p.MediaTypes[format], _ = media.(string)
	}
	transport, _ := root["transport"].(map[string]any)
	submit, _ := transport["submit"].(map[string]any)
	p.SubmitPath, _ = submit["path"].(string)
	poll, _ := transport["poll"].(map[string]any)
	x := &p.Exchange
	x.SubmitAuth, _ = submit["auth_header"].(string)
	x.PollAuth, _ = poll["auth_header"].(string)
	x.PollPath, _ = poll["path"].(string)
	x.QueryName, _ = poll["query_name"].(string)
	x.JobIDPath, _ = operation["job_id_path"].(string)
	x.PollingURLPath, _ = operation["polling_url_path"].(string)
	x.StatusPath, _ = operation["status_path"].(string)
	x.ResultURLsPath, _ = operation["result_urls_path"].(string)
	x.Pending = stringList(operation["pending"])
	x.Ready, _ = operation["ready"].(string)
	usage, _ := root["usage"].(map[string]any)
	fields, _ := usage["fields"].([]any)
	for _, f := range fields {
		if o, _ := f.(map[string]any); o["role"] == "cost" {
			x.CostPath, _ = o["path"].(string)
		}
	}
	return p, nil
}

func stringList(v any) []string {
	items, _ := v.([]any)
	out := make([]string, 0, len(items))
	for _, item := range items {
		s, _ := item.(string)
		out = append(out, s)
	}
	return out
}
