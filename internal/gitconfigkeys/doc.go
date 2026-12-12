// Package gitconfigkeys is the one catalogue of the git config keys whose value reaches a program:
// which names git executes as a command, which further names a `git config` line can set to
// reach one, and which values of those name no program after all.
//
// Two packages judge by it and neither restates a pattern:
//
//   - internal/gitexec compiles [Source] into the probe that refuses a repository whose own
//     config names a program, and [MergeDriverSource] into the one member it neutralises per call
//     instead.
//   - internal/security compiles [WriteViewSource] into the shell write view, which names
//     .git/config for a `git config` line that sets such a key, and clears the values
//     [ValueIsBenign] reports.
//
// The git hosts — internal/gitexec's global options and cmd/apogee's fetch, push and action
// argvs — build the per-call neutralisers of the [WriteViewSuffix] keys from [Neutralisers] and
// restate none of them; each [WriteViewKeys] entry no row names says why it needs none. So does
// internal/tools's terminal for a line a built-in Allow rule answered, which carries the
// EveryCall and NetworkCall rows as command-scope config ([ConfigPairsFromArgs],
// [CommandScopeEnv]) because it does not build the line's argv.
//
// Which key belongs on which side is one rule (ADR 0049, amendments 1103 and 1114): a key
// apogee's own git can reach goes in [Source]; a key the git hosts already neutralise goes in
// [WriteViewSuffix] only.
//
// The catalogue answers for a whole family, not for the keys someone thought of (ADR 0049,
// amendment 1129): every key the installed git's `git help --config` lists whose last segment
// ends in a program word (command, cmd, path, helper, update, allow, …), plus the program keys
// git does not list, which [Supplement] names, must be a key [Source] or [WriteViewSuffix]
// matches or one [Exempt] clears with its reason. The package's tests read git's list and fail
// on an unclassified key, so a git that adds a program key fails them until it is classified.
//
// One table names keys that reach no program: [LineEndingKeys], the system-scope line-ending
// settings internal/gitexec carries past GIT_CONFIG_NOSYSTEM as `-c` pairs, each only with a
// documented value ([LineEndingValueIsDocumented]).
//
// One matcher names keys that reach no program but decide where a git network call sends the
// user's login: [IsTransportTrustKey], the transport-trust keys of ADR 0113 decision 8 (http
// proxies, TLS trust and client files, extra headers, sslVerify when false, url rewrites), which
// the escalation trust guard refuses in a repository's own config.
//
// One builder rewrites a key's value rather than judging it: [CredentialManagerOverride] turns
// the credential.*helper entries [CredentialHelperListArgs] lists into the command-scope
// environment entries that make a git child skip Git Credential Manager and keep every other
// helper. It returns config pairs only: the rest of a confined git child's login env (the empty
// askpass entries, GIT_TERMINAL_PROMPT=0) is internal/gitlogin's. It numbers its entries through
// [CommandScopeEnv], the one writer of command-scope config after the pairs a child inherits.
//
// The package is a leaf: it imports the standard library and nothing else. internal/gitexec
// imports internal/security, so neither of them could hold the catalogue for the other.
package gitconfigkeys
