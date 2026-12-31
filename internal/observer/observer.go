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
	source         observationSource
	hasBaseline    bool
	lastWatermark  string
	snapshot       ObservedSnapshot
	dispatchActive bool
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
		if in.source == observationSourceSyncNow && publishable {
			out.Publish = true
			out.SilentPush = true
		}
		return out
	}
	if !hasWatermark || watermark == in.lastWatermark {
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

// Observer polls every active bound session, mirrors running/idle state and
// publishes completed external replies exactly once.
type Observer struct {
	hub      Hub
	dispatch DispatchGate
	interval time.Duration
	logger   *log.Logger
	resolver *providerResolver

	mu        sync.Mutex
	baselines map[bindingKey]string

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
		resolver: newProviderResolver(opts.Paths), baselines: make(map[bindingKey]string),
		done: make(chan struct{}),
	}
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
	// backfill a new binding.
	o.mu.Lock()
	for key := range o.baselines {
		if _, ok := seen[key]; !ok {
			delete(o.baselines, key)
		}
	}
	o.mu.Unlock()
}

// observeBinding applies the unified observation decision to one binding. It
// performs the state mirror, the second dispatch-ownership check, publication
// and baseline advancement in the same order for both polling and manual sync.
func (o *Observer) observeBinding(ctx context.Context, binding core.ObservedSessionBinding, key bindingKey, source observationSource) (bool, error) {
	dispatchActive := o.dispatch != nil && o.dispatch.HasActiveDispatch(binding.MissionID, binding.Slot)
	var snapshot ObservedSnapshot
	if !dispatchActive {
		snapshot = o.resolver.snapshot(ctx, binding.ProviderKind, binding.NativeRef)
	}
	o.mu.Lock()
	lastWatermark, hasBaseline := o.baselines[key]
	o.mu.Unlock()
	decision := decideObservation(observationInput{
		source: source, hasBaseline: hasBaseline, lastWatermark: lastWatermark,
		snapshot: snapshot, dispatchActive: dispatchActive,
	})
	if decision.Skip {
		return false, nil
	}
	if err := o.hub.SyncObservedSessionState(
		ctx, binding.MissionID, binding.SessionID, binding.Slot, decision.DesiredState,
	); err != nil {
		return false, err
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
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
		var err error
		published, err = o.hub.PublishObservedTurnReport(ctx, core.ObservedTurnReportInput{
			MissionID: binding.MissionID, SessionID: binding.SessionID, Slot: binding.Slot,
			NativeRef: binding.NativeRef, Watermark: snapshot.Watermark,
			Summary: snapshot.FinalReply, SilentPush: decision.SilentPush,
		})
		if err != nil {
			return false, err
		}
	}
	if decision.Publish && !published {
		if hasBaseline {
			// Publication was skipped even though the snapshot was publishable,
			// for example because the write transaction observed a local
			// ActiveTurnID or the mount changed before the write. Keep the old
			// baseline so a later poll or sync retries the reply instead of
			// permanently consuming an unpublished watermark. A durable-dedupe
			// result with a lagging local baseline will be re-read on later
			// passes; that extra read is preferable to dropping the reply.
			return false, nil
		}
		// Without an existing baseline, a durable-dedupe result is the expected
		// path for a publishable first-sight sync. If ownership flipped active
		// in the meantime, leave the baseline unset too; otherwise fall through
		// to establish the baseline below so historical replies are never
		// replayed forever.
		if o.dispatch != nil && o.dispatch.HasActiveDispatch(binding.MissionID, binding.Slot) {
			return false, nil
		}
	}
	if published && decision.DesiredState == "running" {
		// PublishObservedTurnReport stores the session as idle. When the provider
		// still reports a running summary with a finalized reply, restore the
		// mirrored running state immediately so the interval until the next pass
		// does not expose a transient idle state. The reply is already committed
		// and its baseline advances below, so a failed best-effort mirror must
		// not cause the reply to be retried.
		if err := o.hub.SyncObservedSessionState(
			ctx, binding.MissionID, binding.SessionID, binding.Slot, "running",
		); err != nil && o.logger != nil {
			o.logger.Printf("observer: restore running state after publish: %v", err)
		}
	}
	if decision.AdvanceBaseline {
		o.mu.Lock()
		o.baselines[key] = decision.Baseline
		o.mu.Unlock()
	}
	return published, nil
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
		snapshot := o.resolver.snapshot(ctx, binding.ProviderKind, binding.NativeRef)
		if !snapshot.Found {
			continue
		}
		key := bindingKey{
			missionID: binding.MissionID, slot: binding.Slot, nativeRef: binding.NativeRef,
		}
		o.mu.Lock()
		o.baselines[key] = snapshot.Watermark
		o.mu.Unlock()
	}
}
