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
