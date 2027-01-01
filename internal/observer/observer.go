// Package observer runs the read-only external-session observer. All provider
// specific cache and transcript parsing lives in this leaf package; the core
// Hub stays provider-neutral. The observer only ever opens external stores
// read-only and never writes into a provider's home directory.
package observer

import (
	"context"
	"log"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"pigeon/internal/core"
	"pigeon/internal/protocol"
)

const defaultPollInterval = 1 * time.Second

// Hub is the narrow neutral control-plane surface used by the observer.
type Hub interface {
	ListObservedSessionBindings(ctx context.Context) ([]core.ObservedSessionBinding, error)
	SyncObservedSessionState(ctx context.Context, missionID, sessionID, slot, newState string) error
	PublishObservedTurnReport(ctx context.Context, in core.ObservedTurnReportInput) (bool, error)
}

// watermarkRecorder is the optional durable-watermark extension implemented by
// the real Hub. Keeping it separate preserves the narrow Hub test doubles.
type watermarkRecorder interface {
	RecordObservedWatermarkConsumed(ctx context.Context, in core.ObservedWatermarkInput) error
}

// DispatchGate is the read-only execution coordination surface implemented by
// the adapter manager. A nil gate simply disables dispatch suppression.
type DispatchGate interface {
	HasActiveDispatch(missionID, slot string) bool
}

type observationSource string

const (
	observationSourcePoll    observationSource = "poll"
	observationSourceSyncNow observationSource = "sync_now"
)

type observationInput struct {
	source          observationSource
	hasBaseline     bool
	lastWatermark   string
	baselinePending bool
	snapshot        ObservedSnapshot
	dispatchActive  bool
}

// observationDecision is the pure, I/O-free result of interpreting one
// observed snapshot for a bound seat. Both the background poll and manual
// SyncMissionNow use this decision so publication, state mirroring and
// watermark advancement cannot drift apart.
type observationDecision struct {
	Skip            bool
	DesiredState    string
	Publish         bool
	SilentPush      bool
	AdvanceBaseline bool
	Baseline        string
	// BaselinePending records that the advanced baseline is only an
	// unfinalized running watermark: the same watermark may still publish once
	// it becomes a complete reply.
	BaselinePending bool
}

func decideObservation(in observationInput) observationDecision {
	if in.dispatchActive || !in.snapshot.Found {
		return observationDecision{Skip: true}
	}
	desiredState := "idle"
	if in.snapshot.Running {
		desiredState = "running"
	}
	watermark := in.snapshot.Watermark
	hasWatermark := strings.TrimSpace(watermark) != ""
	publishable := hasWatermark && strings.TrimSpace(in.snapshot.FinalReply) != "" &&
		(!in.snapshot.Running || in.snapshot.ReplyCompleted)
	out := observationDecision{DesiredState: desiredState}
	if !in.hasBaseline {
		// First sighting establishes a baseline only: historical replies are
		// never backfilled into the group chat. A manual sync is the one
		// deliberate exception; binding a session surfaces an already
		// finalized reply immediately with a silent push. Even an empty
		// watermark marks the baseline so the first later reply is published
		// instead of being mistaken for first-sight history.
		out.AdvanceBaseline = true
		out.Baseline = watermark
		// A finalized first sighting is confirmed history: polling keeps
		// skipping it, while a manual sync still consults the durable
		// operation row for the same watermark. A first sighting that is not
		// publishable yet (a running turn without a final reply) is only a
		// pending baseline so the same watermark can publish once finalized.
		out.BaselinePending = hasWatermark && !publishable
		if in.source == observationSourceSyncNow && publishable {
			out.Publish = true
			out.SilentPush = true
		}
		return out
	}
	if !hasWatermark {
		return out
	}
	if watermark == in.lastWatermark {
		switch {
		case in.baselinePending:
			// A pending baseline was an unfinalized running turn. Once the very
			// same watermark becomes a complete reply the poll must publish it
			// once and mark the position confirmed.
			if !publishable {
				return out
			}
		case in.source == observationSourceSyncNow:
			// A manual sync must consult the durable operation row even when
			// the in-memory baseline already sits on this watermark: the first
			// poll may have established that baseline without publishing.
			if !publishable {
				return out
			}
		default:
			// A confirmed history watermark is never republished by polling.
			return out
		}
		out.Publish = true
		out.SilentPush = in.source == observationSourceSyncNow
		out.AdvanceBaseline = true
		out.Baseline = watermark
		out.BaselinePending = false
		return out
	}
	if !publishable {
		// A running-but-unfinalized turn (or a snapshot without a reply body)
		// must not consume the watermark: the baseline stays untouched so a
		// later poll or sync can still publish the reply once it is complete.
		return out
	}
	out.Publish = true
	out.SilentPush = in.source == observationSourceSyncNow
	out.AdvanceBaseline = true
	out.Baseline = watermark
	out.BaselinePending = false
	return out
}

