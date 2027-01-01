// Package gateway wires manifest, policy, connector and audit into one pipeline.
//
// Order of a call, and why:
//
//  1. look up the tool
//  2. Admit    (rate limit, tier switch)  - counts the attempt even if the tool is unknown or the call invalid,
//     then the scope of the grant
//  3. validate arguments against the manifest
//     and read the player's group and the time for the limits that count (core.Tool.CapsAt)
//  4. Confirm  (tools marked confirm need the player's approval; claims it)
//  5. Reserve  (cooldown, daily caps of the player, daily caps of the game)
//  6. call the backend
//  7. Settle   (keep the reservation and the claimed approval when the game acted or may have,
//     release them when it certainly did not)
//  8. audit    (every outcome, including denials)
package gateway

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"sync/atomic"
	"time"

	"github.com/Moustafa-Elgammal/gamewarden/internal/audit"
	"github.com/Moustafa-Elgammal/gamewarden/internal/confirm"
	"github.com/Moustafa-Elgammal/gamewarden/internal/connector"
	"github.com/Moustafa-Elgammal/gamewarden/internal/core"
	"github.com/Moustafa-Elgammal/gamewarden/internal/manifest"
	"github.com/Moustafa-Elgammal/gamewarden/internal/policy"
	"github.com/Moustafa-Elgammal/gamewarden/internal/tracing"

	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
	"go.opentelemetry.io/otel/trace/noop"
)

// Service executes tool calls.
type Service struct {
	tools    atomic.Pointer[map[string]core.Tool] // swapped whole by SetManifest, never mutated
	policy   policy.Policy
	conn     connector.Connector
	audit    audit.Auditor
	confirm  confirm.Store   // nil: tools that need confirmation fail closed
	obs      Observer        // nil: no metrics
	economy  EconomyRecorder // nil: no daily totals
	groups   Groups          // nil: tools with limits by group fail closed
	now      func() time.Time
	named    atomic.Pointer[[]string] // the groups of the manifest
	maxScope core.Scope               // caps every principal's scope; empty means no cap
	tp       trace.TracerProvider
	tracer   trace.Tracer

	bookkeeping time.Duration // bookkeepingTimeout, shorter in tests
	game        time.Duration // gameTimeout, shorter in tests
}

// WithTracerProvider traces every call: one gamewarden.call span with a child span per stage.
// Without it the gateway uses the no-op tracer. Spans carry only the attributes listed in
// internal/tracing, never arguments, results or messages.
func WithTracerProvider(tp trace.TracerProvider) Option {
	return func(s *Service) {
		if tp != nil {
			s.tp = tp
		}
	}
}

// Observer is told about every finished call. It must not block. tool is the manifest name,
// or core.UnknownTool when the name is not in the manifest (so it is safe as a metric label).
// outcome is "ok" or one of core.Codes. A code that only the game client knows is "client_error".
type Observer interface {
	ObserveCall(tool, outcome string, d time.Duration)
}

// GameObserver is an Observer that is also told how much of a tool all players together used today, and the
// limits for that.
type GameObserver interface {
	ObserveGameUse(tool string, u policy.GameUse) // what a Reserve of an action tool saw
	ObserveTools(tools []core.Tool)               // the manifest, at the start and after each change
}

// WithObserver reports every call to o. It does not change what a call does.
func WithObserver(o Observer) Option { return func(s *Service) { s.obs = o } }

// Option customizes a Service.
type Option func(*Service)

// WithMaxScope caps what any principal may do, whatever its grant says. ScopeCoach makes the
// gateway read only for everyone, which is how a pilot starts. Empty or ScopeOperator changes
// nothing.
func WithMaxScope(max core.Scope) Option { return func(s *Service) { s.maxScope = max } }

// Capped returns p with its scope limited by WithMaxScope. Front doors call it before they
// decide which tools to list, so the list matches what Call will allow.
func (s *Service) Capped(p core.Principal) core.Principal {
	p.Scope = p.Scope.Cap(s.maxScope)
	return p
}

// WithConfirmations sets where player confirmations live. Without it, tools
// marked confirm are refused with confirmation_unavailable.
func WithConfirmations(c confirm.Store) Option { return func(s *Service) { s.confirm = c } }

