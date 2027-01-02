package agentegress

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"ataniq/internal/egressproxy"
)

// AskPath is the path that takes the questions of the agent's client.
const AskPath = "/ask"

const (
	askMaxBody  = 256 << 10
	askMaxOpen  = 20
	askBodyTime = 10 * time.Second
	// askWait is a little more than the time that the user has.
	askWait = 12*time.Hour + 5*time.Minute

	// askNothing leaves the decision to the agent's client.
	askNothing = "{}"
)

var (
	refuseAskMethod = refusal{405, "method", "only POST is served"}
	refuseBodyTime  = refusal{408, "body-time", "the request body did not arrive in time"}
	refuseType      = refusal{415, "type", "the request body is not application/json"}
)

// How a question ends, as the journal names it.
const (
	endAllowed    = "allowed"
	endRefused    = "refused"
	endNoDecision = "no-decision"
	endGone       = "gone" // the client did not wait for the answer
)

// asker is the route of the questions.
type asker struct {
	ask       func(ctx context.Context, body []byte) ([]byte, error)
	signature string
	open      places
	bodyTime  time.Duration
	wait      time.Duration
}

func newAsker(c Config) *asker {
	a := &asker{ask: c.Ask, signature: c.Signature, open: make(places, askMaxOpen), bodyTime: askBodyTime, wait: askWait}
	if c.tuneAsker != nil {
		c.tuneAsker(a)
	}
	return a
}

func (a *asker) serve(ctx context.Context, c *egressproxy.PlainConn, h head) {
	if no := judgeAsk(h.r); no != nil {
		refusePlain(ctx, c, a.signature, h, *no)
		return
	}
	if !a.open.take() {
		a.log(c, h, endNoDecision)
		sendAndClose(c, a.answer(askNothing))
		return
	}
	defer a.open.free()
	body, no := a.body(c, h)
	if no != nil {
		refusePlain(ctx, c, a.signature, h, *no)
		return
	}

	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	var watch sync.WaitGroup
	watch.Go(func() {
		// The connection carries no other request, so this ends with the client.
		io.Copy(io.Discard, h.br)
		cancel(errClientGone)
	})
	defer watch.Wait()
	defer c.Close()

	answer, end := a.call(ctx, body)
	switch {
	case context.Cause(ctx) == errClientGone:
		end = endGone
	case ctx.Err() != nil: // the helper ends, and the connection is closed
		end = endNoDecision
	default:
		c.SetWriteDeadline(time.Now().Add(providerAnswerTime))
		if _, err := io.WriteString(c, a.answer(answer)); err != nil {
			end = endGone
		}
	}
	a.log(c, h, end)
}

func judgeAsk(r *http.Request) *refusal {
	_, expectOK := expects(r.Header)
	types := r.Header.Values("Content-Type")
	switch {
	case !r.ProtoAtLeast(1, 1):
		return &refuseVersion
	case r.Method != http.MethodPost:
		return &refuseAskMethod
	case !validHeader(r.Header):
		return &refuseMalformed
	case len(types) != 1 || !isJSON(types[0]):
		return &refuseType
	case r.ContentLength == 0:
		return &refuseBody
	case r.ContentLength > askMaxBody:
		return &refuseTooLarge
	case !expectOK:
		return &refuseExpect
	}
	return nil
}

func isJSON(contentType string) bool {
	kind, params, err := mime.ParseMediaType(contentType)
	charset, given := params["charset"]
	if given {
		delete(params, "charset")
	}
	return err == nil && kind == "application/json" && len(params) == 0 && (!given || strings.EqualFold(charset, "utf-8"))
}

// body reads the whole body within bodyTime. No time limit of the connection
// stands afterwards.
func (a *asker) body(c *egressproxy.PlainConn, h head) ([]byte, *refusal) {
	if wait, _ := expects(h.r.Header); wait {
		if sendContinue(c, a.signature) != nil {
			return nil, &refuseBody
		}
	}
	c.SetReadDeadline(time.Now().Add(a.bodyTime))
	body, err := io.ReadAll(io.LimitReader(h.r.Body, askMaxBody+1))
	var late net.Error
	switch {
	case errors.As(err, &late) && late.Timeout():
		return nil, &refuseBodyTime
	case len(body) > askMaxBody:
		return nil, &refuseTooLarge
	case err != nil || len(body) == 0:
		return nil, &refuseBody
	}
	c.SetReadDeadline(time.Time{})
	return body, nil
}

// call asks and answers what the client gets. An error, a panic and an answer
// that is no JSON object are no decision, and none of their text goes further.
func (a *asker) call(ctx context.Context, body []byte) (answer, end string) {
	defer func() {
		if recover() != nil {
			answer, end = askNothing, endNoDecision
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, a.wait)
	defer cancel()
	b, err := a.ask(ctx, body)
	var got struct {
		Output struct {
			Decision struct {
				Behavior string `json:"behavior"`
			} `json:"decision"`
		} `json:"hookSpecificOutput"`
	}
	if err != nil || ctx.Err() != nil || json.Unmarshal(b, &got) != nil {
		return askNothing, endNoDecision
	}
	switch got.Output.Decision.Behavior {
	case "allow":
		return string(b), endAllowed
	case "deny":
		return string(b), endRefused
	}
	return askNothing, endNoDecision
}

func (a *asker) answer(body string) string {
	return answerJSON(a.signature, http.StatusOK, "", body, false)
}

// log writes the question's line. A user needs more than a second for an
// answer, so a quicker no is the service's own, and an agent can cause it at
// will, as it can all ends without an answer.
func (a *asker) log(c *egressproxy.PlainConn, h head, end string) {
	took := time.Since(h.start)
	line := fmt.Sprintf("ask end=%s seconds=%d", end, int64(took/time.Second))
	if end == endAllowed || end == endRefused && took >= time.Second {
		c.Log(line)
	} else {
		c.LogRefusal(line)
	}
}
