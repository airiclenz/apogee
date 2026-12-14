package session

import (
	"bufio"
	cryptorand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/airiclenz/apogee/internal/boundedio"
	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/platform"
	"github.com/airiclenz/apogee/internal/renameretry"
	"github.com/airiclenz/apogee/internal/sanitize"
)

// dirPerm and filePerm scope session state to the owner: records are a private history of
// conversations, so neither the directory nor the files are group/world readable — unless the
// owner names a group to share them with (WithShareGroup, the shared* modes below).
const (
	dirPerm  os.FileMode = 0o700
	filePerm os.FileMode = 0o600
)

// The modes a store built WithShareGroup writes in place of dirPerm and filePerm, every one of
// them group-owned by the share group: the apogee home becomes traversable by the group (never
// listable — x without r), the sessions directory listable, and the files in it — records and
// their temp files, journals, lock files — readable. Nothing the group may write.
//
// The home's 0710 is a door to every name in it, not to the sessions directory alone: a file under
// the home whose OWN mode lets the group read it is readable to a member who knows its name — a
// hand-made 0644 config.yaml holding a plaintext api-key: is the case that matters, and the startup
// warns of it (cmd/apogee). Every other directory apogee keeps there (scratch, snapshots, …) is
// created owner-private and stays so, which is what keeps it shut.
const (
	sharedHomePerm os.FileMode = 0o710
	sharedDirPerm  os.FileMode = 0o750
	sharedFilePerm os.FileMode = 0o640
)

// fileLayout is the id/filename timestamp layout: a sortable, filesystem-safe UTC stamp
// (no colons) so a lexical directory listing is chronological. Second granularity plus the
// random suffix in NewID keeps ids collision-safe across concurrent instances.
const fileLayout = "20060102T150405Z"

// idRandomBytes is the count of random bytes hex-encoded into a session id's suffix. Four
// bytes (eight hex chars) make same-second collisions across instances negligible.
const idRandomBytes = 4

// RecordVersion is the schema version Save stamps on every wrapper it writes. Decoding a
// higher version fails with ErrRecordVersion — the same reject-forward rule the engine
// applies to domain.SessionVersion, but owned by this layer (only internal/session
// versions the wrapper; the engine versions the Session payload; TranscriptVersion —
// this package's too, and independent of this one — versions the Transcript blob).
const RecordVersion = 1

// ErrRecordVersion is returned when a stored record's RecordVersion exceeds this build's
// RecordVersion — a record written by a newer Apogee, refused rather than misread.
var ErrRecordVersion = errors.New("apogee: unsupported session record version")

// maxRecordBytes bounds the bytes a record file (or a transcript blob) may hold before the store
// refuses it unread. A record is untrusted disk input decoded with plain json.Unmarshal, and the
// three unmarshals loadPath and DecodeTranscript perform allocate in proportion to the bytes they
// are handed — so the byte cap is what bounds the decode, not any check inside it. List's header
// read (readMeta) streams through the same cap, so it is bounded the same way. 256 MiB is far
// past any session apogee itself writes and far under what an unbounded read of a planted file
// would take from the host.
const maxRecordBytes = 256 << 20

// ErrRecordTooLarge is returned when a record file exceeds maxRecordBytes — refused at the read,
// before any byte is decoded. List soft-skips such a file like any other it cannot read.
var ErrRecordTooLarge = errors.New("apogee: session record exceeds the 256 MiB limit")

// ErrInvalidID is returned when a session id cannot address a file inside the store: an id is
// joined with the store directory to form a path, so anything that is not a single, safe
// filename component would let a record's own contents choose where Apogee writes and deletes.
// A record read from an untrusted file declares its id, which makes this a security boundary,
// not a tidiness check.
var ErrInvalidID = errors.New("apogee: invalid session id")

// maxIDLen bounds an id so that <id>.json stays inside the 255-byte name limit every
// mainstream filesystem enforces. Minted ids are 25 bytes; the slack is for legacy stems.
const maxIDLen = 200

// journalSuffix names a session's Event journal beside its record: <id>.events.jsonl. It does not
// end in ".json", so scan never mistakes a journal for a record, and a record's id never ends in
// it either, so Live can recover the id by trimming it.
const journalSuffix = ".events.jsonl"

// holdContentionWait is how long hold waits out a lock somebody else has before refusing. The
// holders it is sized for are the momentary ones — a watcher's ProbeHold, which takes a shared
// lock for the microseconds of one check, and SweepJournals' remove-under-hold — never a live
// session, whose hold lasts its whole run and so outlasts any wait. A few retries of
// platform.AcquireLockWait's poll cover the former while keeping a real refusal prompt.
const holdContentionWait = 30 * time.Millisecond

// HeldError is the refusal Hold, Delete, Prune and Rename return when another live apogee holds
// the session: its record is open in a second instance, and resuming, removing or retitling it here
// would have two writers over one file. It wraps the *platform.LockHeldError the OS lock answered with, so a caller
// that wants the lock's own facts can errors.As to it, and its Error() IS the line every door prints
// — the ratified sentence, with "(pid N)" omitted when the holder's file carried no readable pid.
type HeldError struct {
	// ID is the held session's id.
	ID string
	// PID is the holder's process id as its lock file recorded it, or 0 when unknown. Diagnostics
	// only, exactly as platform.LockHeldError.PID is: the lock, not the number, says the holder lives.
	PID int
	// held is the OS lock's own refusal, kept for errors.As.
	held *platform.LockHeldError
}

// Error renders the ratified refusal, naming the holder's pid only when the lock file carried one.
func (e *HeldError) Error() string {
	if e.PID <= 0 {
		return fmt.Sprintf("session %s is open in another apogee — fork it to work alongside", e.ID)
	}
	return fmt.Sprintf("session %s is open in another apogee (pid %d) — fork it to work alongside", e.ID, e.PID)
}

// Unwrap exposes the *platform.LockHeldError beneath the refusal.
func (e *HeldError) Unwrap() error { return e.held }