// Options tunes the observation loop and its provider data sources.
type Options struct {
	PollInterval time.Duration
	Logger       *log.Logger
	Paths        ProviderPaths
}

type bindingKey struct {
	missionID string
	slot      string
	nativeRef string
}

// seatKey identifies one execution seat. Observation, publication and
// baseline commits are serialized per seat.
type seatKey struct {
	missionID string
	slot      string
}

// baselineState is the in-memory high-water mark for one binding. A confirmed
// baseline is finalized history that polling never republishes. A pending
// baseline is an unfinalized running watermark: the same watermark may still
// publish once it becomes a complete reply.
type baselineState struct {
	watermark string
	pending   bool
}

// Observer polls every active bound session, mirrors running/idle state and
// publishes completed external replies exactly once.
type Observer struct {
	hub      Hub
	dispatch DispatchGate
	interval time.Duration
	logger   *log.Logger
	resolver *providerResolver

	mu        sync.Mutex
	baselines map[bindingKey]baselineState

	seatMu    sync.Mutex
	seatLocks map[seatKey]*sync.Mutex

	started atomic.Bool
	done    chan struct{}
}

func New(hub Hub, dispatch DispatchGate, opts Options) *Observer {
	interval := opts.PollInterval
	if interval <= 0 {
		interval = defaultPollInterval
	}
	return &Observer{
		hub: hub, dispatch: dispatch, interval: interval, logger: opts.Logger,
		resolver:  newProviderResolver(opts.Paths),
		baselines: make(map[bindingKey]baselineState),
		seatLocks: make(map[seatKey]*sync.Mutex),
		done:      make(chan struct{}),
	}
}

// lockSeat serializes the complete read snapshot, decision, state mirror,
// publication and baseline commit for one (mission, slot). Poll, manual sync
// and the dispatch completion hook all take this lock. The lock map itself is
// guarded by seatMu, which is released before the seat mutex is acquired, so
// taking o.mu for the baseline map while holding a seat lock has a consistent
// lock order (seat lock -> o.mu).
func (o *Observer) lockSeat(missionID, slot string) func() {
	key := seatKey{missionID: missionID, slot: slot}
	o.seatMu.Lock()
	lock, ok := o.seatLocks[key]
	if !ok {
		lock = &sync.Mutex{}
		o.seatLocks[key] = lock
	}
	o.seatMu.Unlock()
	lock.Lock()
	return lock.Unlock
}

// Start launches the background polling goroutine and returns immediately.
// Cancel ctx and call Wait to stop it gracefully. Repeated calls are no-ops.
func (o *Observer) Start(ctx context.Context) {
	if o == nil {
		return
	}
	if !o.started.CompareAndSwap(false, true) {
		return
	}
	if o.hub == nil {
		close(o.done)
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		defer close(o.done)
		if o.logger != nil {
			o.logger.Printf("observer started interval=%s", o.interval)
		}
		o.poll(ctx)
		ticker := time.NewTicker(o.interval)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				o.poll(ctx)
			}
		}
	}()
}