// Groups tells the group of a player, "" for none. groups.Cache implements it.
type Groups interface {
	Group(ctx context.Context, tenant, player string) (string, error)
}

// WithGroups sets where the groups of players come from. Without it, tools that have limits by group are
// refused with policy_unavailable.
func WithGroups(g Groups) Option { return func(s *Service) { s.groups = g } }

// New builds a Service from a validated manifest.
func New(m *manifest.Manifest, p policy.Policy, c connector.Connector, a audit.Auditor, opts ...Option) *Service {
	s := &Service{policy: p, conn: c, audit: a, now: time.Now, tp: noop.NewTracerProvider(), bookkeeping: bookkeepingTimeout, game: gameTimeout}
	s.SetManifest(m)
	for _, o := range opts {
		o(s)
	}
	s.tracer = s.tp.Tracer(tracing.Name)
	if o, ok := s.obs.(GameObserver); ok {
		o.ObserveTools(m.Tools)
	}
	return s
}

// SetManifest replaces the tool set. It is safe to call while calls are running: a call that
// already looked up its tool finishes with the version it started with, and the next call
// sees the new set. The manifest must already be validated.
func (s *Service) SetManifest(m *manifest.Manifest) {
	tools := make(map[string]core.Tool, len(m.Tools))
	for _, t := range m.Tools {
		tools[t.Name] = t
	}
	s.tools.Store(&tools)
	s.named.Store(&m.Groups)
	if o, ok := s.obs.(GameObserver); ok {
		o.ObserveTools(m.Tools)
	}
}

// HasGroup reports whether the active manifest names a group of players.
func (s *Service) HasGroup(name string) bool { return slices.Contains(*s.named.Load(), name) }