// validateID reports whether id is usable as this store's filename stem: non-empty, no longer
// than maxIDLen, a single path component (no separator of either OS, no ".", "..", traversal,
// or absolute path), not dot-prefixed, and free of control and bidi-formatting characters. Minted
// ids (NewID) and legacy filename stems both satisfy it; a planted "../../.claude/settings" does
// not.
//
// The bidi-formatting characters (sanitize.BidiControl) are refused rather than stripped, because
// an id is an identity, not prose — the same posture as the newline and the NUL beside them. Every
// one of them reorders the glyphs around it while leaving the bytes alone, so an id carrying one
// names a file whose displayed stem is not the stem on disk: the history browser's row, the
// deletion confirmation and the resumed path would read in an order the record does not have. The
// set is internal/sanitize's, spelled once for the whole module — why it is the bidi characters
// and deliberately not the whole of unicode.Cf included — and a copy of it here is what that
// package replaced.
func validateID(id string) error {
	switch {
	case id == "":
		return fmt.Errorf("%w: empty", ErrInvalidID)
	case len(id) > maxIDLen:
		return fmt.Errorf("%w %q: longer than %d bytes", ErrInvalidID, id, maxIDLen)
	case strings.HasPrefix(id, "."):
		return fmt.Errorf("%w %q: must not start with a dot", ErrInvalidID, id)
	case id != filepath.Base(id) || strings.ContainsAny(id, `/\`):
		return fmt.Errorf("%w %q: must be a single filename component", ErrInvalidID, id)
	case strings.ContainsFunc(id, func(r rune) bool { return r < 0x20 || r == 0x7f || sanitize.BidiControl(r) }):
		return fmt.Errorf("%w %q: contains a control or bidi-formatting character", ErrInvalidID, id)
	}
	return nil
}

// Meta is the browsable summary of one stored session — everything the history browser
// shows without decoding the conversation.
//
// ScheduleID and ScheduleName are the schedule identity (ADR 0033): both empty on an
// ordinary session, both set on a record that is one Firing of a Schedule. They are
// deliberately NOT a RecordVersion bump — the addition is compatible in both directions,
// since an older build ignores the unknown keys on load and simply never writes them.
//
// ParentID is the fork pointer: the id of the record this one was cut from, "" on every record
// that is not a fork. It follows the ScheduleID precedent exactly — an additive key, no
// RecordVersion bump, omitted when empty — so a pre-fork build reads a forked record as an
// ordinary session and a pre-fork record decodes with no parent. It is an id, so validateID
// applies to it on decode; but it never becomes a path here, so an unsafe one is cleared rather
// than refused (decodeRecord) — the record still loads, it merely forgets an unusable parent.
type Meta struct {
	ID           string    `json:"id"`
	Title        string    `json:"title"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
	Workspace    string    `json:"workspace,omitempty"` // resolved root; "" on legacy records
	Model        string    `json:"model,omitempty"`
	ScheduleID   string    `json:"scheduleID,omitempty"`   // "" unless this record is a Firing
	ScheduleName string    `json:"scheduleName,omitempty"` // the Schedule's display name
	ParentID     string    `json:"parentID,omitempty"`     // id of the record this one was forked from; "" unless a fork
	UserMsgs     int       `json:"userMsgs"`
	CtxUsed      int       `json:"ctxUsed,omitempty"` // last observed context fill, for the gauge relight
	// Usage is the MAIN agent's cumulative token accounting as of this Save — the latest reading
	// its writer took off a UsageEvent (a Driver's, or internal/run's own tap on an unattended
	// Firing), not a sum the store computed. It is restored on reopen, so a session says what it
	// has spent instead of reporting nothing until its next completion. It stays main-agent-only,
	// so the SESSION's spend is Usage + DelegateUsage and never this field alone. A delegate's per-run detail is not here either — that rides in the Driver's own
	// transcript blob, on the run head each child filled — only its sum, in DelegateUsage below,
	// does. Like ScheduleID above it is deliberately NOT a RecordVersion bump — a record written
	// before it existed decodes to the zero Usage (a pre-feature session simply reports zero), and
	// an older build ignores a key it cannot place.
	Usage Usage `json:"usage,omitzero"`
	// DelegateUsage is the sum of the latest reading of every sub-agent run its writer held at
	// Save — a Driver's run heads, or the finished runs internal/run.Once folds; zero when no
	// delegate spent. It is kept BESIDE Usage rather than folded into it so the record answers
	// both questions a session raises — what the conversation the human steered cost, and what
	// the work it handed out cost — and so a reader that wants the session total adds the two
	// deliberately rather than mistaking one for it. Like Usage it is compatible in
	// both directions: an older record decodes to the zero Usage, an older build ignores the key.
	DelegateUsage Usage `json:"delegateUsage,omitzero"`
	// Currency is the label the CostMicros in Usage and DelegateUsage were priced in (ADR 0093
	// decision 6) — so an amount is only ever shown under its own label and never summed with one
	// written under another. A session keeps the label its record first priced a call under:
	// every later Save writes EffectiveCurrency's answer, which is this label once the record
	// carries a priced call, and the root `currency:` in force only while it carries none (ADR
	// 0093, amendment 2026-10-04), so changing `currency:` later relabels nothing already priced,
	// a resumed session included. On the same tolerant terms as Usage: no RecordVersion bump,
	// omitted when empty, and a record written before it existed decodes to "" with no priced
	// call behind its usage, which reads as unpriced, never as zero spend.
	Currency string `json:"currency,omitempty"`
	// ServedModels is every distinct model id the upstream ANSWERED with over this session, in the
	// order first seen — the reply's own `model` field, as its writer folded it off each UsageEvent
	// (a Driver's fold; internal/run writes none). It sits beside Model rather than replacing it
	// because the two are different facts: Model is the bound profile the session asked for, and
	// this is what actually answered — an alias resolved server-side, a routed delegation's own
	// model (ADR 0045), a launcher that swapped what a profile serves. Empty on a server that names
	// no model and on every record written before the field existed, which decodes to nil on the
	// same tolerant terms as Usage above: no RecordVersion bump, an older build ignores the key.
	ServedModels []string `json:"servedModels,omitempty"`
}

// EffectiveCurrency is the label the session m describes counts its amount under from here on
// (ADR 0093, amendment 2026-10-04): m's own Currency when m carries a priced call — in Usage or
// DelegateUsage — and names a label, so a priced amount is never relabelled by a later Save; the
// configured label otherwise, since a record with nothing priced has no amount a label could
// misstate. configured is the root `currency:` in force; "" asks for the record's own label alone,
// answering "" when the record has none worth keeping.
func (m Meta) EffectiveCurrency(configured string) string {
	if m.Currency != "" && m.Usage.PricedCalls+m.DelegateUsage.PricedCalls > 0 {
		return m.Currency
	}
	return configured
}

// Usage is one agent's cumulative token accounting over a session: how many completions it
// accounted for and the prompt, completion and total tokens they carried. It mirrors the
// Cumulative reading an engine UsageEvent stamps (domain.UsageEvent) and keeps its latest-wins
// rule — the emitting agent owns the running sum, an observer only ever holds its newest reading —
// so storing it is a copy of that reading rather than a total the store re-derives.
//
// CachedPromptTokens is the share of PromptTokens the server answered from its own prompt cache
// (provider.Usage). It is INFORMATIONAL and part of the prompt count, never beside it: a cached
// token is still context the model read, so nothing may subtract it from a total or a budget.
//
// CostMicros, PricedCalls and UnpricedCalls are the priced Spend (money) of those completions
// (domain.Usage, ADR 0093): the amount in whole millionths of the unit of Meta.Currency, and how
// many of Calls were and were not priced. Every key is omitted at zero, so a record written
// before pricing existed loads unchanged — with no priced call, which reads as unpriced.
//
// The field names, types and order are domain.Usage's exactly, so the conversion between the two
// is a struct conversion the compiler checks.
type Usage struct {
	Calls              int   `json:"calls,omitempty"`
	PromptTokens       int   `json:"promptTokens,omitempty"`
	CachedPromptTokens int   `json:"cachedPromptTokens,omitempty"`
	CompletionTokens   int   `json:"completionTokens,omitempty"`
	TotalTokens        int   `json:"totalTokens,omitempty"`
	CostMicros         int64 `json:"costMicros,omitempty"`
	PricedCalls        int   `json:"pricedCalls,omitempty"`
	UnpricedCalls      int   `json:"unpricedCalls,omitempty"`
}

// Record is the on-disk shape: the metadata wrapper around the two opaque payloads.
// Transcript is the versioned scrollback blob — opaque to the store exactly as Session.State is
// opaque to domain, with its wire form and its own version in transcript.go; Session is the
// untouched engine envelope.
type Record struct {
	RecordVersion int             `json:"recordVersion"`
	Meta          Meta            `json:"meta"`
	Transcript    json.RawMessage `json:"transcript,omitempty"`
	Session       domain.Session  `json:"session"`
}

// Store persists session Records as id-addressed files under a directory (the sessions root its caller resolves). It
// owns the on-disk format and naming so its callers — the composition root's host adapter,
// the history browser — never duplicate that knowledge. Writes are atomic (temp file +
// rename), so a crash never leaves a truncated record behind, and serialized (mu), so two
// concurrent writers never roll one another's record back.
type Store struct {
	dir string
	now func() time.Time // injectable so a test controls Rename's UpdatedAt stamp

	// isShared and shareGID are WithShareGroup's: when isShared is set, every directory, file and
	// lock the store writes is group-owned by shareGID with the shared* modes. Unset, the store
	// writes owner-private exactly as it always has. Both are fixed at construction.
	isShared bool
	shareGID int

	// mu serializes the three writers — Save, Rename and Delete — against each other. Rename is
	// why it exists: its Load→retitle→Save is a read-modify-write over the WHOLE record, so a Save
	// landing between its read and its write is silently rolled back, taking a complete Turn (the
	// engine Session and the neutral transcript blob alike) off disk. The TUI serializes its own record
	// writes at the fold layer as well; this is the floor under every caller in the process,
	// including a store two goroutines reach without going through that fold.
	//
	// The readers (List, Load, LoadPath) stay unguarded: atomicWrite renames a complete file into
	// place, so a reader sees either the whole old record or the whole new one, never a torn one.
	mu sync.Mutex

	// held is the set of ids THIS store currently holds (hold inserts, its release deletes), so
	// Rename can tell the live session its own host holds — the hold that lasts the session's
	// whole life — from one a second apogee holds, and run under the former instead of refusing
	// itself. It lives under heldMu, never mu: Delete calls hold and release with mu already
	// taken, so guarding the map with mu would deadlock the very writer that shares it.
	heldMu sync.Mutex
	held   map[string]struct{}
}

// NewStore returns a Store rooted at dir, configured by opts (WithShareGroup; none is an
// owner-private store). The directory is created lazily on the first Save (resolveRoots yields
// paths only, deferring creation to the writer that needs it), so an apogee run that never saves
// touches no disk.
func NewStore(dir string, opts ...Option) *Store {
	s := &Store{dir: dir, now: time.Now}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// Dir names the directory the store reads and writes, exactly as NewStore was given it. It is a
// name only — it creates and checks nothing — so a caller can say which sessions directory a miss
// searched (the --resume and --continue refusals) without a second copy of the path.
func (s *Store) Dir() string { return s.dir }

// Option configures a Store at construction (NewStore).
type Option func(*Store)

// WithShareGroup makes the store write for group gid (`sessions.share-group:`) so that members of
// that group can watch its live sessions read-only. Every write leaves what it touches at these
// modes, all group gid, whatever the umask and whatever an earlier run left: the store directory's
// parent — the apogee home, which is where every caller roots a store — at 0710, the store
// directory at 0750, and each record (from its temp file on), journal and lock file at 0640. Each
// file's mode and group are set explicitly on every write; the two directories are changed only
// when their group or mode differs, so a home already set up that way works even when another user
// owns it or it is mounted read-only. A file or directory written owner-private before is re-moded
// on its next write; one nothing writes again keeps its old mode.
//
// Group read on a lock file is what lets a watcher probe a hold, and it is also enough to TAKE the
// probe's shared lock and keep it: a member can then hold off this store's Hold until its
// contention wait runs out (platform.AcquireLockWaitMode). That is the trust the share group is
// given, on top of reading every session.
//
// gid must be a group the process may hand files to — config.ResolveShareGroup is the check, made
// at startup. Windows files carry no POSIX group, so a shared store fails every write there; the
// config refuses the key on Windows before a store is built.
func WithShareGroup(gid int) Option {
	return func(s *Store) {
		s.isShared = true
		s.shareGID = gid
	}
}

// NewID mints a chronologically-sortable, collision-safe session id of the form
// "20060102T150405Z-xxxxxxxx": a UTC second stamp plus idRandomBytes of hex randomness.
// The stamp keeps a lexical directory listing chronological; the random suffix makes ids
// unique across concurrent instances minting within the same second.
func NewID(now time.Time) string { return newID(now, cryptorand.Reader) }

// newID is the test seam behind NewID: an explicit randomness source lets a test pin the
// suffix. A short read from rand falls back to a zeroed suffix rather than failing — an id
// is best-effort unique, never a correctness gate.
func newID(now time.Time, rand io.Reader) string {
	buf := make([]byte, idRandomBytes)
	_, _ = io.ReadFull(rand, buf)
	return now.UTC().Format(fileLayout) + "-" + hex.EncodeToString(buf)
}

// Save writes rec to <dir>/<rec.Meta.ID>.json atomically (temp file in the same dir +
// renameretry.Rename), creating the directory if needed and stamping RecordVersion. The same ID
// overwrites its own file (update-in-place). Save never mints ids or edits Meta beyond the
// version stamp — cadence and metadata policy live with the caller. An id that is not a safe
// filename component is refused with ErrInvalidID: the write must stay inside s.dir even when
// the id travelled in from a record the user resumed by path.
func (s *Store) Save(rec Record) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save(rec)
}

// save is Save's body without the store lock, so Rename can hold that lock across its whole
// read-modify-write instead of dropping it between the read and the write. Callers must hold s.mu.
func (s *Store) save(rec Record) error {
	if err := validateID(rec.Meta.ID); err != nil {
		return err
	}
	if err := s.ensureDir(); err != nil {
		return err
	}
	rec.RecordVersion = RecordVersion
	data, err := json.Marshal(rec)
	if err != nil {
		return fmt.Errorf("apogee: encode session record: %w", err)
	}
	path := filepath.Join(s.dir, rec.Meta.ID+".json")
	if err := atomicWrite(path, data, s.setFileAccess); err != nil {
		return err
	}
	return nil
}

// List reads every *.json in the store to its Meta and returns them sorted UpdatedAt descending.
// It reads only each wrapped record's meta header (readMeta), never its transcript or session, so
// a listing costs a few hundred bytes per record however long the conversations are. That makes
// List lenient about the body: a record whose meta reads cleanly but whose bytes after it are
// damaged is listed, and only a Load of it fails. A file whose header does not read — corrupt
// before or in meta, too new (ErrRecordVersion), over maxRecordBytes, declaring an unsafe id, or
// a foreign file that wandered into the directory — is skipped, so one bad record never kills the
// browser. A missing store directory is an empty list, not an error.
func (s *Store) List() ([]Meta, error) {
	found, err := s.scan(s.readMeta)
	if err != nil {
		return nil, err
	}
	metas := make([]Meta, 0, len(found))
	for _, f := range found {
		metas = append(metas, f.meta)
	}
	return metas, nil
}

// stemmedMeta pairs a listed record's Meta with the filename stem it was read from. The two
// need not agree: vetMeta validates the id a record declares but never compares it to the
// path the record came from, so a copied file (a hand-made backup.json carrying a live
// record's id) declares an id that addresses ANOTHER file. Prune needs that distinction to
// avoid deleting the wrong record; List does not, and drops the stem again.
type stemmedMeta struct {
	stem string
	meta Meta
}

// scan reads every *.json in the store to its Meta through read, and returns them paired with
// their filename stems, sorted UpdatedAt descending. read decides how much of each file counts:
// List passes readMeta (the meta header alone), Prune passes loadMeta (the whole record), so a
// record with a damaged body is listed but never swept. A file read refuses is skipped, so one
// bad record never kills the browser. A missing store directory is an empty list, not an error.
func (s *Store) scan(read func(path string) (Meta, error)) ([]stemmedMeta, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("apogee: read sessions directory %q: %w", s.dir, err)
	}
	found := make([]stemmedMeta, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		meta, err := read(filepath.Join(s.dir, e.Name()))
		if err != nil {
			continue // soft-skip: corrupt or foreign files must not fail the whole list
		}
		found = append(found, stemmedMeta{stem: strings.TrimSuffix(e.Name(), ".json"), meta: meta})
	}
	sort.SliceStable(found, func(i, j int) bool {
		return found[i].meta.UpdatedAt.After(found[j].meta.UpdatedAt)
	})
	return found, nil
}

// Load returns the record stored under id (<dir>/<id>.json), wrapping a pre-plan bare
// envelope on the fly. The returned Record.Session is always resumable by the engine. An id
// that is not a safe filename component is refused with ErrInvalidID rather than read from
// outside the store — LoadPath is the deliberate way to read a record by path.
func (s *Store) Load(id string) (Record, error) {
	if err := validateID(id); err != nil {
		return Record{}, err
	}
	return s.loadPath(filepath.Join(s.dir, id+".json"))
}

// LoadPath returns the record at an explicit path — the read path --resume uses when given
// a file rather than an id. Legacy bare envelopes are wrapped identically to Load.
func (s *Store) LoadPath(path string) (Record, error) { return s.loadPath(path) }

// loadPath reads and decodes one record file whole, shared by Load, LoadPath, Rename, Prune's scan
// (loadMeta) and List's fallback for a file not in the wrapped header shape. A file whose
// stat reports more than maxRecordBytes is refused with ErrRecordTooLarge before a byte of it is
// read; the read itself is capped one byte past the limit so a file that grows between the stat
// and the read is refused the same way rather than handed to the decoder whole. Only a SUCCESSFUL
// stat can refuse: a stat error falls through to the read, whose own error stands ("open …: no
// such file" is what --resume's wording and the resume note carry).
func (s *Store) loadPath(path string) (Record, error) {
	if info, err := os.Stat(path); err == nil && info.Size() > maxRecordBytes {
		return Record{}, fmt.Errorf("apogee: read session %q: %w", path, ErrRecordTooLarge)
	}
	data, err := readRecordFile(path)
	if err != nil {
		return Record{}, fmt.Errorf("apogee: read session %q: %w", path, err)
	}
	return decodeRecord(data, path)
}

// loadMeta is scan's whole-record reader: the Meta of a file only when the entire record decodes.
// Prune sweeps through it, so retention never deletes a record whose body is damaged.
func (s *Store) loadMeta(path string) (Meta, error) {
	rec, err := s.loadPath(path)
	if err != nil {
		return Meta{}, err
	}
	return rec.Meta, nil
}

// readMeta is List's reader: a record file's Meta, decoded from its header without touching the
// transcript or session behind it. A file in the shape Save writes — an object whose first key is
// recordVersion and whose second is meta — is read that far and no further, under the same
// maxRecordBytes bounds loadPath has; a version above RecordVersion is refused with
// ErrRecordVersion. Every other shape (a legacy bare envelope, keys in another order, a header
// that does not decode, a non-object) falls back to loadPath's whole decode, so wrapLegacy and
// every refusal stay on that one path. Either way the Meta passes vetMeta.
func (s *Store) readMeta(path string) (Meta, error) {
	meta, isHeader, err := readMetaHeader(path)
	if err != nil {
		return Meta{}, err
	}
	if !isHeader {
		return s.loadMeta(path)
	}
	return vetMeta(meta, path)
}

// readMetaHeader opens path and decodes its wrapped-record header (decodeMetaHeader). isHeader is
// false when the file is not in that shape, the cue for readMeta to fall back to the whole decode;
// err is set only for a refusal that fallback would repeat: an oversize file, an open failure, or
// a too-new version.
func readMetaHeader(path string) (meta Meta, isHeader bool, err error) {
	if info, err := os.Stat(path); err == nil && info.Size() > maxRecordBytes {
		return Meta{}, false, fmt.Errorf("apogee: read session %q: %w", path, ErrRecordTooLarge)
	}
	f, err := os.Open(path)
	if err != nil {
		return Meta{}, false, fmt.Errorf("apogee: read session %q: %w", path, err)
	}
	defer func() { _ = f.Close() }()
	// The cap is loadPath's, so a file that grew after the stat is never streamed beyond what a
	// whole read would have buffered; a decode cut at it reads as no header, and the whole-decode
	// fallback then refuses the file with ErrRecordTooLarge.
	dec := boundedio.NewJSONDecoder(bufio.NewReader(f), maxRecordBytes)
	return decodeMetaHeader(dec)
}

// decodeMetaHeader reads `{"recordVersion":N,"meta":{…}` from dec and stops there, leaving the
// rest of the stream unread. isHeader is false, with no error, for any other opening.
func decodeMetaHeader(dec *json.Decoder) (meta Meta, isHeader bool, err error) {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return Meta{}, false, nil
	}
	if !nextKeyIs(dec, "recordVersion") {
		return Meta{}, false, nil
	}
	var version int
	if err := dec.Decode(&version); err != nil {
		return Meta{}, false, nil
	}
	if version > RecordVersion {
		return Meta{}, false, ErrRecordVersion
	}
	if !nextKeyIs(dec, "meta") {
		return Meta{}, false, nil
	}
	if err := dec.Decode(&meta); err != nil {
		return Meta{}, false, nil
	}
	return meta, true, nil
}

