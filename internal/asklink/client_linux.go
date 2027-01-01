package asklink

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"ataniq/internal/agentegress/ownsocket"
	"ataniq/internal/localagent"
	"ataniq/internal/localask"
)

// connectTime bounds the search for the service.
const connectTime = time.Second

// Ask puts the question in body, the JSON of the client's permission hook, to
// the service at folder and waits for the answer until ctx ends. It always
// returns an answer that the client can have: with an error it is the one for no
// decision. The error tells why and holds nothing of the question.
func Ask(ctx context.Context, folder, agent string, body []byte) (answer []byte, err error) {
	return ask(ctx, folder, agent, body, ownsocket.PeerUID)
}

func ask(ctx context.Context, folder, agent string, body []byte, peer func(net.Conn) (uint32, error)) ([]byte, error) {
	answer, err := exchange(ctx, folder, agent, body, peer)
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		return localask.NoDecision.JSON(), fmt.Errorf("asklink: %w", err)
	}
	return answer, nil
}

func exchange(ctx context.Context, folder, agent string, body []byte, peer func(net.Conn) (uint32, error)) ([]byte, error) {
	if err := localagent.CheckName(agent); err != nil {
		return nil, err
	}
	if len(body) == 0 || len(body) > localask.MaxInput {
		return nil, fmt.Errorf("a question of %d bytes, not 1 to %d", len(body), localask.MaxInput)
	}
	connecting, cancel := context.WithTimeout(ctx, connectTime)
	defer cancel()
	c, err := ownsocket.Dial(connecting, folder, SocketName)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	if err := checkPeer(c, peer); err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	defer stop()

	c.SetWriteDeadline(time.Now().Add(transferTime))
	if _, err := c.Write(request(agent, body)); err != nil {
		return nil, err
	}
	answer, err := readPart(c, maxAnswer)
	if err != nil {
		return nil, err
	}
	c.SetReadDeadline(time.Now().Add(transferTime))
	if n, err := c.Read(make([]byte, 1)); n != 0 || err != io.EOF {
		return nil, errors.New("the answer does not end")
	}
	return answer, checkAnswer(answer)
}
