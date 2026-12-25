// The broker's parent connection. The open frame declares a stream kind.
// Opening this stream grants only the view tier.
package clientapi

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"slices"
	"sync"
	"sync/atomic"
	"time"
)

// DeskClient owns one already authenticated desk socket. It reads liveness
// frames even when the keyboard is idle or a command is awaiting a receipt.
type DeskClient struct {
	*ManagedClient
	done chan struct{}
}

// OpenDesk opens the parent stream and takes ownership of conn, including
// on failure. The caller must first verify the daemon's greeting.
func OpenDesk(conn net.Conn) (*DeskClient, error) {
	br := bufio.NewReader(conn)
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	const open = `{"protocol":"` + ProtocolV2 + `","request_id":"desk","frame":"open","kind":"control"}` + "\n"
	if _, err := conn.Write([]byte(open)); err != nil {
		conn.Close()
		return nil, err
	}
	raw, err := readResponseLine(br)
	if err != nil {
		conn.Close()
		return nil, err
	}
	fields, ok := strictObject(raw, "protocol", "request_id", "ok", "result")
	result, good := strictObject(fields["result"], "kind", "conn")
	id, _ := strictString(result["conn"])
	if !ok || !good || string(fields["ok"]) != "true" || string(fields["request_id"]) != `"desk"` ||
		string(fields["protocol"]) != `"`+ProtocolV2+`"` || string(result["kind"]) != `"control"` || !controlHex(id, 8, 8) {
		conn.Close()
		// The gate uses forbidden for a second control connection. Only a
		// complete, correlated refusal is eligible for a reconnect retry.
		fields, ok := strictObject(raw, "protocol", "request_id", "ok", "error")
		body, valid := strictObject(fields["error"], "code", "message")
		message, isString := strictString(body["message"])
		if ok && valid && isString && string(fields["protocol"]) == `"`+ProtocolV2+`"` &&
			string(fields["request_id"]) == `"desk"` && string(fields["ok"]) == "false" && string(body["code"]) == `"forbidden"` {
			return nil, &Error{Code: CodeForbidden, Message: message}
		}
		return nil, errors.New("desk parent stream refused or invalid")
	}
	conn.SetDeadline(time.Time{})
	reader, writer := net.Pipe()
	// Only replies cross this in-memory pipe. Requests and liveness echoes
	// each reach the authenticated socket in a single Write.
	transport := &deskTransport{Conn: conn, reader: reader}
	d := &DeskClient{ManagedClient: NewManagedClient(transport), done: make(chan struct{})}
	go func() {
		defer close(d.done)
		defer transport.Close()
		defer writer.Close()
		var seq uint64
		for {
			line, err := readResponseLine(br)
			if err != nil {
				if errors.Is(err, ErrResponseTooLarge) {
					transport.protocolFailed.Store(true)
				}
				return
			}
			f, frame, fail := parseFrame(line)
			if frame {
				if fail != nil || f.name != FrameLiveness || f.seq != seq+1 {
					transport.protocolFailed.Store(true)
					return
				}
				if _, valid := strictObject(line, "protocol", "frame", "seq"); !valid {
					transport.protocolFailed.Store(true)
					return
				}
				seq = f.seq
				echo := fmt.Appendf(nil, `{"protocol":"%s","frame":"liveness","seq":%d}`+"\n", ProtocolV2, seq)
				conn.SetWriteDeadline(time.Now().Add(5 * time.Second))
				if _, err := conn.Write(echo); err != nil {
					return
				}
				continue
			}
			if !validDeskReply(line) {
				transport.protocolFailed.Store(true)
				return
			}
			writer.SetWriteDeadline(time.Now().Add(5 * time.Second))
			if _, err := writer.Write(append(line, '\n')); err != nil {
				return
			}
		}
	}()
	return d, nil
}