// nextKeyIs reports whether dec's next token is the object key want — matched exactly, where
// json.Unmarshal would fold case, so any spelling but Save's own takes the whole-decode path.
func nextKeyIs(dec *json.Decoder, want string) bool {
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	key, isKey := tok.(string)
	return isKey && key == want
}

// readRecordFile reads path whole under the maxRecordBytes cap (boundedio.ReadAll): a file
// exactly at the cap is read, one byte more is ErrRecordTooLarge, and no more than one byte past
// the cap is ever buffered. The open and read errors are the *os.PathError values os.ReadFile
// would have returned.
func readRecordFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	data, err := boundedio.ReadAll(f, maxRecordBytes)
	if errors.Is(err, boundedio.ErrTooLarge) {
		return nil, ErrRecordTooLarge
	}
	if err != nil {
		return nil, err
	}
	return data, nil
}

// Hold takes the live-instance hold on session id — the exclusive OS lock on <dir>/<id>.lock
// (platform.AcquireLock: kernel-owned, dropped with the holder's descriptor, so a crash leaves no
// stale state to judge — ADR 0034 D7) — and keeps it until release is called. It is the one
// mechanism behind "one live instance per session": the host that runs a session holds it for the
// session's whole life, and every door that would open the same record elsewhere — a --resume or
// --continue start, a /sessions delete or rename — asks Hold first and is refused with a *HeldError
// while the holder lives. A second Hold of the same id in ONE process is refused too, with this
// process's own pid: flock belongs to the open file description, not the process.
//
// An id that is not a safe filename component is refused with ErrInvalidID before it becomes a
// path, exactly as Delete refuses it. The store directory is created on the way (save's own order),
// since the lock file lives beside the record and a resumed record's hold may precede its first
// Save. Any failure other than a held lock is returned wrapped, naming the id; release is nil on
// every error and safe to call more than once on success.
func (s *Store) Hold(id string) (release func() error, err error) {
	if err := validateID(id); err != nil {
		return nil, err
	}
	return s.hold(id)
}

