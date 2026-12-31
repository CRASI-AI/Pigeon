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
		// are the single source of truth. Skip state mirroring and publication.
		if o.dispatch != nil && o.dispatch.HasActiveDispatch(binding.MissionID, binding.Slot) {
			continue
		}
		snapshot := o.resolver.snapshot(ctx, binding.ProviderKind, binding.NativeRef)
		if !snapshot.Found {
			continue
		}
		desiredState := "idle"
		if snapshot.Running {
			desiredState = "running"
		}
		if err := o.hub.SyncObservedSessionState(
			ctx, binding.MissionID, binding.SessionID, binding.Slot, desiredState,
		); err != nil {
			continue
		}
		if ctx.Err() != nil {
			break
		}
		o.mu.Lock()
		lastWatermark, hasBaseline := o.baselines[key]
		if !hasBaseline {
			// First sighting establishes a baseline only: historical replies
			// are never backfilled into the group chat.
			o.baselines[key] = snapshot.Watermark
			o.mu.Unlock()
			continue
		}
		o.mu.Unlock()
		if snapshot.Watermark == "" || snapshot.Watermark == lastWatermark || (snapshot.Running && !snapshot.ReplyCompleted) {
			continue
		}
		if o.dispatch != nil && o.dispatch.HasActiveDispatch(binding.MissionID, binding.Slot) {
			continue
		}
		_, err := o.hub.PublishObservedTurnReport(ctx, core.ObservedTurnReportInput{
			MissionID: binding.MissionID, SessionID: binding.SessionID, Slot: binding.Slot,
			NativeRef: binding.NativeRef, Watermark: snapshot.Watermark, Summary: snapshot.FinalReply,
		})
		if err != nil {
			continue
		}
		o.mu.Lock()
		o.baselines[key] = snapshot.Watermark
		o.mu.Unlock()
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
		if o.dispatch != nil && o.dispatch.HasActiveDispatch(binding.MissionID, binding.Slot) {
			continue
		}
		snapshot := o.resolver.snapshot(ctx, binding.ProviderKind, binding.NativeRef)
		if !snapshot.Found {
			continue
		}
		desiredState := "idle"
		if snapshot.Running {
			desiredState = "running"
		}
		if err := o.hub.SyncObservedSessionState(
			ctx, binding.MissionID, binding.SessionID, binding.Slot, desiredState,
		); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		key := bindingKey{
			missionID: binding.MissionID, slot: binding.Slot, nativeRef: binding.NativeRef,
		}
		if snapshot.Running || strings.TrimSpace(snapshot.FinalReply) == "" ||
			strings.TrimSpace(snapshot.Watermark) == "" {
			if snapshot.Watermark != "" {
				o.mu.Lock()
				o.baselines[key] = snapshot.Watermark
				o.mu.Unlock()
			}
			continue
		}
		if o.dispatch != nil && o.dispatch.HasActiveDispatch(binding.MissionID, binding.Slot) {
			continue
		}
		published, err := o.hub.PublishObservedTurnReport(ctx, core.ObservedTurnReportInput{
			MissionID: binding.MissionID, SessionID: binding.SessionID, Slot: binding.Slot,
			NativeRef: binding.NativeRef, Watermark: snapshot.Watermark,
			Summary: snapshot.FinalReply, SilentPush: true,
		})
		if err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if published {
			synced++
		}
		o.mu.Lock()
		o.baselines[key] = snapshot.Watermark
		o.mu.Unlock()
	}
	return synced, firstErr
}

// OnDispatchFinished is installed as the execution manager's completion hook.
// committed reports whether the terminal report was actually committed into
// the chat; only a committed completion may advance the baseline. It runs
// while the manager still reports HasActiveDispatch=true, so it can advance
// the baseline watermark for exactly the finished seat before polls resume
// publication. Uncommitted completions return without touching baselines.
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
