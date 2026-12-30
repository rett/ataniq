package clientapi

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

func TestDeskParentOpenRefusal(t *testing.T) {
	const refusal = `{"protocol":"ataniq.client/2","request_id":"desk","ok":false,"error":{"code":"forbidden","message":"the managed request is not authorized"}}`
	for _, wire := range []string{
		refusal,
		strings.Replace(refusal, `"desk"`, `"other"`, 1),
		strings.Replace(refusal, ProtocolV2, Protocol, 1),
		strings.Replace(refusal, `"ok":false`, `"ok":true,"ok":false`, 1),
		strings.Replace(refusal, `"forbidden"`, `"busy"`, 1),
		strings.Replace(refusal, `"message"`, `"extra":1,"message"`, 1),
		strings.Replace(refusal, `"the managed request is not authorized"`, `{}`, 1),
	} {
		c, peer := net.Pipe()
		go func() {
			defer peer.Close()
			if _, err := bufio.NewReader(peer).ReadBytes('\n'); err == nil {
				fmt.Fprintln(peer, wire)
			}
		}()
		d, err := OpenDesk(c)
		if d != nil {
			d.Close()
			t.Fatalf("admitted parent: %s", wire)
		}
		var refused *Error
		retryable := errors.As(err, &refused) && refused.Code == CodeForbidden
		if err == nil || retryable != (wire == refusal) {
			t.Fatalf("open error = %v for %s", err, wire)
		}
	}
}