// hold is Hold's body past the id check, shared with Delete, Rename and SweepJournals, which have
// validated the id already. A hold taken is recorded in held until its release runs, so Rename can
// recognise the store's own hold.
//
// The lock is taken through platform.AcquireLockWait with holdContentionWait rather than refused on
// the first contended attempt: a watcher's ProbeHold holds the same lock, shared, for the length of
// one check, and a Hold that lands inside that window must not tell the user the session is open
// in another apogee. A live holder outlasts the wait and is refused exactly as before.
func (s *Store) hold(id string) (release func() error, err error) {
	if err := s.ensureDir(); err != nil {
		return nil, err
	}
	unlock, err := s.acquireHoldLock(id)
	if err != nil {
		var held *platform.LockHeldError
		if errors.As(err, &held) {
			return nil, &HeldError{ID: id, PID: held.PID, held: held}
		}
		return nil, fmt.Errorf("apogee: hold session %q: %w", id, err)
	}
	s.heldMu.Lock()
	if s.held == nil {
		s.held = make(map[string]struct{})
	}
	s.held[id] = struct{}{}
	s.heldMu.Unlock()
	// once keeps a second release from deleting a hold a later holder of the same id has since
	// recorded: the lock is dropped only once, so the map entry is too.
	var once sync.Once
	return func() error {
		once.Do(func() {
			unlock()
			s.heldMu.Lock()
			delete(s.held, id)
			s.heldMu.Unlock()
		})
		return nil
	}, nil
}