// Check exact member sets before the typed client maps false to a refusal.
// The client checks the protocol and correlates the explicit request ID.
func validDeskReply(line []byte) bool {
	fields, success := strictObject(line, "protocol", "request_id", "ok", "result")
	if !success {
		var ok bool
		fields, ok = strictObject(line, "protocol", "request_id", "ok", "error")
		if !ok {
			return false
		}
	}
	protocol, protocolOK := strictString(fields["protocol"])
	id, idOK := strictString(fields["request_id"])
	if !protocolOK || !idOK {
		return false
	}
	if success {
		return string(fields["ok"]) == "true"
	}
	if string(fields["ok"]) != "false" {
		return false
	}
	body, ok := strictObject(fields["error"], "code", "message")
	if !ok {
		body, ok = strictObject(fields["error"], "code", "message", "supported_protocols")
		if !ok {
			return false
		}
	}
	code, _ := strictString(body["code"])
	msg, ok := strictString(body["message"])
	if !ok || !validExtensionMessage(msg) {
		return false
	}
	protocols := body["supported_protocols"]
	switch ErrorCode(code) {
	case CodeUnsupportedProtocol:
		var names []string
		return json.Unmarshal(protocols, &names) == nil && slices.Contains(names, protocol) &&
			!slices.Contains(names, ProtocolV2) && !slices.Contains(names, "")
	case CodeBusy, CodeUnauthorized, CodeTooLarge:
		return protocols == nil && id == ""
	}
	return protocols == nil && validExtensionCode(ErrorCode(code))
}

// Done closes when the peer disconnects or violates the parent stream grammar.
func (d *DeskClient) Done() <-chan struct{} { return d.done }

type deskTransport struct {
	net.Conn
	reader         net.Conn
	once           sync.Once
	protocolFailed atomic.Bool
}

func (t *deskTransport) Read(p []byte) (int, error) {
	n, err := t.reader.Read(p)
	if err != nil && t.protocolFailed.Load() {
		return n, ErrBadResponse
	}
	return n, err
}
func (t *deskTransport) SetDeadline(d time.Time) error {
	if err := t.reader.SetReadDeadline(d); err != nil {
		return err
	}
	return t.Conn.SetWriteDeadline(d)
}
func (t *deskTransport) Close() error {
	t.once.Do(func() { t.reader.Close(); t.Conn.Close() })
	return nil
}

// errSubmitPointer refuses params from which Call cannot read a command ID.
var errSubmitPointer = fmt.Errorf("%w: a submitted lead command must be a LeadCommand or LeadSend value", ErrBadParams)

// Call retains the local reconciliation ID on an ambiguous response to a
// submitted lead command. The broker propagates this error after terminal
// restoration, when the pending-command display is already gone. A send that
// [SendText] refuses, for its text or its command ID, is never sent, and the
// error is that of [SendText].
//
// The ID is read from a [LeadCommand] or a [LeadSend] value. A pointer to
// either, for one of the five submitting operations, and any params of
// [OpLeadSend] other than a [LeadSend] value are refused with [ErrBadParams]
// before anything is sent, so the text is always checked and the ID kept.
func (d *DeskClient) Call(ctx context.Context, target, op string, params, result any) error {
	var id string
	var submits bool
	commands := op == OpLeadStart || op == OpLeadStop || op == OpBrakeStop || op == OpLeadInterrupt
	switch cmd := params.(type) {
	case LeadCommand:
		id, submits = cmd.CommandID, commands
	case LeadSend:
		if _, err := SendText(cmd); err != nil {
			return err
		}
		id, submits = cmd.CommandID, op == OpLeadSend
	case *LeadCommand, *LeadSend:
		if commands || op == OpLeadSend {
			return errSubmitPointer
		}
	}
	if _, ok := params.(LeadSend); op == OpLeadSend && !ok {
		return errSubmitPointer
	}
	err := d.ManagedClient.Call(ctx, target, op, params, result)
	if submits {
		// The server can withhold an admitted receipt on a principal recheck
		// or fail while producing the reply after dispatch. Only a send and
		// an interrupt have a refusal that says it was never admitted:
		// CodeSendRefused and CodeInterruptRefused, which the caller gets as
		// they are (see SendRefusalReason and InterruptRefusalReason). On
		// any other operation, and for the other one's code, they read as an
		// unknown outcome.
		var reply *Error
		if errors.As(err, &reply) && (reply.Code == CodeForbidden || reply.Code == CodeInternal ||
			(reply.Code == CodeSendRefused && op != OpLeadSend) ||
			(reply.Code == CodeInterruptRefused && op != OpLeadInterrupt)) {
			err = fmt.Errorf("%w: %s after submission", ErrBadResponse, reply.Code)
		}
		if errors.Is(err, ErrBadResponse) {
			return unknownDeskOutcome(id, err)
		}
	}
	return err
}