// Wait blocks until the goroutine started by Start has exited.
func (o *Observer) Wait() {
	if o == nil || o.done == nil {
		return
	}
	<-o.done
}

// PollOnce runs one complete observation pass synchronously. It is the unit
// used by tests and by Start's initial pass.
func (o *Observer) PollOnce(ctx context.Context) {
	if o == nil || o.hub == nil {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	o.poll(ctx)
}

func (o *Observer) poll(ctx context.Context) {
	bindings, err := o.hub.ListObservedSessionBindings(ctx)
	if err != nil {
		return
	}
	seen := make(map[bindingKey]struct{}, len(bindings))
	for _, binding := range bindings {
		if ctx.Err() != nil {
			break
		}
		if binding.MissionID == "" || binding.SessionID == "" || binding.Slot == "" ||
			binding.NativeRef == "" {
			continue
		}
		key := bindingKey{
			missionID: binding.MissionID, slot: binding.Slot, nativeRef: binding.NativeRef,
		}
		seen[key] = struct{}{}
		// While Pigeon itself owns this seat, the execution manager's reports
		// are the single source of truth. observeBinding skips state mirroring,
		// publication and baseline advancement in that case.
		if _, err := o.observeBinding(ctx, binding, key, observationSourcePoll); err != nil {
			continue
		}
	}
	if ctx.Err() != nil {
		return
	}
	// A removed or rebound mount must establish a fresh baseline when it
	// appears again; stale in-memory watermarks must never suppress or
	// backfill a new binding. Cleanup takes the same seat lock as publication
	// so it is ordered with any in-flight observation for that seat.
	o.mu.Lock()
	stale := make([]bindingKey, 0)
	for key := range o.baselines {
		if _, ok := seen[key]; !ok {
			stale = append(stale, key)
		}
	}
	o.mu.Unlock()
	for _, key := range stale {
		unlock := o.lockSeat(key.missionID, key.slot)
		o.mu.Lock()
		if _, ok := seen[key]; !ok {
			delete(o.baselines, key)
		}
		o.mu.Unlock()
		unlock()
	}
}

// RefreshBindingNow synchronously runs one ordinary poll-decision observation
// for every active binding of the given mission seat. It exists so an
// execution gate can resolve a possibly stale external running state before
// rejecting a write dispatch. It deliberately uses the poll source: the first
// sighting still establishes a baseline only, historical replies are never
// backfilled, and no silent push is emitted. observeBinding serializes per
// seat and reuses the baseline, deduplication, ownership and dispatch gates.
func (o *Observer) RefreshBindingNow(ctx context.Context, missionID, slot string) error {
	if o == nil || o.hub == nil {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	missionID = strings.TrimSpace(missionID)
	slot = strings.TrimSpace(slot)
	if missionID == "" || slot == "" {
		return nil
	}
	bindings, err := o.hub.ListObservedSessionBindings(ctx)
	if err != nil {
		return err
	}
	var firstErr error
	for _, binding := range bindings {
		if binding.MissionID != missionID || binding.Slot != slot {
			continue
		}
		if binding.SessionID == "" || binding.NativeRef == "" {
			continue
		}
		key := bindingKey{
			missionID: binding.MissionID, slot: binding.Slot, nativeRef: binding.NativeRef,
		}
		if _, err := o.observeBinding(ctx, binding, key, observationSourcePoll); err != nil {
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// observeBinding applies the unified observation decision to one binding. It
// serializes the read snapshot, decision, state mirror (or the final-state
// publication), the second dispatch-ownership check and baseline advancement
// for both polling and manual sync.
func (o *Observer) observeBinding(ctx context.Context, binding core.ObservedSessionBinding, key bindingKey, source observationSource) (bool, error) {
	// Serialize the whole read snapshot -> decision -> state mirror ->
	// publication -> baseline commit per (mission, slot). Without this, an
	// older poll snapshot could publish after, and overwrite the baseline of, a
	// newer manual sync, and a completion hook could confirm a superseded
	// position.
	unlock := o.lockSeat(binding.MissionID, binding.Slot)
	defer unlock()

	dispatchActive := o.dispatch != nil && o.dispatch.HasActiveDispatch(binding.MissionID, binding.Slot)
	var snapshot ObservedSnapshot
	if !dispatchActive {
		snapshot = o.resolver.snapshot(ctx, binding.ProviderKind, binding.NativeRef)
	}
	o.mu.Lock()
	baseline, hasBaseline := o.baselines[key]
	o.mu.Unlock()
	decision := decideObservation(observationInput{
		source: source, hasBaseline: hasBaseline, lastWatermark: baseline.watermark,
		baselinePending: baseline.pending, snapshot: snapshot, dispatchActive: dispatchActive,
	})
	if decision.Skip {
		return false, nil
	}
	if !decision.Publish {
		// Mirror the provider running/idle state. A publishing pass commits
		// the final state in PublishObservedTurnReport's transaction instead:
		// the session never exposes an intermediate state and the binding
		// revision used for the conditional publish stays valid.
		if err := o.hub.SyncObservedSessionState(
			ctx, binding.MissionID, binding.SessionID, binding.Slot, decision.DesiredState,
		); err != nil {
			return false, err
		}
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
	}
	if decision.Publish || decision.AdvanceBaseline {
		// Re-check ownership after reading the provider and mirroring state: a
		// local dispatch that starts in this window keeps the seat owned by the
		// execution manager, so the observer must neither publish nor consume
		// the watermark.
		if o.dispatch != nil && o.dispatch.HasActiveDispatch(binding.MissionID, binding.Slot) {
			return false, nil
		}
	}
	published := false
	if decision.Publish {
		// Re-list under the seat lock: the caller's binding list may predate
		// another pass for this seat that committed while this goroutine was
		// waiting for the lock. The publish pins the refreshed revision.
		fresh, found, err := o.refreshBinding(ctx, key)
		if err != nil {
			return false, err
		}
		if !found {
			return false, nil
		}
		binding = fresh
		published, err = o.hub.PublishObservedTurnReport(ctx, core.ObservedTurnReportInput{
			MissionID: binding.MissionID, SessionID: binding.SessionID, Slot: binding.Slot,
			NativeRef: binding.NativeRef, Watermark: snapshot.Watermark,
			Summary: snapshot.FinalReply, SilentPush: decision.SilentPush,
			FinalState: decision.DesiredState, ExpectedSessionRev: binding.SessionRev,
		})
		if err != nil {
			return false, err
		}
	}
	if decision.Publish && !published {
		// Publication was skipped even though the snapshot was publishable:
		// the write transaction observed a local ActiveTurnID, a newer binding
		// revision, a changed mount, or a durable operation row. Keep the
		// baseline untouched so a later poll or sync retries instead of
		// permanently consuming an unpublished watermark. A durable-dedupe
		// result is re-read on later passes; that extra read is preferable to
		// dropping a reply.
		return false, nil
	}
	if decision.AdvanceBaseline {
		o.mu.Lock()
		o.baselines[key] = baselineState{watermark: decision.Baseline, pending: decision.BaselinePending}
		o.mu.Unlock()
	}
	return published, nil
}

// refreshBinding re-reads the current binding for key under the seat lock.
// The caller's earlier list may be stale after waiting for the seat.
func (o *Observer) refreshBinding(ctx context.Context, key bindingKey) (core.ObservedSessionBinding, bool, error) {
	bindings, err := o.hub.ListObservedSessionBindings(ctx)
	if err != nil {
		return core.ObservedSessionBinding{}, false, err
	}
	for _, binding := range bindings {
		if binding.MissionID == key.missionID && binding.Slot == key.slot &&
			binding.NativeRef == key.nativeRef {
			return binding, true, nil
		}
	}
	return core.ObservedSessionBinding{}, false, nil
}

// SyncMissionNow immediately publishes the latest completed local reply of
// every active bound session for one mission (or one slot) with a silent push.
// It bypasses the first-poll baseline rule because binding a session should
// surface its latest reply right away; cross-restart operation idempotency
// still prevents the same turn watermark from entering the chat twice.
func (o *Observer) SyncMissionNow(ctx context.Context, missionID string, onlySlot string) (int, error) {
	if o == nil || o.hub == nil {
		return 0, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	missionID = strings.TrimSpace(missionID)
	onlySlot = strings.TrimSpace(onlySlot)
	if !protocol.IsSafeRef(missionID, 128) {
		return 0, protocol.E(protocol.CodeInvalidArgument, "mission_id is invalid")
	}
	if onlySlot != "" && !protocol.ValidSlot(onlySlot) {
		return 0, protocol.E(protocol.CodeInvalidArgument, "slot is invalid")
	}
	bindings, err := o.hub.ListObservedSessionBindings(ctx)
	if err != nil {
		return 0, err
	}
	synced := 0
	var firstErr error
	for _, binding := range bindings {
		if ctx.Err() != nil {
			return synced, ctx.Err()
		}
		if binding.MissionID != missionID {
			continue
		}
		if onlySlot != "" && binding.Slot != onlySlot {
			continue
		}
		if binding.SessionID == "" || binding.Slot == "" || binding.NativeRef == "" {
			continue
		}
		key := bindingKey{
			missionID: binding.MissionID, slot: binding.Slot, nativeRef: binding.NativeRef,
		}
		published, err := o.observeBinding(ctx, binding, key, observationSourceSyncNow)
		if err != nil {
			if ctx.Err() != nil {
				return synced, ctx.Err()
			}
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if published {
			synced++
		}
	}
	return synced, firstErr
}

// OnDispatchFinished is installed as the execution manager's completion hook.
// committed reports whether the terminal report was actually committed into
// the chat; only a committed completion may advance the baseline. It runs
// while the manager still reports HasActiveDispatch=true, so it can advance
// the baseline watermark for exactly the finished seat before polls resume
// publication. Uncommitted completions (failed, cancelled, never started)
// return without listing bindings or touching baselines, so a later poll can
// still publish the native reply exactly once.
func (o *Observer) OnDispatchFinished(missionID, slot, nativeRef string, committed bool) {
	if o == nil || o.hub == nil || !committed {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	bindings, err := o.hub.ListObservedSessionBindings(ctx)
	if err != nil {
		return
	}
	for _, binding := range bindings {
		if binding.MissionID != missionID || binding.Slot != slot {
			continue
		}
		if nativeRef != "" && binding.NativeRef != nativeRef {
			continue
		}
		// Advance the baseline under the same seat lock as polling so a poll
		// that is mid-publish cannot overwrite this newer confirmed position.
		unlock := o.lockSeat(binding.MissionID, binding.Slot)
		snapshot := o.resolver.snapshot(ctx, binding.ProviderKind, binding.NativeRef)
		if !snapshot.Found {
			unlock()
			continue
		}
		key := bindingKey{
			missionID: binding.MissionID, slot: binding.Slot, nativeRef: binding.NativeRef,
		}
		if strings.TrimSpace(snapshot.Watermark) != "" {
			if recorder, ok := o.hub.(watermarkRecorder); ok {
				if err := recorder.RecordObservedWatermarkConsumed(ctx, core.ObservedWatermarkInput{
					MissionID: binding.MissionID, SessionID: binding.SessionID,
					Slot: binding.Slot, NativeRef: binding.NativeRef, Watermark: snapshot.Watermark,
				}); err != nil && o.logger != nil {
					o.logger.Printf("observer: persist consumed watermark: %v", err)
				}
			}
		}
		o.mu.Lock()
		o.baselines[key] = baselineState{watermark: snapshot.Watermark}
		o.mu.Unlock()
		unlock()
	}
}