// acquireHoldLock takes the exclusive lock behind a hold of id. A shared store takes it through
// platform.AcquireLockWaitMode, which sets the lock file to sharedFilePerm and the share group on the
// held descriptor, so a watcher in the group can probe it; an owner-private store leaves the file as
// its create mode (lockFilePerm, 0600) made it.
func (s *Store) acquireHoldLock(id string) (release func(), err error) {
	if s.isShared {
		return platform.AcquireLockWaitMode(s.lockPath(id), holdContentionWait, sharedFilePerm, s.shareGID)
	}
	return platform.AcquireLockWait(s.lockPath(id), holdContentionWait)
}

// ensureDir creates the store directory when it is absent (dirPerm, the home with it when that is
// absent too) — save's and hold's first step. A shared store then brings the home's and the store
// directory's mode and group to the shared ones wherever they differ (shareDir): MkdirAll's mode is
// filtered by the umask and applies only to a directory it creates, so a directory an
// owner-private run made is re-moded here on the next write, while one already shared is left
// alone.
func (s *Store) ensureDir() error {
	if err := os.MkdirAll(s.dir, dirPerm); err != nil {
		return fmt.Errorf("apogee: create sessions directory %q: %w", s.dir, err)
	}
	if !s.isShared {
		return nil
	}
	if err := shareDir(filepath.Dir(s.dir), sharedHomePerm, s.shareGID); err != nil {
		return err
	}
	return shareDir(s.dir, sharedDirPerm, s.shareGID)
}

// chownDir and chmodDir are shareDir's directory chown and chmod: os.Chown and os.Chmod, swapped
// only by tests to observe which of them a directory needs.
var (
	chownDir = os.Chown
	chmodDir = os.Chmod
)

