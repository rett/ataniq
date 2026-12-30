# Built-in provider packs

A pack gives Ataniq a stable name for a provider runtime and describes the builds for which it has evidence. Each pack embeds its own `declaration.json`. The `ataniq.pack-declaration/1` schema records the identity, boundary words and build rows. A row names an exact version, its transports, its evidence source and the date of verification when known. A version alias is another exact spelling for terminal lookup.

| Pack | Qargi runtime | Terminal version | Alias |
| --- | --- | --- | --- |
| `claude` | `claude-code` | `2.1.325` | |
| `claude` | `claude-code` | `2.1.332` | |
| `codex` | `codex` | `0.169` | `0.169.0` |
| `codex` | `codex` | `0.172.0` | |

The screen-qualified Claude 2.1.325 and Codex 0.169 builds have no launch policy. A launch for either build, including the Codex alias, is refused with `policy-missing`. The newer rows identify installed builds by their captured help. Their verification dates remain empty.

## Adding a pack

1. Create `packs/<name>/declaration.json` and implement `pack.Pack` in `pack.go`. Decode the embedded bytes with `pack.DecodeDeclaration`. Its strict reader requires the file to end at the closing brace. Cite the fixture source for each build and leave `verified_on` empty when the date is unknown.
2. Add the pack to `all.Register` and test its identity, words and exact build rows. The command or qualification main creates a registry with `pack.New()`, registers its packs, handles any error and calls `Freeze()` before sharing it.
3. For a terminal build, add a `holder.Part` under the provider and register it in `packs/holder`. Its manifest contains only the pack name and the terminal build rows. The list imports `internal/pack` and the providers' holder subpackages. This lets the holder link just the parts it reads. The tests in `packs/all` compare both registries, including aliases and evidence sources.
4. Keep each provider concern in its own file. A pack can use the standard library, the neutral pack and concern contracts, and shared code under `packs/internal`. Only the composition packages may import sibling packs.

Provider names, boundary words and provider-specific decisions belong in the packs. Core looks up packs by name and uses neutral interfaces. Code above the transports uses the session vocabulary. Core tests use the synthetic packs in `internal/pack/packtest`. Put tests that need real packs in the provider package or in `packs/all`.

## Launch policies

The holder looks up a policy by pack and resolved build version. For the installed builds it reads `launchpolicy/<version>.json` and the adjacent help capture. Codex has one fixture containing both the main and exec help, with a labelled separator. The exec scope inventories options. The Codex terminal requires the fixed `--no-daemon` flag to isolate it from a running shared server.

Both policies ship with an empty fixture hash and pending terminal vectors. The matcher returns `policy-unrecorded` until the attended install records the fixture and resolves pending evidence. Recording the fixture alone cannot qualify a mode. The help for Claude names six modes without specifying their behavior, so all six have class `bypass`. The Codex requirements file permits only `on-request`, which delegates the approval decision to the model (class `bypass`). The launch policy therefore excludes `never` even for a coordinator. Both builds currently lack a lead-usable mode.

The Claude capture shows `reviewer` as a custom definition. Selecting it requires a reviewed definition in a required read-only agent overlay and a matching installed file in the renderer inventory.

Claude managed settings must constrain the provider version to the exact build. The build capture and delta §6.1 give no key or encoding for that range. The Claude policy therefore withholds the `provider-policy` file rule. Even with synthetic recording, the required settings file receives `file-refused`.

## Offline candidate delivery

The canary-only [`Source.VerifyDelivery`](../internal/leadcanary/provision/hookrender/delivery.go) derives the expected inventory from the exact terminal declaration, a fresh `Source.Preview` and a separate helper binary pin. It uses the same [artifact comparison](../internal/launchpolicy/delivery.go) as offline managed qualification. Each inside destination must occur once with the expected file or folder kind, effective read-only status, bind and document roles, and SHA-256. Folder hashes cover the complete list of files, including a selected agent definition. Mutable session stores are outside this check.

For untagged offline checks, `launchpolicy.VerifyDelivery` compares the identities on both inventories with an independent launch record. The built-in pack name and revision, declaration digest, exact terminal version, requested profile digest, digest of the original encoded spec, epoch, registry ID and intent ID must all match. The expected inventory must include a provider policy and both helper files. The caller supplies the complete build-specific expectations and independent observations. The check cannot authenticate their source, decode the spec or discover a requirement omitted from both inventories. A canary preview alone has no launch record.

On Linux, the canary-only [`TestScratchDelivery`](all/policy_delivery_linux_test.go) also calls `launchpolicy.VerifyBindDelivery`. It checks the three original declaration files against the holder's digest and the decoded declaration against the registered pack. It reserves the scratch profile's occupied paths, including the writable home, nested config, skills, instructions and work tree. The root setup and remount provide the filesystem, and the managed file counts as policy. Neither build declares optional binds, so the decision map is empty.

Fresh previews match the reviewed `files.golden` inventories with the scratch project substituted in the trust key and tree path. Both require the exact table at `/ataniq/hook/table.json` and a separately pinned binary at `/ataniq/hook/ataniq-hook`. The binary bytes, launch identity fields beyond the pack data and layout, and read-only observations are synthetic. Counts include folder roots and helper files. Each mutable store is compared separately by destination alone.

| Terminal build | Matching immutable rows | Required mutable folder |
| --- | --- | --- |
| Claude 2.1.332 | 9 with empty `agents`, 10 with `agents/reviewer.md` and the corresponding folder digest | `/home/lead/.claude/projects` |
| Codex 0.172.0 | 6 including both policy files and the empty `rules` folder | `/home/lead/.codex/sessions` |

The comparison rejects altered bytes, writable or missing artifacts, extra policy, stale identity, absent, duplicate or extra stores and overlaps with protected paths. Even matching inventories fail when both omit a required bind. Scratch supplies neither helper nor a separate store bind. Its policy row alone fails even when the test grants the store destination.

| Terminal build | What the scratch bind table can show | Missing candidate evidence beyond the helper files |
| --- | --- | --- |
| Claude 2.1.332 | The default managed-settings destination is `/etc/claude-code/managed-settings.json`. The candidate includes hooks in that document. The test grants the matching digest. | Under `/home/lead/.claude`, both `settings.json` and `settings.local.json`, the whole `.claude.json` trust entry, the `agents` overlay with `reviewer.md` when selected, and the empty `plugins` overlay. The required empty `.claude` folder over the project tree is also absent. |
| Codex 0.172.0 | Scratch omits the managed-settings destination, so the profile refuses it. Supplying `/etc/codex/requirements.toml` and the matching digest on a test copy establishes only that row. | The separate `/etc/codex/hooks.json` document, `/home/lead/.codex/config.toml` and the empty `/home/lead/.codex/rules` overlay. This build declares no tree overlay. |

A match provides no installation, mount or read-back evidence. It cannot show that a provider consumed policy or ran a hook. Launch still requires `Source.Render` and the policy checks above. The current Claude file rules cover only the agent, and the Codex rules cover only the requirements document. Neither admits its complete candidate file set.

The managed producer cannot encode these config folders as individual wire policy files. The [terminal qualification guide](../docs/terminal-qualification.md) separates that limit and the owner's remaining checks from `TestDeskTerminalContinuity`, which exercises viewer detach and reopen using the older 2.1.325 and 0.169 screen recordings.