// The parent socket can receive liveness frames both between calls and in
// the middle of one. A read of a stale deadline must not lose the stream.
func TestDeskClientLiveness(t *testing.T) {
	client, daemon := net.Pipe()
	defer daemon.Close()
	daemon.SetDeadline(time.Now().Add(3 * time.Second))
	first := make(chan struct{})
	done := make(chan error, 1)
	go func() {
		br := bufio.NewReader(daemon)
		line, err := br.ReadString('\n')
		if err != nil || !strings.Contains(line, `"kind":"control"`) {
			done <- fmt.Errorf("parent open %q: %w", line, err)
			return
		}
		fmt.Fprintf(daemon, `{"protocol":"%s","request_id":"desk","ok":true,"result":{"kind":"control","conn":"1234abcd"}}`+"\n", ProtocolV2)
		for seq := 1; seq <= 2; seq++ {
			if seq == 2 {
				line, err := br.ReadString('\n')
				if err != nil || !strings.Contains(line, `"op":"hello"`) {
					done <- fmt.Errorf("hello %q: %w", line, err)
					return
				}
			}
			ping := fmt.Sprintf(`{"protocol":"%s","frame":"liveness","seq":%d}`+"\n", ProtocolV2, seq)
			fmt.Fprint(daemon, ping)
			if echo, err := br.ReadString('\n'); err != nil || echo != ping {
				done <- fmt.Errorf("echo %q: %w", echo, err)
				return
			}
			if seq == 1 {
				close(first)
			}
		}
		_, err = fmt.Fprintf(daemon, `{"protocol":"%s","request_id":"c-1","ok":true,"result":{"protocols":["ataniq.client/2"],"limits":{},"capabilities":{}}}`+"\n", ProtocolV2)
		done <- err
	}()
	c, err := OpenDesk(client)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	// The first echo is delivered asynchronously and may race hello.
	// Synchronize on the peer receiving it before the caller writes.
	select {
	case <-first:
	case err := <-done:
		t.Fatal(err)
	case <-ctx.Done():
		t.Fatal("idle echo timed out")
	}
	if _, err := c.Hello(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	daemon.Close()
	select {
	case <-c.Done():
	case <-ctx.Done():
		t.Fatal("missed disconnect")
	}
}

func TestDeskUnknownOutcomeNamesLocalCommand(t *testing.T) {
	const id = "0157af30dcb84e69b32322f144921c2e"
	const prefix = `{"protocol":"ataniq.client/2","request_id":"c-1",`
	const result = `"result":{"command_id":"` + id + `","admission":"a","receipt":{"result":"done"}}`
	const refusal = `"error":{"code":"command-conflict","message":"refused"}`
	const busy = `"ok":false,"error":{"code":"busy","message":"busy"}}`
	for _, tc := range []struct{ name, response string }{
		{"well-formed request refusal", prefix + `"ok":false,` + refusal + `}`},
		{"busy with command request id", prefix + busy},
		{"unauthorized with command request id", prefix + `"ok":false,"error":{"code":"unauthorized","message":"refused"}}`},
		{"too-large with command request id", prefix + `"ok":false,"error":{"code":"too-large","message":"refused"}}`},
		{"duplicate", prefix + `"ok":true,"ok":true,` + result + `}`},
		{"contradictory refusal", prefix + `"ok":false,` + result + `,` + refusal + `}`},
		{"receipt withheld after admission", prefix + `"ok":false,"error":{"code":"forbidden","message":"the managed request is not authorized"}}`},
		{"handler failed after dispatch", prefix + `"ok":false,"error":{"code":"internal","message":"the request could not be served"}}`},
		{"missing ok", prefix + refusal + `}`},
		{"null ok", prefix + `"ok":null,` + refusal + `}`},
		{"null error on success", prefix + `"ok":true,"error":null,` + result + `}`},
		{"incomplete error", prefix + `"ok":false,"error":{"code":"command-conflict"}}`},
		{"missing id", `{"protocol":"ataniq.client/2",` + busy},
		{"null id", `{"protocol":"ataniq.client/2","request_id":null,` + busy},
		{"aliased result", prefix + `"RESULT":{},"ok":false,` + refusal + `}`},
		{"aliased ok", prefix + `"ok":true,"o\u212a":false,` + result + `}`},
		{"aliased message", prefix + `"ok":false,"error":{"code":"command-conflict","message":"refused","me\u017f\u017fage":null}}`},
		{"extra error member", prefix + `"ok":false,"error":{"code":"command-conflict","message":"refused","result":{}}}`},
		{"extra envelope member", prefix + `"other":true,"ok":false,` + refusal + `}`},
		{"unexpected protocols", prefix + `"ok":false,"error":{"code":"command-conflict","message":"refused","supported_protocols":["p"]}}`},
		{"missing protocols", prefix + `"ok":false,"error":{"code":"unsupported-protocol","message":"m"}}`},
		{"null protocol entry", prefix + `"ok":false,"error":{"code":"unsupported-protocol","message":"m","supported_protocols":[null]}}`},
		{"requested protocol listed", `{"protocol":"ataniq.client/1","request_id":"c-1","ok":false,"error":{"code":"unsupported-protocol","message":"m","supported_protocols":["ataniq.client/1","ataniq.client/2"]}}`},
		{"responding protocol absent", `{"protocol":"ataniq.client/1","request_id":"c-1","ok":false,"error":{"code":"unsupported-protocol","message":"m","supported_protocols":["ataniq.client/3"]}}`},
		{"invalid liveness", `{"protocol":"ataniq.client/2","frame":"liveness","seq":2}`},
		{"oversize", strings.Repeat("x", MaxResponseBytes+1)},
		{"envelope", `{"protocol":"ataniq.client/2","request_id":"wrong","ok":true,"result":{}}`},
		{"receipt", `{"protocol":"ataniq.client/2","request_id":"c-1","ok":true,"result":{"command_id":"wrong","admission":"a","receipt":{"result":"done"}}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client, daemon := net.Pipe()
			defer daemon.Close()
			go func() {
				br := bufio.NewReader(daemon)
				if _, err := br.ReadString('\n'); err != nil {
					return
				}
				fmt.Fprintln(daemon, `{"protocol":"ataniq.client/2","request_id":"desk","ok":true,"result":{"kind":"control","conn":"1234abcd"}}`)
				if _, err := br.ReadString('\n'); err == nil {
					fmt.Fprintln(daemon, tc.response)
				}
			}()
			desk, err := OpenDesk(client)
			if err != nil {
				t.Fatal(err)
			}
			defer desk.Close()
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			var raw json.RawMessage
			err = desk.Call(ctx, "row", OpBrakeStop, LeadCommand{CommandID: id}, &raw)
			if tc.name == "well-formed request refusal" {
				var refused *Error
				if !errors.As(err, &refused) || refused.Code != "command-conflict" {
					t.Fatalf("expected a definite command refusal, got %v", err)
				}
				return
			}
			if err == nil {
				_, err = DecodeDeskReceipt(raw, id)
			}
			if !errors.Is(err, ErrBadResponse) || !strings.Contains(err.Error(), "Outcome unknown for command "+id) || strings.Contains(err.Error(), "wrong") {
				t.Fatalf("diagnostic for a submitted command: %v", err)
			}
		})
	}
}

func TestDeskReplyRefusalShape(t *testing.T) {
	for _, raw := range []string{
		`{"protocol":"ataniq.client/2","request_id":"","ok":false,"error":{"code":"busy","message":"busy"}}`,
		`{"protocol":"ataniq.client/2","request_id":"","ok":false,"error":{"code":"unauthorized","message":"refused"}}`,
		`{"protocol":"ataniq.client/2","request_id":"","ok":false,"error":{"code":"too-large","message":"refused"}}`,
		`{"protocol":"ataniq.client/1","request_id":"c-1","ok":false,"error":{"message":"m","supported_protocols":["ataniq.client/1"],"code":"unsupported-protocol"}}`,
	} {
		if !validDeskReply([]byte(raw)) {
			t.Fatalf("refused valid envelope %s", raw)
		}
	}
}

func TestDeskDirectoryRequiresExplicitLaunch(t *testing.T) {
	const row = `{"authority":"home","project_id":"tools","lead_role":"tools/lead","generation":1,"binding_id":"binding","target":"lead2/4:home5:tools10:tools/lead1:17:binding","launch":null}`
	if _, ok := deskDirectoryRow([]byte(row)); !ok {
		t.Fatal("refused the unlaunched row")
	}
	for _, bad := range []string{strings.Replace(row, `,"launch":null`, "", 1), strings.Replace(row, `"launch"`, `"LAUNCH"`, 1), strings.Replace(row, `"launch":null`, `"launch":{},"launch":null`, 1)} {
		if _, ok := deskDirectoryRow([]byte(bad)); ok {
			t.Fatalf("accepted %s", bad)
		}
	}
}

func TestDeskDirectoryRowRemoved(t *testing.T) {
	const row = `{"authority":"home","project_id":"tools","lead_role":"tools/lead","generation":1,"binding_id":"binding","target":"lead2/4:home5:tools10:tools/lead1:17:binding","launch":null}`
	with := func(members string) []byte {
		return []byte(strings.TrimSuffix(row, "}") + members + "}")
	}
	for members, want := range map[string]bool{
		"":                   false,
		`,"removed":false`:   false,
		`,"removed":true`:    true,
		`,"removed" : true `: true,
		// A client ignores a member it does not know, as one older than
		// "removed" ignores that.
		`,"unknown_member":true`: false,
	} {
		if got, ok := deskDirectoryRow(with(members)); !ok || got.Removed != want {
			t.Errorf("%q: accepted %v with removed %v, want %v", members, ok, got.Removed, want)
		}
	}
	for _, members := range []string{
		`,"removed":null`, `,"removed":1`, `,"removed":"true"`, `,"REMOVED":true`,
		`,"removed":true,"removed":true`, `,"removed":true,"removed":false`, `,"removed":false,"Removed":true`,
	} {
		if _, ok := deskDirectoryRow(with(members)); ok {
			t.Errorf("accepted %s", members)
		}
	}
}