// shareDir hands directory path to group gid and sets its permission bits to perm, each only when
// it differs — a directory already shared that way is left alone, so one another user owns or one
// on a read-only mount (where either change fails) still serves. Special bits (setuid, setgid,
// sticky) are neither compared nor changed: a chmod carries over whichever of them the directory
// has. The group goes first: a chown by a non-root caller may clear mode bits, so the mode is
// re-read after one and is the last word. A failed stat, chown or chmod is returned wrapped,
// naming path.
func shareDir(path string, perm os.FileMode, gid int) error {
	wrap := func(err error) error {
		return fmt.Errorf("apogee: share sessions directory %q: %w", path, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return wrap(err)
	}
	if group, ok := fileGroup(info); !ok || group != gid {
		if err := chownDir(path, -1, gid); err != nil {
			return wrap(err)
		}
		if info, err = os.Stat(path); err != nil {
			return wrap(err)
		}
	}
	if info.Mode().Perm() == perm {
		return nil
	}
	special := info.Mode() & (os.ModeSetuid | os.ModeSetgid | os.ModeSticky)
	if err := chmodDir(path, perm|special); err != nil {
		return wrap(err)
	}
	return nil
}

// setFileAccess sets the mode — and, in a shared store, the group — of a file the store writes,
// explicitly on its open descriptor: filePerm for an owner-private store; sharedFilePerm and the
// share group for a shared one, the group first for shareDir's reason. It is the one place records
// (through atomicWrite) and journals take their access from.
func (s *Store) setFileAccess(file *os.File) error {
	if !s.isShared {
		return file.Chmod(filePerm)
	}
	if err := file.Chown(-1, s.shareGID); err != nil {
		return err
	}
	return file.Chmod(sharedFilePerm)
}

// holdsItself reports whether this store already holds id — the check Rename makes before taking a
// hold of its own. hold and Hold never consult it: a second flock in one process stays refused.
func (s *Store) holdsItself(id string) bool {
	s.heldMu.Lock()
	defer s.heldMu.Unlock()
	_, ok := s.held[id]
	return ok
}

// lockPath is the lock file a session's hold lives in, beside its record: <dir>/<id>.lock. scan
// reads *.json only, so the lock files never list as records.
func (s *Store) lockPath(id string) string { return filepath.Join(s.dir, id+".lock") }

// ProbeHold reports whether session id is held — its owner is running it — without ever holding it:
// the lock file is opened read-only and never created, written or truncated (platform.ProbeLock),
// so a watcher, which must never become a holder or a writer, can ask. A missing lock file reads as
// not held. pid is the holder's recorded process id when held (0 when unreadable): diagnostics
// only, as HeldError.PID is. A session this store holds itself reads as held too — the probe is a
// second open file description, which the store's own lock refuses like any other.
//
// An id that is not a safe filename component is refused with ErrInvalidID before it becomes a
// path. Any other failure is returned wrapped, naming the id.
func (s *Store) ProbeHold(id string) (held bool, pid int, err error) {
	if err := validateID(id); err != nil {
		return false, 0, err
	}
	held, pid, err = platform.ProbeLock(s.lockPath(id))
	if err != nil {
		return false, 0, fmt.Errorf("apogee: probe session %q: %w", id, err)
	}
	return held, pid, nil
}

// JournalPath names session id's Event journal, <dir>/<id>.events.jsonl, beside its record and
// its lock. It is a name only — it opens and checks nothing — so it is meant for ids the store
// handed out or Live listed; OpenJournal and RemoveJournal are the doors that validate an id
// before it touches the disk.
func (s *Store) JournalPath(id string) string { return filepath.Join(s.dir, id+journalSuffix) }

// OpenJournal creates session id's Event journal for writing, with the record's own file mode and
// group (setFileAccess), truncating whatever an earlier run of the same session left there. It is only ever
// called by the session's owner, UNDER the record's hold (Hold): the truncate is safe only there,
// since the hold is what guarantees no other live writer has the file open and no SweepJournals is
// mid-removal of it. The store directory already exists then — hold created it.
//
// An id that is not a safe filename component is refused with ErrInvalidID. Any other failure is
// returned wrapped, naming the path; the file is nil on every error.
func (s *Store) OpenJournal(id string) (*os.File, error) {
	if err := validateID(id); err != nil {
		return nil, err
	}
	path := s.JournalPath(id)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, filePerm)
	if err != nil {
		return nil, fmt.Errorf("apogee: open session journal %q: %w", path, err)
	}
	// O_CREATE's mode applies only to a file it creates: a journal an earlier run left behind
	// keeps its own mode and group unless they are set here, as atomicWrite sets the record's.
	if err := s.setFileAccess(file); err != nil {
		_ = file.Close()
		return nil, fmt.Errorf("apogee: set the mode of session journal %q: %w", path, err)
	}
	return file, nil
}

// RemoveJournal removes session id's Event journal — the owner's step when it releases the
// session. A journal that is not there is not an error, and neither is one a watcher holds open on
// Windows, where Go's open shares no delete and the removal fails with a sharing violation until
// the watcher lets go (isRemoveSharingError): the owner removes before it releases its hold (ADR
// 0103 decision 4), while the watcher closes only once it reads the hold free, so a retry here
// would wait on the watcher waiting on it. The journal left behind has a free lock, so Live never
// lists it and the next startup sweep collects it (SweepJournals). Only that sharing violation is
// tolerated: a removal an ACL refuses is returned like any other failure, so the owner reports it,
// rather than leaving behind unremarked a journal no sweep can remove. An id that is not a safe
// filename component is refused with ErrInvalidID.
func (s *Store) RemoveJournal(id string) error {
	if err := validateID(id); err != nil {
		return err
	}
	err := os.Remove(s.JournalPath(id))
	if err == nil || errors.Is(err, os.ErrNotExist) || isRemoveSharingError(err) {
		return nil
	}
	return fmt.Errorf("apogee: remove session journal %q: %w", id, err)
}

// LiveEntry is one session Live found running: an Event journal present and its lock held.
type LiveEntry struct {
	// ID is the session's id.
	ID string
	// PID is the owner's process id as its lock file recorded it, or 0 when unreadable.
	// Diagnostics only, as HeldError.PID is.
	PID int
	// JournalPath is the journal a watcher reads (JournalPath).
	JournalPath string
	// HasRecord reports whether <id>.json exists yet: a session born moments ago may be journalling
	// before its first Save.
	HasRecord bool
}

// Live lists the sessions running now: every id with an Event journal present AND a lock that
// ProbeHold finds held, in the directory listing's lexical order (chronological, for minted ids).
// Liveness is the probe, never the files' presence — .lock files outlive their runs, and a crashed
// owner's journal stays until SweepJournals removes it. Live only reads: it holds nothing and
// writes nothing, so a watcher may call it.
//
// A journal whose name does not yield a valid id is a foreign file and is skipped, as is one whose
// lock cannot be probed: neither is a session this reader can show. A missing store directory is
// an empty list, not an error.
func (s *Store) Live() ([]LiveEntry, error) {
	entries, err := s.journalEntries()
	if err != nil {
		return nil, err
	}
	live := make([]LiveEntry, 0, len(entries))
	for _, id := range entries {
		held, pid, err := s.ProbeHold(id)
		if err != nil || !held {
			continue // soft-skip: an unprobeable lock is not a session this reader can show
		}
		_, statErr := os.Stat(filepath.Join(s.dir, id+".json"))
		live = append(live, LiveEntry{
			ID:          id,
			PID:         pid,
			JournalPath: s.JournalPath(id),
			HasRecord:   statErr == nil,
		})
	}
	return live, nil
}

// ReadOnlyStore is a read-only view of a sessions directory this process does not own — a
// `sessions.watch-homes:` entry's (ADR 0103 decision 7). It answers List, Live and ProbeHold, and
// names the record and journal paths a watch reads by, and nothing else: no Save, Hold, Rename,
// Delete, Prune or journal sweep exists on it, so nothing in a watched home can be created,
// written, swept, truncated or held through it — by type, not by convention. It creates nothing
// either, not even the directory: a home with no sessions directory lists as empty.
type ReadOnlyStore struct {
	store *Store
}

// NewReadOnlyStore returns a read-only view of the sessions directory dir.
func NewReadOnlyStore(dir string) *ReadOnlyStore {
	return &ReadOnlyStore{store: NewStore(dir)}
}

// List is [Store.List] over the viewed directory: every record's Meta read from its header, newest
// first, a file whose header will not read skipped, a missing directory an empty list.
func (r *ReadOnlyStore) List() ([]Meta, error) { return r.store.List() }

// Live is [Store.Live] over the viewed directory: the sessions running there now, found by probe.
func (r *ReadOnlyStore) Live() ([]LiveEntry, error) { return r.store.Live() }

// ProbeHold is [Store.ProbeHold] over the viewed directory: it opens the lock file read-only and
// never creates, writes or truncates it.
func (r *ReadOnlyStore) ProbeHold(id string) (held bool, pid int, err error) {
	return r.store.ProbeHold(id)
}