// Tools lists the tools sorted by name.
func (s *Service) Tools() []core.Tool {
	tools := *s.tools.Load()
	out := make([]core.Tool, 0, len(tools))
	for _, t := range tools {
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// Call runs one tool call for a principal. It never returns a Go error for an
// expected failure; those come back as a Result the agent can read.
func (s *Service) Call(ctx context.Context, p core.Principal, name string, raw json.RawMessage) core.Result {
	p = s.Capped(p)
	ctx, span := s.tracer.Start(ctx, "gamewarden.call", trace.WithAttributes(
		tracing.AttrTenant.String(p.TenantID), tracing.AttrPlayer.String(p.PlayerID)))
	defer span.End()
	if s.obs == nil {
		return s.call(ctx, p, name, raw)
	}
	start := time.Now()
	res := s.call(ctx, p, name, raw)
	tool := name
	if _, ok := (*s.tools.Load())[name]; !ok {
		tool = core.UnknownTool
	}
	s.obs.ObserveCall(tool, outcomeLabel(res), time.Since(start))
	return res
}

// outcomeLabel keeps the label to a fixed set. A game client chooses its own codes, and each new one
// would be a new time series.
func outcomeLabel(r core.Result) string {
	if r.OK {
		return "ok"
	}
	if _, known := core.LookupCode(r.Code); !known {
		return "client_error"
	}
	return r.Code
}

func (s *Service) call(ctx context.Context, p core.Principal, name string, raw json.RawMessage) core.Result {
	argsHash := audit.HashArgs(raw)
	span := trace.SpanFromContext(ctx)
	span.SetAttributes(tracing.AttrArgsSHA.String(argsHash), tracing.AttrTool.String(core.UnknownTool))
	// record writes the one audit event of the call and puts the same outcome on the call span.
	// Only an infrastructure failure (outcome error) is a span error; a denial is expected.
	record := func(t core.Tool, outcome, code string) {
		span.SetAttributes(tracing.AttrOutcome.String(outcome))
		if code != "" {
			span.SetAttributes(tracing.AttrCode.String(code))
		}
		switch outcome {
		case "error":
			span.SetStatus(codes.Error, code)
		case "denied":
			span.SetAttributes(tracing.AttrDenied.Bool(true))
		}
		actx, as := s.tracer.Start(ctx, "gamewarden.audit")
		actx, stop := s.detached(actx)
		defer stop()
		tool := t.Name
		if tool == "" { // never the text the agent sent
			tool = core.UnknownTool
		}
		s.audit.Record(actx, audit.Event{
			Time: nowUTC(), Tenant: p.TenantID, Player: p.PlayerID, Tool: tool,
			Tier: string(t.Tier), Outcome: outcome, Code: code, ArgsSHA: argsHash,
		})
		as.End()
	}

	t, ok := (*s.tools.Load())[name]
	if ok {
		span.SetAttributes(tracing.AttrTool.String(t.Name), tracing.AttrTier.String(string(t.Tier)))
	}
	// Every attempt counts against the rate limit, also one that has no chance: a name that is not in
	// the manifest, a sensitive tool and a tool outside the grant. All three count the same way, as a read
	// of an unknown tool. Otherwise the limit or a kill switch would tell an agent which hidden tools exist.
	counted := t
	if !ok || t.Tier == core.TierSensitive || !p.Scope.Allows(t.Tier) {
		counted = core.Tool{Name: core.UnknownTool, Tier: core.TierRead}
	}
	sctx, st := s.tracer.Start(ctx, "gamewarden.admit")
	d, err := s.policy.Admit(sctx, p, counted)
	if err == nil && d.Allowed && t.Tier == core.TierSensitive {
		d = policy.TierDisabled(t.Name)
	}
	endStage(st, err, d.Allowed, d.Code)
	if err != nil { // policy store down: fail closed for actions, and for reads too in M0
		record(t, "error", "policy_unavailable")
		return core.Denied("policy_unavailable", "safety checks are unavailable, try again later")
	}
	if !d.Allowed {
		record(t, "denied", d.Code)
		return core.Denied(d.Code, d.Message)
	}
	if !ok {
		record(t, "denied", "unknown_tool")
		return core.Denied("unknown_tool", fmt.Sprintf("no tool named %.64q. List tools first.", name))
	}
	// A coach grant cannot call action tools, whatever the agent was shown.
	if !p.Scope.Allows(t.Tier) {
		record(t, "denied", "scope_insufficient")
		return core.Denied("scope_insufficient", fmt.Sprintf("%s changes the game, but the player only allowed read-only coaching. Ask the player to grant operator access.", name))
	}

	_, st = s.tracer.Start(ctx, "gamewarden.validate")
	args, amount, verr := Validate(t, raw)
	endStage(st, nil, verr == nil, "invalid_arguments")
	if verr != nil {
		record(t, "denied", "invalid_arguments")
		return core.Denied("invalid_arguments", verr.Error())
	}

	// From here on t is a copy with the limits that count for this player now. This comes before the gate, so a store
	// that fails uses up no approval. Validate saw the same: other limits exist only where caps has one.
	if t.Caps, err = s.capsFor(ctx, p, t); err != nil {
		slog.Error("the group of a player is not known, so a call was refused", "tool", t.Name, "err", err)
		record(t, "error", "policy_unavailable")
		return core.Denied("policy_unavailable", "safety checks are unavailable, try again later")
	}

	// Confirmation gate: a call that needs the player's approval stops here until it has one.
	claim := ""
	if t.Confirm {
		var stop *core.Result
		sctx, st := s.tracer.Start(ctx, "gamewarden.confirm")
		gctx, cancel := context.WithTimeout(sctx, s.bookkeeping)
		claim, stop = s.gate(gctx, p, t, args, tracing.RecordingTraceparent(span))
		cancel()
		var gateErr error
		if stop != nil && stopOutcome(stop.Code) == "error" {
			gateErr = errGate
		}
		endStage(st, gateErr, stop == nil, stopCode(stop))
		if stop != nil {
			record(t, stopOutcome(stop.Code), stop.Code)
			return *stop
		}
	}
	// settle keeps or releases the reservation (when there is one) and the claimed approval.
	settle := func(res *policy.Reservation, keep bool) {
		if res == nil && claim == "" {
			return
		}
		sctx, st := s.tracer.Start(ctx, "gamewarden.settle", trace.WithAttributes(tracing.AttrKept.Bool(keep)))
		defer st.End()
		// Each store has its own time, so that one that hangs does not take it from the other.
		finish := func(store, code string, do func(context.Context) error) {
			fctx, stop := s.detached(sctx)
			defer stop()
			if err := do(fctx); err != nil {
				st.SetStatus(codes.Error, code)
				slog.Error("a call was not settled", "store", store, "tool", t.Name, "keep", keep, "err", err)
			}
		}
		if res != nil {
			finish("policy", "policy_unavailable", func(ctx context.Context) error { return s.policy.Settle(ctx, *res, keep) })
		}
		if claim != "" { // released: the player's approval is good for another try
			finish("confirmations", "confirmation_unavailable", func(ctx context.Context) error { return s.confirm.Settle(ctx, claim, keep) })
		}
	}

	// With a limit for the whole game, the call is finished from here on also when the agent leaves, and the
	// game's answer decides what counts.
	finish := t.Caps.ForGame()
	sctx, st = s.tracer.Start(ctx, "gamewarden.reserve")
	stop := func() {}
	if finish {
		sctx, stop = s.detached(sctx)
	}
	res, rd, err := s.policy.Reserve(sctx, p, t, amount)
	stop()
	endStage(st, err, rd.Allowed, rd.Code)
	if o, ok := s.obs.(GameObserver); ok && err == nil && res.Game.Day != "" {
		o.ObserveGameUse(t.Name, res.Game)
	}
	if err != nil {
		settle(nil, false)
		record(t, "error", "policy_unavailable")
		return core.Denied("policy_unavailable", "safety checks are unavailable, try again later")
	}
	if !rd.Allowed {
		settle(nil, false)
		record(t, "denied", rd.Code)
		return core.Denied(rd.Code, rd.Message)
	}
	if finish && ctx.Err() != nil { // the agent has left, and nothing was sent
		settle(&res, false)
		record(t, "error", "backend_unavailable")
		return core.Denied("backend_unavailable", "the call was cut off before it reached the game, nothing was changed")
	}

	backend := string(t.Backend)
	if backend == "" {
		backend = string(core.BackendHTTP)
	}
	sctx, st = s.tracer.Start(ctx, "gamewarden.backend", trace.WithAttributes(tracing.AttrBackend.String(backend)))
	stop = func() {}
	if finish {
		sctx, stop = context.WithTimeout(context.WithoutCancel(sctx), s.game)
	}
	result, err := s.conn.Call(sctx, p, t, args, newIdempotencyKey())
	stop()
	endStage(st, err, result.OK, result.Code)
	defer s.total(p, t, res.Day, args, result, err) // once the call has settled
	if err != nil {
		// A call that may have acted counts as if it had: otherwise an agent that hangs up could
		// repeat an approved or capped action for as long as the approval lives.
		unknown := mayHaveActed(t, err)
		res.Unknown = unknown
		settle(&res, unknown)
		if unknown {
			record(t, "error", "outcome_unknown")
			return core.Denied("outcome_unknown", "the game gave no clear answer: the call was cut off, timed out or failed on the game's side. "+
				"The game may or may not have applied it, so it counts toward the limits and uses up its approval. Check the game state before trying again.")
		}
		record(t, "error", "backend_unavailable")
		return core.Denied("backend_unavailable", "the game could not be reached or failed to answer, nothing was changed")
	}
	settle(&res, result.OK)
	if result.OK {
		record(t, "ok", "")
	} else {
		record(t, "denied", result.Code)
	}
	return result
}

// capsFor is what limits this call. It asks for the group only when it matters.
func (s *Service) capsFor(ctx context.Context, p core.Principal, t core.Tool) (core.Caps, error) {
	group := ""
	if t.Tier.IsAction() && t.HasGroupCaps() {
		sctx, st := s.tracer.Start(ctx, "gamewarden.group")
		err := errNoGroups
		if s.groups != nil {
			group, err = s.groups.Group(sctx, p.TenantID, p.PlayerID)
		}
		endStage(st, err, true, "")
		if err != nil {
			return core.Caps{}, err
		}
	}
	return t.CapsAt(group, s.now()), nil
}

var errNoGroups = errors.New("no store for the groups of players")

// endStage closes a stage span. A store or transport error is the error status, described by a
// fixed text (never the error itself, which can quote a URL with arguments in it). A denial at
// the stage is an attribute, not an error.
func endStage(st trace.Span, err error, ok bool, code string) {
	switch {
	case err != nil:
		st.SetStatus(codes.Error, "failed")
	case !ok:
		st.SetAttributes(tracing.AttrDenied.Bool(true))
		if code != "" {
			st.SetAttributes(tracing.AttrCode.String(code))
		}
	}
	st.End()
}

// errGate marks a confirmation gate that stopped on infrastructure trouble, for endStage.
var errGate = errors.New("confirmation store unavailable")

func stopCode(r *core.Result) string {
	if r == nil {
		return ""
	}
	return r.Code
}

// bookkeepingTimeout bounds the confirmation gate, and each release, settle and audit event. cmd/gateway adds the
// times of a call up in finishCalls.
const bookkeepingTimeout = 5 * time.Second

// gameTimeout bounds the call to the game when it does not end with the agent's request.
const gameTimeout = 10 * time.Second

// detached is a context for bookkeeping, which must survive the caller going away: a cancelled request
// still has to release its reservation and leave its audit event. It keeps the values of ctx but not its
// cancellation, and has its own deadline so a stuck store cannot hang the call forever. Make it right before
// the work: the call to the game may take longer than the deadline.
func (s *Service) detached(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), s.bookkeeping)
}

