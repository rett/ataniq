package phonesetup

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"

	"ataniq/internal/localjobs"
	"ataniq/internal/phonectl"
)

// firstPort is below the ports that a system gives to outgoing connections, which
// could take it while the service does not run.
const (
	firstPort = 18674
	lastPort  = firstPort + 99
)

// setup begins anew or goes on: what is there stays, and each step that is done
// already is short.
func (c *command) setup(ctx context.Context, typed string) error {
	old, err := phonectl.ReadSettings(c.places.State)
	first := errors.Is(err, phonectl.ErrNotSetUp)
	if err != nil && !first {
		return err
	}

	c.say("1. The address of the app on your phone")
	s := old
	if first {
		s.Notices = true
	}
	switch {
	case typed != "":
		s.Origin, err = phonectl.CheckOrigin(typed)
	case first:
		s.Origin, err = c.propose(ctx)
	}
	if err != nil {
		return err
	}
	if !first && s.Origin != old.Origin {
		yes, err := c.agree(ctx, fmt.Sprintf("   Until now it was %s, and a passkey belongs to its address.\n"+
			"   With %s you must pair every phone again. Change it?\n   ", old.Origin, s.Origin))
		if err != nil {
			return err
		}
		if !yes {
			return errors.New("the address stays as it was. Go on with it: ataniq phone setup")
		}
	}
	c.say("   It is %s", s.Origin)

	c.say("2. The phone service on this computer")
	if s.Port, err = c.port(ctx, old.Port); err != nil {
		return err
	}
	if s != old {
		if err := c.places.Make(); err != nil {
			return err
		}
		if err := phonectl.WriteSettings(c.places.State, s); err != nil {
			return err
		}
	}
	st, err := c.start(ctx, s)
	if err != nil {
		return err
	}
	c.say("   It runs, listens on 127.0.0.1:%d and starts when you sign in on this computer.", s.Port)

	if err := c.proxy(ctx, s); err != nil {
		return err
	}

	c.say("4. Your phone")
	another := true
	// After a change of the address the phones of the old one are still on the list.
	if n := len(st.Phones); n > 0 && s.Origin == old.Origin {
		if another, err = c.agree(ctx, fmt.Sprintf("   Phones on the list: %d. Pair one more, or one again after the address changed?\n   ", n)); err != nil {
			return err
		}
	}
	if another {
		if err := c.pair(ctx, s.Origin); err != nil {
			return err
		}
	}

	if err := c.offerNotices(ctx, s); err != nil {
		return err
	}
	if !c.lingers(ctx) {
		c.say("The phone is answered only while you are signed in on this computer. To change that, type: loginctl enable-linger")
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	c.say("Done. See how it stands with: ataniq phone")
	return nil
}

// propose finds an address for a user who named none.
func (c *command) propose(ctx context.Context) (string, error) {
	origin, err := c.tailscaleOrigin(ctx)
	var none noTailscale
	switch {
	case errors.As(err, &none) && none == "":
		c.say(`   A phone makes a passkey only for an address with HTTPS and a certificate
   that it trusts. This computer has no such address yet.
   There are two ways to one:
   - Tailscale: an address that only the devices of your Tailscale network reach.
     You need an account there. Install it from https://tailscale.com/download and
     sign in. Then type: ataniq phone setup
   - A name of your own on the internet, with a front server that has a
     certificate for it and passes it on to this computer. Then type:
     ataniq phone setup https://NAME`)
		return "", errors.New("nothing was set up, because there is no address yet")
	case none != "":
		for text := range strings.SplitSeq(string(none), "\n") {
			c.say("   %s", text)
		}
		c.say("   Then type again: ataniq phone setup\n   Or use an address of your own: ataniq phone setup https://NAME")
		return "", errors.New("nothing was set up, because there is no address yet")
	case err != nil:
		return "", err
	}
	yes, err := c.agree(ctx, fmt.Sprintf("   Tailscale gives this computer the address %s\n"+
		"   Only the devices of your Tailscale network reach it. But its name\n"+
		"   becomes public, in the log of all certificates, and cannot be taken back.\n   Use it?\n   ", origin))
	if err != nil {
		return "", err
	}
	if !yes {
		return "", errors.New("nothing was set up. To use another address: ataniq phone setup https://NAME")
	}
	return origin, nil
}

// port keeps the port that the settings have, because the proxy knows it. Only when
// the service does not run and another program has the port, it is another one.
func (c *command) port(ctx context.Context, have int) (int, error) {
	if have != 0 {
		_, err := c.link.State(ctx)
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		if !errors.Is(err, phonectl.ErrNotRunning) || c.free(have) {
			return have, nil
		}
	}
	for port := firstPort; port <= lastPort; port++ {
		if port != have && c.free(port) {
			if have != 0 {
				c.say("   Another program uses the port %d now, so the service takes %d. Tell your proxy.", have, port)
			}
			return port, nil
		}
	}
	return 0, fmt.Errorf("no port from %d to %d is free on this computer", firstPort, lastPort)
}

func (c *command) free(port int) bool {
	listen := c.listen
	if listen == nil {
		listen = net.Listen
	}
	l, err := listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err != nil {
		return false
	}
	l.Close()
	return true
}

func onTailscale(s phonectl.Settings) bool { return strings.HasSuffix(s.Origin, ".ts.net") }

// proxy says what the user must do so that the address leads to the service.
func (c *command) proxy(ctx context.Context, s phonectl.Settings) error {
	c.say("3. The way from the address to this computer")
	if onTailscale(s) {
		c.say("   Type this in another window. It stays so after a restart, and takes the place of\n"+
			"   what you may serve at this address already:\n\n     tailscale serve --bg %d\n", s.Port)
		c.say("   If that is refused, put sudo before it, or type once: sudo tailscale set --operator=$USER")
	} else {
		c.say("   Your front server must do this for %s:", s.Origin)
		c.say("   - speak HTTPS, with a certificate that the phone trusts")
		c.say("   - send every request on to http://127.0.0.1:%d of this computer", s.Port)
		c.say("   - leave the Host header as it is: %s", s.Host())
		c.say("   - limit how many requests a stranger can send, because the address is public")
	}
	_, err := c.ask(ctx, "   Press Enter when that is done: ")
	return err
}

func (c *command) offerNotices(ctx context.Context, s phonectl.Settings) error {
	c.say("5. Notices")
	if !s.Notices {
		c.say("   They are off. Turn them on with: ataniq phone notices on")
		return nil
	}
	c.say("   A notice says how many questions wait, and never what they are. It goes")
	c.say("   through the notice service of the maker of your phone's browser.")
	c.say("   On an iPhone: open %s in Safari, tap Share, then Add to Home Screen.", s.Origin)
	c.say("   Open Ataniq from the Home Screen, sign in there and turn on notices.")
	c.say("   On another phone: open the address and turn on notices on the page.")
	yes, err := c.agree(ctx, "   Are they on, and shall a test notice go out?\n   ")
	if err != nil || !yes {
		return err
	}
	if err := c.test(ctx); err != nil {
		if ctx.Err() != nil {
			return err
		}
		c.say("   That did not work: %s", localjobs.Printable(err.Error()))
		c.say("   Try again at any time with: ataniq phone test")
	}
	return nil
}
