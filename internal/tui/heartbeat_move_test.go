package tui

import (
	"fmt"
	"go/ast"
	"reflect"
	"testing"

	"github.com/airiclenz/apogee/internal/domain"
	"github.com/airiclenz/apogee/internal/heartbeat"
)

// fieldFate is what one server move does with one heartbeatState field of the server left.
type fieldFate int

const (
	// fateDropped: the move returns the field's zero value.
	fateDropped fieldFate = iota
	// fateKept: the move carries the field across unchanged.
	fateKept
	// fateSet: the move writes a value of its own, whatever the field held.
	fateSet
)

func (f fieldFate) String() string {
	switch f {
	case fateKept:
		return "kept"
	case fateSet:
		return "set"
	default:
		return "dropped"
	}
}

// serverMoveFate is one heartbeatState field's fate on each server move, and why.
type serverMoveFate struct {
	onSwitch, onFallback, onBind fieldFate
	why                          string
}

// on is the field's fate on move.
func (f serverMoveFate) on(move serverMove) fieldFate {
	switch move {
	case moveFallback:
		return f.onFallback
	case moveBind:
		return f.onBind
	default:
		return f.onSwitch
	}
}

// serverMoves lists every move [heartbeatState.leave] knows, with the Model method that takes it.
var serverMoves = []struct {
	name   string
	move   serverMove
	caller string
}{
	{"moveSwitch", moveSwitch, "foldServerSwitch"},
	{"moveFallback", moveFallback, "followFallback"},
	{"moveBind", moveBind, "foldServerBind"},
}

// heartbeatMoveFates records, for every heartbeatState field, what each server move does with it.
var heartbeatMoveFates = map[string]serverMoveFate{
	"gen": {fateKept, fateKept, fateKept,
		"the caller arms the fresh chain off it (armBeat), and that bump is what retires the old chain"},
	"inFlight": {fateDropped, fateKept, fateKept,
		"the switch retires the chain it describes; the fallback and the bind leave it to armBeat"},
	"wanted": {fateDropped, fateDropped, fateKept,
		"a request for a beat of a retired chain; the bind leaves it to the chain's landing"},
	"sendPending": {fateDropped, fateDropped, fateDropped,
		"the ⏎ asked about the server left, so the message stays in the box to send again"},
	"sendDraft": {fateDropped, fateDropped, fateDropped,
		"belongs to the pending send every move drops"},
	"sendDue": {fateDropped, fateDropped, fateDropped,
		"belongs to the pending send every move drops"},
	"failures": {fateDropped, fateDropped, fateKept,
		"evidence about the server left; a pre-bound session has no evidence to clear"},
	"offline": {fateDropped, fateDropped, fateKept,
		"evidence about the server left; a pre-bound session has no evidence to clear"},
	"loading": {fateDropped, fateDropped, fateKept,
		"evidence about the server left; a pre-bound session has no evidence to clear"},
	"everOnline": {fateDropped, fateKept, fateKept,
		"a switch believes the new server's first failure; a fallback keeps the debounce"},
	"switched": {fateSet, fateKept, fateKept,
		"a switch marks the session as moved, and no move ever clears the mark"},
	"reported": {fateDropped, fateDropped, fateKept,
		"nothing has been published about the server a move joins; its caller reports up and clears it again"},
	"reportedState": {fateDropped, fateDropped, fateKept,
		"pairs with reported"},
	"lastFailure": {fateDropped, fateDropped, fateKept,
		"words about the server left"},
	"models": {fateDropped, fateDropped, fateKept,
		"the offering goes with the server that advertised it; followFallback restates the fallback's"},
	"observedModel": {fateDropped, fateDropped, fateKept,
		"a switch binds from its first beat; followFallback restates it from the fallback's own beat"},
	"observedWindow": {fateDropped, fateDropped, fateKept,
		"a switch binds from its first beat; followFallback restates it from the fallback's own beat"},
	"observedDialect": {fateDropped, fateDropped, fateKept,
		"a switch binds from its first beat; followFallback restates it from the fallback's own beat"},
	"effort": {fateDropped, fateDropped, fateKept,
		"a switch reads the new server's dial from its first beat; followFallback restates the fallback's"},
	"pendingRebind": {fateDropped, fateKept, fateKept,
		"a switch's deferred change described the server left; followFallback replaces it with its settle"},
	"lastRebindFailed": {fateDropped, fateDropped, fateKept,
		"the failed target was the server left's (adr-0024-amend-1111)"},
	"firstContactLines": {fateDropped, fateKept, fateKept,
		"a switch supersedes the first-contact lines; the fallback writes no binding note of its own"},
}

// filledHeartbeat is a heartbeatState with every field off its zero value, so a move that keeps a
// field is told apart from one that drops it.
func filledHeartbeat() heartbeatState {
	return heartbeatState{
		gen:               7,
		inFlight:          true,
		wanted:            true,
		sendPending:       true,
		sendDraft:         "held draft",
		sendDue:           true,
		failures:          2,
		offline:           true,
		loading:           true,
		everOnline:        true,
		switched:          true,
		reported:          true,
		reportedState:     heartbeat.Rejected,
		lastFailure:       "connection refused",
		models:            []heartbeat.ModelSummary{{ID: "left-model"}},
		observedModel:     "left-model",
		observedWindow:    8192,
		observedDialect:   domain.EffortDialectKwargs,
		effort:            domain.EffortSupport{Supported: true},
		pendingRebind:     &rebindIntent{model: "deferred-model"},
		lastRebindFailed:  "failed-model",
		firstContactLines: []firstContactLine{{kind: kindServerSwitch, text: "connected: left-model"}},
	}
}