// mayHaveActed reports whether the game may have applied a call that ended in a connector error.
// Only an error from before sending is certain (connector.ErrNotSent). A read changes nothing,
// whatever happened to it.
func mayHaveActed(t core.Tool, err error) bool {
	return t.Tier.IsAction() && !errors.Is(err, connector.ErrNotSent)
}

func newIdempotencyKey() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

// gate runs the confirmation check. It returns the claim id when the call may proceed,
// or a Result that stops it. ask is the traceparent of this call's span ("" when tracing is
// off), kept with a new confirmation so the approval can link to it.
func (s *Service) gate(ctx context.Context, p core.Principal, t core.Tool, args map[string]any, ask string) (string, *core.Result) {
	if s.confirm == nil {
		return "", deniedPtr("confirmation_unavailable", "this action needs the player's approval, but approvals are not available. Nothing was changed.")
	}
	g, err := s.confirm.Gate(ctx, p, t.Name, argsDigest(args), ask)
	if err != nil {
		return "", deniedPtr("confirmation_unavailable", "approvals are unavailable right now, try again later. Nothing was changed.")
	}
	if !g.Status.Valid() { // a store bug must never read as an approval
		return "", deniedPtr("confirmation_unavailable", "approvals are unavailable right now, try again later. Nothing was changed.")
	}
	if g.Status != confirm.StatusCreated {
		// A later call of the same confirmation: link the stage span to the call that asked and
		// to the player's decision, so a trace backend can walk ask, decision, retried call.
		st := trace.SpanFromContext(ctx)
		tracing.AddLink(st, g.AskTrace, tracing.LinkAsk)
		tracing.AddLink(st, g.DecisionTrace, tracing.LinkDecision)
	}
	switch g.Status {
	case confirm.StatusClaimed:
		return g.ID, nil
	case confirm.StatusDenied:
		return "", deniedPtr("confirmation_denied", fmt.Sprintf("the player denied this exact %s call. Do not repeat it. Ask the player what they want instead.", t.Name))
	case confirm.StatusInUse:
		return "", deniedPtr("confirmation_in_use", "this approved call is already running. Wait for it to finish instead of repeating it.")
	}
	// Created or Pending: waiting for the player.
	r := core.Denied("confirmation_required", fmt.Sprintf(
		"%s needs the player's approval. Ask the player to approve confirmation %s in the game, then repeat this exact call. It expires at %s.",
		t.Name, g.ID, g.ExpiresAt.UTC().Format("15:04 UTC")))
	r.Data, _ = json.Marshal(map[string]any{"confirmation_id": g.ID, "expires_at": g.ExpiresAt.UTC()})
	return "", &r
}

func deniedPtr(code, msg string) *core.Result {
	r := core.Denied(code, msg)
	return &r
}

// stopOutcome maps a stopped call to an audit outcome: infrastructure trouble is an
// error, everything else is a denial.
func stopOutcome(code string) string {
	if code == "confirmation_unavailable" {
		return "error"
	}
	return "denied"
}

// argsDigest hashes validated arguments. json.Marshal sorts map keys, so key order
// and whitespace in the agent's request do not change the digest.
func argsDigest(args map[string]any) string {
	b, _ := json.Marshal(args)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