// JournalPath names session id's Event journal in the viewed directory, as [Store.JournalPath]
// does. It is a name only, meant for ids List or Live handed out.
func (r *ReadOnlyStore) JournalPath(id string) string { return r.store.JournalPath(id) }

// RecordPath names session id's record in the viewed directory, <dir>/<id>.json — the path a watch
// reads it by. It is a name only, meant for ids List or Live handed out.
func (r *ReadOnlyStore) RecordPath(id string) string { return filepath.Join(r.store.dir, id+".json") }

// SweepJournals removes every Event journal whose session is no longer running — the startup
// journal sweep, the retention sweep's sibling. An owner removes its own journal at release
// (RemoveJournal); a journal still here with its lock free is an orphan of a run that crashed or
// was killed. It reports how many journals it removed.
//
// It is a step of its own, never part of Prune: Prune walks no directory for the zero Retention,
// while orphans must go under every policy. It reads the store directory when that exists and
// creates nothing when it does not.
//
// A journal whose lock ProbeHold finds held is kept. A free one is removed under the record's
// hold — taken only once the probe has said free, so a live owner is never contended — which
// closes the gap in which an owner starting the same session would Hold and OpenJournal between
// the probe and the removal: the hold makes the two take turns. A hold refused in that gap means
// an owner has just arrived, and its journal stays. A foreign file whose name is not a valid id is
// never touched. One failure does not abort the sweep — the first error is returned alongside the
// count of what did go.
func (s *Store) SweepJournals() (int, error) {
	ids, err := s.journalEntries()
	if err != nil {
		return 0, err
	}
	removed := 0
	var firstErr error
	note := func(err error) {
		if firstErr == nil {
			firstErr = err
		}
	}
	for _, id := range ids {
		held, _, err := s.ProbeHold(id)
		if err != nil {
			note(err)
			continue
		}
		if held {
			continue // its owner is running: a watcher may be reading this journal right now
		}
		release, err := s.hold(id)
		if err != nil {
			var arrived *HeldError
			if !errors.As(err, &arrived) {
				note(err)
			}
			continue
		}
		removeErr := os.Remove(s.JournalPath(id))
		_ = release()
		switch {
		case removeErr == nil:
			removed++
		case !errors.Is(removeErr, os.ErrNotExist):
			note(fmt.Errorf("apogee: sweep session journal %q: %w", id, removeErr))
		}
	}
	return removed, firstErr
}

