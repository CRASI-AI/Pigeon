package api

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"

	"pigeon/internal/protocol"
)

type wsFrame struct {
	Type      string               `json:"type"`
	V         string               `json:"v,omitempty"`
	StreamID  string               `json:"stream_id,omitempty"`
	After     int64                `json:"after,omitempty"`
	HighWater int64                `json:"high_water"`
	Events    []protocol.EventView `json:"events,omitempty"`
	At        string               `json:"at,omitempty"`
	Code      string               `json:"code,omitempty"`
	Message   string               `json:"message,omitempty"`
}

func writeWSFrame(ctx context.Context, conn *websocket.Conn, frame wsFrame) error {
	b, err := json.Marshal(frame)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, b)
}

func (s *Server) handleWS(w http.ResponseWriter, r *http.Request, device protocol.DeviceView) {
	after, err := parseAfter(r)
	if err != nil {
		writeProtocolError(w, err)
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	wc := &wsConn{conn: conn, deviceID: device.ID}
	s.addConn(wc)
	defer s.removeConn(wc)
	defer wc.closeNow()

	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	// A reader goroutine is required so client close frames are consumed and
	// revocation/connection loss promptly cancels the writer loop.
	go func() {
		for {
			if _, _, rerr := conn.Read(ctx); rerr != nil {
				cancel()
				return
			}
		}
	}()

	high, herr := s.hub.HighWater(ctx)
	if herr != nil {
		return
	}
	streamID := ""
	// The hello frame carries the resumable cursor and high water. We register
	// the wake channel before replaying so no concurrent append is missed.
	ch := s.wakeChan()
	batch, berr := s.hub.EventsAfter(ctx, after, 1)
	if berr != nil {
		return
	}
	streamID = batch.StreamID
	if err := writeWSFrame(ctx, conn, wsFrame{
		Type: "hello", V: protocol.Version, StreamID: streamID, After: after, HighWater: high,
	}); err != nil {
		return
	}

	last := after
	heartbeat := time.NewTicker(s.heartbeat)
	defer heartbeat.Stop()
	revokeSweep := time.NewTicker(defaultRevokeSweep)
	defer revokeSweep.Stop()

	// Replay everything after the cursor before entering the live wait.
	for {
		b, e := s.hub.EventsAfter(ctx, last, 200)
		if e != nil {
			return
		}
		if high < b.HighWater {
			high = b.HighWater
		}
		if len(b.Events) > 0 {
			nextAfter := b.Events[len(b.Events)-1].Seq
			if err := writeWSFrame(ctx, conn, wsFrame{
				Type: "events", V: protocol.Version, StreamID: b.StreamID,
				After: last, HighWater: b.HighWater, Events: b.Events,
			}); err != nil {
				return
			}
			last = nextAfter
		}
		if !b.HasMore {
			break
		}
	}

	for {
		ch = s.wakeChan()
		for {
			b, e := s.hub.EventsAfter(ctx, last, 200)
			if e != nil {
				return
			}
			if b.HighWater > high {
				high = b.HighWater
			}
			if len(b.Events) > 0 {
				nextAfter := b.Events[len(b.Events)-1].Seq
				if err := writeWSFrame(ctx, conn, wsFrame{
					Type: "events", V: protocol.Version, StreamID: b.StreamID,
					After: last, HighWater: b.HighWater, Events: b.Events,
				}); err != nil {
					return
				}
				last = nextAfter
			}
			if !b.HasMore {
				break
			}
		}
		if active, e := s.hub.DeviceActive(ctx, device.ID); e != nil || !active {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-ch:
			continue
		case <-heartbeat.C:
			if hw, e := s.hub.HighWater(ctx); e == nil {
				high = hw
			}
			if err := writeWSFrame(ctx, conn, wsFrame{
				Type: "heartbeat", V: protocol.Version, StreamID: streamID,
				HighWater: high, At: time.Now().UTC().Format(time.RFC3339),
			}); err != nil {
				return
			}
		case <-revokeSweep.C:
			// Revocation can be issued by a separate local admin process (it
			// has no in-process hook), so re-check the durable revocation bit.
			active, e := s.hub.DeviceActive(ctx, device.ID)
			if e != nil || !active {
				return
			}
		}
	}
}
