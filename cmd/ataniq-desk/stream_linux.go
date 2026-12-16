package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"time"

	"ataniq/internal/clientapi"
	"ataniq/internal/leadholder/wire"
	"ataniq/internal/viewwire"
)

// A child stream has one authenticated open frame. After that point this
// function only reads it. Only the selected renderer receives terminal bytes.
func openOutput(ctx context.Context, c deskRPC, dial func() (net.Conn, error), row clientapi.DirectoryRow, views *Views, rows, cols int) (*View, func(), error) {
	if row.Launch == nil || row.LeadRole == "" || row.Target != row.DirectoryTarget.ID() {
		return nil, nil, errors.New("view needs a selected launch")
	}
	launch := *row.Launch
	params, err := viewwire.OpenParams(launch)
	if err != nil {
		return nil, nil, err
	}
	var raw json.RawMessage
	if err := c.Call(ctx, row.Target, viewwire.OpViewOpen, params, &raw); err != nil {
		return nil, nil, err
	}
	token, err := viewwire.DecodeOpenResult(raw)
	if err != nil {
		return nil, nil, err
	}
	line, err := viewwire.EncodeOpen("view", token)
	if err != nil {
		return nil, nil, err
	}
	conn, err := dial()
	if err != nil {
		return nil, nil, err
	}
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err = conn.Write(append(line, '\n')); err != nil {
		conn.Close()
		return nil, nil, err
	}
	rd := viewwire.NewReader(conn)
	if err = rd.OpenAnswer("view"); err != nil {
		conn.Close()
		return nil, nil, err
	}
	f, err := rd.Next()
	if err != nil || f.Type != wire.TypeWelcome {
		conn.Close()
		return nil, nil, errors.New("view refused")
	}
	w, err := wire.DecodeWelcome(f.Payload)
	if err != nil || w.Version != wire.ProtocolVersion || w.Role != wire.RoleViewer || w.Epoch != launch.Epoch || w.Lead != row.LeadRole {
		conn.Close()
		return nil, nil, errors.New("view identity changed")
	}
	conn.SetDeadline(time.Time{})
	v, err := views.Open(row.Target, rows, cols)
	if err != nil {
		conn.Close()
		return nil, nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer conn.Close()
		defer v.Close()
		var position uint64
		havePos := false
		for {
			frame, err := rd.Next()
			if err != nil {
				return
			}
			switch frame.Type {
			case wire.TypeSnapshot:
				// The holder's binary snapshot is not terminal text. Begin a
				// fresh live-output pane at its position on every resync.
				pos, _, err := wire.DecodeSnapshot(frame.Payload)
				if err != nil || v.Reset() != nil {
					return
				}
				position, havePos = pos, true
			case wire.TypeOutput:
				pos, data, err := wire.DecodeOutput(frame.Payload)
				if err != nil || !havePos || pos != position || v.Feed(data) != nil {
					return
				}
				position += uint64(len(data))
			case wire.TypeExit, wire.TypeWelcome, wire.TypeRole:
				// A viewer cannot take a writer role.
				if frame.Type == wire.TypeRole {
					r, err := wire.DecodeRole(frame.Payload)
					if err == nil && r.Role == wire.RoleViewer {
						continue
					}
				}
				return
			}
		}
	}()
	return v, func() { conn.Close(); v.Close(); <-done }, nil
}