// journalEntries lists the ids of the Event journals in the store directory, in the listing's
// lexical order, skipping any whose stem is not a valid id. A missing store directory is an empty
// list, not an error.
func (s *Store) journalEntries() ([]string, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("apogee: read sessions directory %q: %w", s.dir, err)
	}
	var ids []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), journalSuffix) {
			continue
		}
		id := strings.TrimSuffix(e.Name(), journalSuffix)
		if validateID(id) != nil {
			continue // a foreign file: never a session this store may list or remove
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// Delete removes the record file for id. An id that is not a safe filename component is
// refused with ErrInvalidID, so a record's declared id can never aim the browser's delete at a
// file outside the store.
//
// The record is held first (Hold), so a session another live apogee is running is refused with a
// *HeldError rather than deleted out from under it. The hold is released once the JSON is gone
// and only THEN is <id>.lock removed — the one place a lock file is ever unlinked (the stated
// exception in internal/platform/lock.go): its record is already gone, so a newcomer that locks the
// unlinked inode in the gap is holding a session that no longer exists, which is benign. The lock
// goes on every path, a missing record's included, so a failed delete leaves no lock behind; a
// lock that was never there is not an error.
//
// The session's Event journal goes with the record, under the same hold and before the lock:
// best-effort and silent, so Delete's result is the record's alone — a journal that is not there,
// or that could not be removed, never changes what Delete returns (SweepJournals collects a
// leftover at the next start, its lock being free).
func (s *Store) Delete(id string) error {
	if err := validateID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	release, err := s.hold(id)
	if err != nil {
		return err
	}
	removeErr := os.Remove(filepath.Join(s.dir, id+".json"))
	_ = os.Remove(s.JournalPath(id)) // best-effort by contract: the record's removal is the result
	_ = release()
	if err := os.Remove(s.lockPath(id)); err != nil && !errors.Is(err, os.ErrNotExist) && removeErr == nil {
		return fmt.Errorf("apogee: delete session %q: remove its lock: %w", id, err)
	}
	if removeErr != nil {
		return fmt.Errorf("apogee: delete session %q: %w", id, removeErr)
	}
	return nil
}

// Retention is the session store's pruning policy: records not updated within MaxAge go, and
// only the newest MaxCount survive. A zero field is that rule switched off, so the zero
// Retention prunes nothing — retention is opt-in, and a caller that configured neither knob
// keeps every session it ever wrote. Prune then walks no directory, but that no longer makes an
// unconfigured start free of disk reads: the orphan-journal sweep (SweepJournals) is a separate
// step that reads the store directory, when it exists, under every policy.
type Retention struct {
	MaxAge   time.Duration // discard records last updated before now-MaxAge; zero = no age rule
	MaxCount int           // keep only this many newest records; zero = no count rule
}

// Prune applies r to the store and reports how many records it removed. Candidates are the
// records that decode whole (scan through loadMeta), newest first: a corrupt or foreign file is
// never deleted, nor is a record whose body is damaged behind a readable header (which List still
// shows), and neither is a file whose name disagrees with the id the record inside it declares —
// deleting by that id would take out the OTHER record, the live one the sweep meant to keep. MaxAge discards
// records last updated before now-MaxAge; MaxCount then keeps the newest N. An id in keep is
// never deleted, but it still occupies one of those N slots: the session being resumed is
// retained, not exempted from the budget. Deletion goes through Delete, so the store lock, the
// id validation and the live-instance hold apply — a record another apogee is running is refused
// (*HeldError) and left standing, never swept out from under it. One failed delete does not abort
// the sweep — the first error is returned alongside the count of what did go.
func (s *Store) Prune(r Retention, keep ...string) (int, error) {
	if r.MaxAge <= 0 && r.MaxCount <= 0 {
		return 0, nil
	}
	found, err := s.scan(s.loadMeta)
	if err != nil {
		return 0, err
	}
	kept := make(map[string]bool, len(keep))
	for _, id := range keep {
		kept[id] = true
	}
	// The clock is read unconditionally, not just under MaxAge: it is the one seam between the
	// scan and the delete loop, so reading it on every sweep is what lets a test perturb the
	// store mid-sweep on a MaxCount-only run too. Deliberate, not dead work.
	now := s.now().UTC()
	var cutoff time.Time
	if r.MaxAge > 0 {
		cutoff = now.Add(-r.MaxAge)
	}
	// Every kept record present in the store reserves one of MaxCount's slots up front, so
	// retaining it costs the oldest record that would otherwise have filled that slot rather
	// than raising the budget to N+1.
	budget := r.MaxCount
	for _, f := range found {
		if f.stem == f.meta.ID && kept[f.meta.ID] {
			budget--
		}
	}
	if budget < 0 {
		budget = 0
	}
	removed := 0
	var firstErr error
	for _, f := range found {
		if f.stem != f.meta.ID {
			continue // this file does not own the id it declares: deleting by it would hit another record
		}
		if kept[f.meta.ID] {
			continue // the session being resumed is never swept out from under its own run
		}
		expired := r.MaxAge > 0 && f.meta.UpdatedAt.Before(cutoff)
		overflow := r.MaxCount > 0 && budget <= 0
		if !expired && !overflow {
			budget--
			continue
		}
		if err := s.Delete(f.meta.ID); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		removed++
	}
	return removed, firstErr
}

// Rename sets a stored session's Title and re-stamps its UpdatedAt, persisting through the
// same atomic write. Renaming a legacy bare envelope upgrades it to a wrapped record.
//
// The read and the write happen under ONE hold of the store lock, which is the point: a Save that
// slipped between them would be overwritten by the record this call read before it — reverting the
// session by a whole Turn, since Save replaces the record wholesale (audit 2026-08-01). The store
// lock is the floor inside one process; across processes the record is held first, as Delete holds
// it, so a rename of a session another live apogee is running is refused with a *HeldError rather
// than rolling that instance's next Save back by the same Turn (audit 2026-09-20). The one hold
// honoured is this store's own: the live session its host holds for the session's whole life
// (Hold) is renamed under that hold, since a second flock from the same process would refuse it.
func (s *Store) Rename(id, title string) error {
	if err := validateID(id); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.holdsItself(id) {
		release, err := s.hold(id)
		if err != nil {
			return err
		}
		defer func() { _ = release() }()
	}
	rec, err := s.loadPath(filepath.Join(s.dir, id+".json"))
	if err != nil {
		return err
	}
	rec.Meta.Title = title
	rec.Meta.UpdatedAt = s.now().UTC()
	return s.save(rec)
}

// decodeRecord turns raw file bytes into a Record whose Meta has passed vetMeta.
func decodeRecord(data []byte, path string) (Record, error) {
	rec, err := decodeAnyRecord(data, path)
	if err != nil {
		return Record{}, err
	}
	meta, err := vetMeta(rec.Meta, path)
	if err != nil {
		return Record{}, err
	}
	rec.Meta = meta
	return rec, nil
}

// vetMeta refuses a decoded Meta whose id could not address a file inside a store. The id is the
// only Meta field that becomes a path — every later Save and Delete names <id>.json — so a file
// that declares a hostile id is rejected here, at the door, rather than trusted by the writers
// downstream. List soft-skips such a file like any other it cannot read.
//
// ParentID is held to the same rule but with the opposite outcome: it names another record, and a
// value that could not be a record's id is cleared instead of refusing the file, since a fork
// with an unusable parent is still a whole session. Both rules live here, on the one path the
// whole decode (decodeRecord: Load, LoadPath, Prune) and List's header read (readMeta) share, so
// the browser's list, an id resume and a path resume all see the same cleared pointer rather than
// only one of them.
func vetMeta(meta Meta, path string) (Meta, error) {
	if err := validateID(meta.ID); err != nil {
		return Meta{}, fmt.Errorf("apogee: session %q: %w", path, err)
	}
	if meta.ParentID != "" && validateID(meta.ParentID) != nil {
		meta.ParentID = ""
	}
	return meta, nil
}

// decodeAnyRecord decodes either on-disk shape. It first sniffs for the recordVersion
// key: present means a wrapper (version-checked here — this layer's forward-reject);
// absent but carrying a bare domain.Session's Version/State keys means a pre-plan file,
// wrapped with synthetic metadata so legacy sessions still list, load, and resume.
func decodeAnyRecord(data []byte, path string) (Record, error) {
	var probe map[string]json.RawMessage
	if err := json.Unmarshal(data, &probe); err != nil {
		return Record{}, fmt.Errorf("apogee: decode session %q: %w", path, err)
	}
	if _, wrapped := probe["recordVersion"]; !wrapped {
		return wrapLegacy(data, probe, path)
	}
	var rec Record
	if err := json.Unmarshal(data, &rec); err != nil {
		return Record{}, fmt.Errorf("apogee: decode session record %q: %w", path, err)
	}
	if rec.RecordVersion > RecordVersion {
		return Record{}, ErrRecordVersion
	}
	return rec, nil
}

// wrapLegacy adapts a pre-plan bare domain.Session file — {"Version":N,"State":...} — into
// a Record: synthetic Meta (id and title from the filename stem, timestamps from the file
// mtime, workspace unknown), empty Transcript (no scrollback was recorded), and the
// untouched Session. A JSON object that is neither a wrapper nor an envelope is rejected so
// stray files are not silently accepted as sessions.
func wrapLegacy(data []byte, probe map[string]json.RawMessage, path string) (Record, error) {
	_, hasVersion := probe["Version"]
	_, hasState := probe["State"]
	if !hasVersion || !hasState {
		return Record{}, fmt.Errorf("apogee: %q is neither a session record nor a legacy envelope", path)
	}
	var sess domain.Session
	if err := json.Unmarshal(data, &sess); err != nil {
		return Record{}, fmt.Errorf("apogee: decode legacy session %q: %w", path, err)
	}
	stem := strings.TrimSuffix(filepath.Base(path), ".json")
	when := legacyTime(path)
	return Record{
		RecordVersion: RecordVersion,
		Meta: Meta{
			ID:        stem,
			Title:     "Session " + stem,
			CreatedAt: when,
			UpdatedAt: when,
		},
		Session: sess,
	}, nil
}

// legacyTime reads a legacy file's mtime as its synthetic created/updated stamp; a stat
// failure degrades to the zero time rather than failing the load.
func legacyTime(path string) time.Time {
	if info, err := os.Stat(path); err == nil {
		return info.ModTime().UTC()
	}
	return time.Time{}
}

// atomicWrite writes data to a temp file in path's directory and renames it into place, so
// a reader never observes a partially-written record and a crash leaves no truncated file.
// The temp file is removed on any failure and never survives a successful rename. The rename
// goes through renameretry.Rename, which on Windows waits out a reader holding the record open
// instead of failing the save on it. setAccess sets the temp file's mode and group
// (Store.setFileAccess) before a byte is written, so the record is never readable beyond them,
// not even as a temp file.
func atomicWrite(path string, data []byte, setAccess func(*os.File) error) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".apogee-session-*.tmp")
	if err != nil {
		return fmt.Errorf("apogee: create temp session file in %q: %w", dir, err)
	}
	tmpName := tmp.Name()
	// Remove the temp file on every path except a successful rename (where it no longer
	// exists, so Remove is a harmless no-op).
	defer func() { _ = os.Remove(tmpName) }()
	if err := setAccess(tmp); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("apogee: set the mode of temp session file %q: %w", tmpName, err)
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("apogee: write temp session file %q: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("apogee: close temp session file %q: %w", tmpName, err)
	}
	if err := renameretry.Rename(tmpName, path); err != nil {
		return fmt.Errorf("apogee: rename session file into %q: %w", path, err)
	}
	return nil
}