// Hello reads the explicit v2 capabilities for this connection. These
// control which operations the broker offers, so ambiguous keys fail closed.
func (d *DeskClient) Hello(ctx context.Context) (ManagedHelloResult, error) {
	var raw json.RawMessage
	if err := d.c.call(ctx, "", OpHello, nil, &raw); err != nil {
		return ManagedHelloResult{}, err
	}
	fields, ok := strictObject(raw, "protocols", "limits", "capabilities")
	var result ManagedHelloResult
	if !ok || repeatsKey(fields["capabilities"]) || json.Unmarshal(raw, &result) != nil || !slices.Contains(result.Protocols, ProtocolV2) {
		return ManagedHelloResult{}, ErrBadResponse
	}
	return result, nil
}

// Directory reads the one directory named in the current capabilities.
func (d *DeskClient) Directory(ctx context.Context, caps TargetCapabilities) (DirectoryListResult, error) {
	var directory string
	for target, ops := range caps {
		if slices.Contains(ops, OpDirectoryList) {
			if directory != "" {
				return DirectoryListResult{}, ErrBadResponse
			}
			directory = target
		}
	}
	var list DirectoryListResult
	if directory == "" {
		return list, nil
	}
	var raw json.RawMessage
	if err := d.Call(ctx, directory, OpDirectoryList, nil, &raw); err != nil {
		return list, err
	}
	fields, ok := strictObject(raw, "rows")
	var rows []json.RawMessage
	if !ok || json.Unmarshal(fields["rows"], &rows) != nil {
		return list, ErrBadResponse
	}
	seen := map[string]bool{}
	for _, rawRow := range rows {
		row, ok := deskDirectoryRow(rawRow)
		if _, listed := caps[row.Target]; !ok || !listed || seen[row.Target] {
			return DirectoryListResult{}, ErrBadResponse
		}
		list.Rows = append(list.Rows, row)
		seen[row.Target] = true
	}
	return list, nil
}

// The directory allows a null launch for a never-launched lead. A missing
// launch is an incomplete row, and must never turn into a first-start request.
func deskDirectoryRow(raw json.RawMessage) (DirectoryRow, bool) {
	var row DirectoryRow
	if !envelopeMembersOnce(raw) || !exactKeys(raw, "target", "launch", "authority", "project_id", "lead_role", "generation", "binding_id", "stale", "stale_reason", "display_name", "conversation_id", "conversation_available", "coordinator_count", "dialog_waiting", "removed") ||
		json.Unmarshal(raw, &row) != nil || row.Authority == "" || row.ProjectID == "" || row.LeadRole == "" || row.Generation == 0 || row.BindingID == "" || row.Target != row.DirectoryTarget.ID() {
		return DirectoryRow{}, false
	}
	if count := rawField(raw, "coordinator_count"); count != nil && (row.Coordinators == nil || *row.Coordinators < 0) {
		return DirectoryRow{}, false
	}
	if rawField(raw, "dialog_waiting") != nil && row.DialogWaiting == nil {
		return DirectoryRow{}, false
	}
	// The decode above takes null for false. Only a missing member means false.
	switch string(rawField(raw, "removed")) {
	case "", "true", "false":
	default:
		return DirectoryRow{}, false
	}
	launch := rawField(raw, "launch")
	if len(launch) == 0 {
		return DirectoryRow{}, false
	}
	if !bytes.Equal(bytes.TrimSpace(launch), []byte("null")) {
		_, ok := strictObject(launch, "epoch", "intent")
		if !ok || row.Launch == nil || !row.Launch.Valid() {
			return DirectoryRow{}, false
		}
	}
	return row, true
}
