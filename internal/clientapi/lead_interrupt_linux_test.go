package clientapi

import (
	"context"
	"encoding/json"
	"net"
	"testing"
)

// refusingManaged answers every operation with fail, after it took the
// operation out of the principal's capabilities: the window that offered it
// ended while the handler ran.
type refusingManaged struct {
	*managedStub
	p    Principal
	fail *ErrorBody
}

func (m refusingManaged) HandleManaged(ctx context.Context, target, op string, params json.RawMessage) (any, *ErrorBody) {
	m.managedStub.HandleManaged(ctx, target, op, params)
	delete(m.policies, m.p)
	return nil, m.fail
}

// A refusal before admission is told as it is although the capabilities no
// longer list the operation on the recheck; the same answer under another
// code is the recheck's "forbidden".
func TestLeadInterruptRefusalSurvivesTheWindow(t *testing.T) {
	const request = `{"protocol":"ataniq.client/2","request_id":"r","op":"lead.interrupt","target":"a","params":{"v":1}}`
	for _, tc := range []struct {
		name string
		fail *ErrorBody
		want ErrorCode
	}{
		{"the interrupt's refusal", InterruptRefusal(SendRefusedWindow), CodeInterruptRefused},
		{"another reason", InterruptRefusal(SendRefusedWaiver), CodeInterruptRefused},
		{"the send's refusal", SendRefusal(SendRefusedWindow), CodeForbidden},
		{"a word off the list", &ErrorBody{Code: CodeInterruptRefused, Message: "later-word"}, CodeForbidden},
		{"another code", &ErrorBody{Code: CodeBusy, Message: "m"}, CodeForbidden},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := Principal{Issuer: "home", ClientID: "one"}
			m := &managedStub{policies: map[Principal]TargetCapabilities{p: {"a": {OpLeadInterrupt}}}}
			peer, other := net.Pipe()
			defer peer.Close()
			defer other.Close()
			s := NewManagedServer(refusingManaged{m, p, tc.fail}, ManagedOptions{ResolvePrincipal: func(context.Context, net.Conn) (Principal, error) {
				return p, nil
			}}).s
			r := askManaged(t, s, peer, request, ProtocolV2)
			wantError(t, r, tc.want)
			if m.calls != 1 || m.lastOp != OpLeadInterrupt {
				t.Fatalf("handler = %+v", m)
			}
			if tc.want == CodeInterruptRefused && r.Error.Message != tc.fail.Message {
				t.Fatalf("the refusal is %+v, want %+v", r.Error, tc.fail)
			}
		})
	}
}

// receiptlessRefuser is a managed handler that is a [ReceiptReader] with no
// receipt and a [SendRefuser] that counts its calls.
type receiptlessRefuser struct {
	*managedStub
	refusals *int
}

func (receiptlessRefuser) RecoverReceipt(context.Context, string, string, json.RawMessage) *Admitted {
	return nil
}

func (m receiptlessRefuser) RefuseSend(context.Context, string, json.RawMessage) *ErrorBody {
	*m.refusals++
	return SendRefusal(SendRefusedWindow)
}

// An interrupt whose capability is gone is "forbidden", as a stop is: the
// handler that can refuse a send is not asked, whatever it would answer.
func TestLeadInterruptWithoutCapabilityIsForbidden(t *testing.T) {
	p := Principal{Issuer: "home", ClientID: "one"}
	for _, tc := range []struct {
		op       string
		want     ErrorCode
		refusals int
	}{
		{OpLeadInterrupt, CodeForbidden, 0},
		{OpLeadStop, CodeForbidden, 0},
		// The same server does ask for a send, so the stub is reachable.
		{OpLeadSend, CodeSendRefused, 1},
	} {
		t.Run(tc.op, func(t *testing.T) {
			m := &managedStub{policies: map[Principal]TargetCapabilities{p: {"a": {"conversation.read"}}}}
			refusals := 0
			peer, other := net.Pipe()
			defer peer.Close()
			defer other.Close()
			s := NewManagedServer(receiptlessRefuser{m, &refusals}, ManagedOptions{ResolvePrincipal: func(context.Context, net.Conn) (Principal, error) {
				return p, nil
			}}).s
			request := `{"protocol":"ataniq.client/2","request_id":"r","op":"` + tc.op + `","target":"a","params":{"v":1}}`
			wantError(t, askManaged(t, s, peer, request, ProtocolV2), tc.want)
			if m.calls != 0 || refusals != tc.refusals {
				t.Fatalf("handler calls %d, RefuseSend calls %d", m.calls, refusals)
			}
		})
	}
}