// fieldText renders one field's value, unexported fields included, for an equality check.
func fieldText(value reflect.Value) string {
	return fmt.Sprintf("%#v", value)
}

func TestServerMoveClassifiesEveryHeartbeatField(t *testing.T) {
	t.Parallel()
	fields := reflect.VisibleFields(reflect.TypeFor[heartbeatState]())

	t.Run("every field has a fate", func(t *testing.T) {
		names := map[string]bool{}
		for _, field := range fields {
			names[field.Name] = true
			if _, ok := heartbeatMoveFates[field.Name]; !ok {
				t.Errorf("heartbeatState.%s has no fate: record in heartbeatMoveFates what each server move "+
					"does with it, and make heartbeatState.leave do it", field.Name)
			}
		}
		for name := range heartbeatMoveFates {
			if !names[name] {
				t.Errorf("heartbeatMoveFates entry %s is stale: heartbeatState has no such field", name)
			}
		}
	})

	t.Run("the filled state sets every field", func(t *testing.T) {
		filled := reflect.ValueOf(filledHeartbeat())
		for i, field := range fields {
			if filled.Field(i).IsZero() {
				t.Errorf("filledHeartbeat leaves %s at its zero value, so its fate goes unchecked", field.Name)
			}
		}
	})

	for _, tc := range serverMoves {
		t.Run(tc.name, func(t *testing.T) {
			filled := filledHeartbeat()
			fromFilled := reflect.ValueOf(filled.leave(tc.move))
			fromZero := reflect.ValueOf(heartbeatState{}.leave(tc.move))
			before := reflect.ValueOf(filled)
			for i, field := range fields {
				fate := heartbeatMoveFates[field.Name].on(tc.move)
				if got := leaveFate(before.Field(i), fromFilled.Field(i), fromZero.Field(i)); got != fate {
					t.Errorf("leave(%s) %s heartbeatState.%s, want %s", tc.name, got, field.Name, fate)
				}
			}
		})
	}

	t.Run("every move goes through leave", checkServerMoveCallers)
}

// leaveFate reads what a move did with one field from its value before the move, after a move
// from the filled state, and after a move from the zero state.
func leaveFate(before, fromFilled, fromZero reflect.Value) fieldFate {
	switch {
	case !fromZero.IsZero():
		return fateSet
	case fromFilled.IsZero():
		return fateDropped
	case fieldText(fromFilled) == fieldText(before):
		return fateKept
	default:
		return fateSet
	}
}

// checkServerMoveCallers checks that each move's Model method calls m.hb.leave with its move, and
// that no other Model method assigns m.hb wholesale.
func checkServerMoveCallers(t *testing.T) {
	methods := packageMethods(t)

	callers := map[string]bool{}
	for _, tc := range serverMoves {
		callers[tc.caller] = true
		fn, ok := methods[tc.caller]
		if !ok {
			t.Errorf("no Model method %s takes %s", tc.caller, tc.name)
			continue
		}
		if !callsLeave(fn, tc.name) {
			t.Errorf("%s does not call m.hb.leave(%s)", tc.caller, tc.name)
		}
	}

	for name, fn := range methods {
		if assignsHeartbeat(fn) && !callers[name] {
			t.Errorf("%s assigns m.hb wholesale: only a server move does, through heartbeatState.leave", name)
		}
	}
}

// callsLeave reports that fn calls <receiver>.hb.leave(move).
func callsLeave(fn *ast.FuncDecl, move string) bool {
	if len(fn.Recv.List[0].Names) == 0 {
		return false
	}
	receiver := receiverName(fn)
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok || len(call.Args) != 1 {
			return !found
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || sel.Sel.Name != "leave" || !isReceiverHeartbeat(sel.X, receiver) {
			return !found
		}
		if arg, ok := call.Args[0].(*ast.Ident); ok && arg.Name == move {
			found = true
		}
		return !found
	})
	return found
}

// assignsHeartbeat reports that fn assigns <receiver>.hb as a whole.
func assignsHeartbeat(fn *ast.FuncDecl) bool {
	if fn.Body == nil || len(fn.Recv.List[0].Names) == 0 {
		return false
	}
	receiver := receiverName(fn)
	found := false
	ast.Inspect(fn.Body, func(n ast.Node) bool {
		assign, ok := n.(*ast.AssignStmt)
		if !ok {
			return !found
		}
		for _, lhs := range assign.Lhs {
			if isReceiverHeartbeat(lhs, receiver) {
				found = true
			}
		}
		return !found
	})
	return found
}

// isReceiverHeartbeat reports that expr is exactly <receiver>.hb.
func isReceiverHeartbeat(expr ast.Expr, receiver string) bool {
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "hb" {
		return false
	}
	id, ok := sel.X.(*ast.Ident)
	return ok && id.Name == receiver
}
