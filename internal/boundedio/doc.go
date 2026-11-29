// Package boundedio holds the size-limited readers every whole-body read and JSON decoder in
// apogee goes through, so a peer — a model server, an MCP server, a webhook, a file in a cloned
// workspace — can never make apogee hold more bytes than its caller chose to accept.
//
// It is a leaf: it imports the standard library only, so any package can use it without a cycle.
//
// Three readers cover every whole-read shape, and each takes its cap as a plain byte count:
//
//   - [ReadAll] refuses: past the cap it returns an error wrapping [ErrTooLarge].
//   - [ReadPrefix] truncates: it keeps the first max bytes and reports whether more followed.
//   - [NewJSONDecoder] refuses mid-stream: the decoder fails with [ErrTooLarge] once it has read
//     more than the cap, rather than with the unexpected EOF a bare io.LimitReader would give.
//
// # Sizing a cap
//
// The package sets no cap and offers no policy of its own. Each caller owns its cap as a named
// constant beside its call, sized so the largest legitimate input fits on the smallest box apogee
// is built for (a Raspberry Pi 4 or 5, docs/manual/building.md) while a hostile or runaway input
// is cut long before it can exhaust that box's memory. The precedents set the scale: a context
// file is refused whole past 10 MiB (ADR 0026 amendment of 2026-11-28), write_file's undo capture
// stops at 64 MiB (ADR 0051 amendment of 2026-11-28), and an MCP message is capped at 4 MiB
// (ADR 0111 amendment of 2026-11-09). Keep each existing cap's value and its overflow behaviour
// when a read moves onto this package; a new cap names the input it was sized for.
//
// # Files
//
//   - doc.go — this package overview, the sizing rule and the file map.
//   - boundedio.go — ErrTooLarge, ReadAll, ReadPrefix, NewJSONDecoder and the capped reader
//     beneath ReadAll and the decoder.
package boundedio
