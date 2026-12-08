package leaddaemon

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ataniq/internal/approval/credkind"
	"ataniq/internal/approval/gatehost"
	"ataniq/internal/approval/ownerwire"
	"ataniq/internal/approval/seatauth"
	"ataniq/internal/approval/seatkeys"
	"ataniq/internal/approval/webauthntest"
	"ataniq/internal/deskcontrol"
	"ataniq/internal/peercred"
)

// The tests of root's pairing on the admin socket (admin_pair_linux.go).
// Every top-level name here starts with ad.

// adRecPairing counts the calls of a pairing and which were starts.
type adRecPairing struct {
	AdminPairing
	mu             sync.Mutex
	n, starts, cfs int
}

func (p *adRecPairing) note(start, confirm bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.n++
	if start {
		p.starts++
	}
	if confirm {
		p.cfs++
	}
}

func (p *adRecPairing) calls() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.n
}

func (p *adRecPairing) PairStart(replace bool) (string, time.Time, error) {
	p.note(true, false)
	return p.AdminPairing.PairStart(replace)
}

func (p *adRecPairing) PairStatus() ownerwire.PairStatus {
	p.note(false, false)
	return p.AdminPairing.PairStatus()
}

func (p *adRecPairing) PairConfirm(id string) (seatkeys.StoredKey, error) {
	p.note(false, true)
	return p.AdminPairing.PairConfirm(id)
}

func (p *adRecPairing) PairReject(id string) error {
	p.note(false, false)
	return p.AdminPairing.PairReject(id)
}

// adPairWorld is an empty list of keys in a temporary folder and the seat's
// authentication over it, on the rig's clock.
type adPairWorld struct {
	path string
	keys *seatkeys.KeyFile
	auth *seatauth.Auth
}

func adNewPairWorld(t *testing.T, r *cgRig) *adPairWorld {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	w := &adPairWorld{path: filepath.Join(dir, "keys")}
	keys, err := seatkeys.OpenKeys(w.path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { keys.Close() })
	auth, err := seatauth.New(seatauth.Config{Keys: keys, Now: func() (time.Time, time.Time) { n := r.clk.now(); return n, n }})
	if err != nil {
		t.Fatal(err)
	}
	w.keys, w.auth = keys, auth
	return w
}

// adService is the admin service over the rig with the world's pairing and
// keys.
func adService(t *testing.T, r *cgRig, w *adPairWorld, pairing AdminPairing) (*Admin, *adRec) {
	t.Helper()
	rec := &adRec{}
	cfg := adConfig(r, rec)
	cfg.Pairing, cfg.Keys = pairing, w.keys
	return adNew(t, cfg), rec
}

// adPhone presents a new passkey to the seat's pairing with the code, as the
// seat's seat.pair does, and returns the phone.
func adPhone(t *testing.T, auth gatehost.PairPort, code string) *webauthntest.Authenticator {
	t.Helper()
	a, err := webauthntest.New(cgRPID, cgOrigin)
	if err != nil {
		t.Fatal(err)
	}
	src := ownerwire.Source{Surface: ownerwire.SurfaceSeat, Session: "ab12ab12ab12ab12"}
	if _, err := auth.PairPresent(context.Background(), src, ownerwire.SeatPairParams{
		Code: code, CredentialID: a.CredentialID, PublicKey: a.SPKI(), AuthenticatorData: a.RegistrationAuthData(), RPID: cgRPID,
	}); err != nil {
		t.Fatalf("PairPresent: %v", err)
	}
	return a
}

// A marker that cannot be opened with O_NOFOLLOW must keep its cause through
// confirmation. Match the entire log line so it can contain no pairing data.
func adTestMarkerRefusal(t *testing.T, dir, prefix string, confirm func() string) {
	t.Helper()
	marker := filepath.Join(dir, seatkeys.EnrollmentMarker)
	if err := os.Symlink("unreadable-marker", marker); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Remove(marker); err != nil {
			t.Error(err)
		}
	})
	want := prefix + SafeText(errors.Join(seatkeys.ErrOwnerRecovery, syscall.ELOOP).Error())
	if !slices.Contains(strings.Split(confirm(), "\n"), want) {
		t.Errorf("missing confirmation log line %q", want)
	}
}

// adAddKey puts a credential of the kind on the list, as an earlier pairing
// would have.
func adAddKey(t *testing.T, keys *seatkeys.KeyFile, kind string, at time.Time) seatkeys.StoredKey {
	t.Helper()
	a, err := webauthntest.New(cgRPID, cgOrigin)
	if err != nil {
		t.Fatal(err)
	}
	reg := a.Create(make([]byte, 32))
	c, err := credkind.Register(credkind.RegistrationInput{RPID: a.RPID, CredentialID: reg.CredentialID, SPKI: reg.PublicKey, AuthenticatorData: reg.AuthenticatorData})
	if err != nil {
		t.Fatal(err)
	}
	if kind == "" {
		kind = c.Kind
	}
	k, err := keys.AddFirstKey(seatkeys.NewKey{CredentialID: c.CredentialID, PublicKey: c.SPKI, Kind: kind, PairedAt: at, Words: cgWords})
	if err != nil {
		t.Fatal(err)
	}
	return k
}

func adPairCode(t *testing.T, s *Admin, replace bool) (AdminPairCodeResult, string) {
	t.Helper()
	var out AdminPairCodeResult
	err := adCall(t, s, AdminPairCode, AdminPairCodeParams{Replace: replace}, &out)
	return out, adWord(err)
}

func adPairStatus(t *testing.T, s *Admin) ownerwire.PairStatus {
	t.Helper()
	var st ownerwire.PairStatus
	if err := adCall(t, s, AdminPairStatus, AdminEmpty{}, &st); err != nil {
		t.Fatalf("pair.status: %v", err)
	}
	return st
}

func init() {
	cgCase("PairRootOnly", func(t *testing.T) {
		r := newCGRig(t)
		w := adNewPairWorld(t, r)
		pairing := &adRecPairing{AdminPairing: w.auth}
		s, rec := adService(t, r, w, pairing)
		for _, uid := range []uint32{1000, adDaemonUID, 65534} {
			cfg := s.cfg
			cfg.Peer = &peercred.Fake{Cred: peercred.Cred{UID: uid, PID: 9}}
			ns := adNew(t, cfg)
			for _, op := range []AdminOp{AdminPairCode, AdminPairStatus, AdminPairConfirm} {
				srv, cli := net.Pipe()
				done := make(chan struct{})
				go func() { defer close(done); ns.ServeConn(context.Background(), srv) }()
				cli.SetDeadline(time.Now().Add(5 * time.Second))
				kind, _ := AdminOpKind(op)
				go cli.Write(adFrame(kind, `{"replace":false}`))
				n, _ := io.Copy(io.Discard, cli)
				<-done
				if n != 0 {
					t.Fatalf("uid %d %s: %d bytes", uid, op, n)
				}
			}
		}
		if pairing.calls() != 0 || rec.greets != 0 {
			t.Fatalf("pairing calls %d, greets %d", pairing.calls(), rec.greets)
		}
		if !strings.Contains(rec.logText(), "admin: refused peer uid "+strconv.Itoa(adDaemonUID)) {
			t.Fatalf("log %q", rec.logText())
		}
		// The admin files register nothing on a clientapi server: they do not
		// import it, and the service's only ports are its two serve methods.
		for _, path := range adNonTestFiles(t, ".") {
			if !strings.HasPrefix(filepath.Base(path), "admin_") {
				continue
			}
			f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				if p, _ := strconv.Unquote(imp.Path.Value); p == "ataniq/internal/clientapi" {
					t.Errorf("%s imports clientapi", path)
				}
			}
		}
		got := adMethodNames(reflect.TypeOf(&Admin{}))
		if !slices.Equal(got, []string{"Serve", "ServeConn"}) {
			t.Fatalf("Admin methods %v", got)
		}
	})

	cgCase("AdminPairWritesSeatkeys", func(t *testing.T) {
		r := newCGRig(t)
		w := adNewPairWorld(t, r)
		s, rec := adService(t, r, w, w.auth)
		code, word := adPairCode(t, s, false)
		if word != "" || code.Code == "" || code.ExpiresAt != "2026-11-28T10:50:00Z" {
			t.Fatalf("pair.code: %s %+v", word, code)
		}
		if strings.Contains(rec.logText(), code.Code) {
			t.Fatal("the code is in the log")
		}
		if st := adPairStatus(t, s); st.Phase != ownerwire.PairWaiting {
			t.Fatalf("status %+v", st)
		}
		if _, word := adPairCode(t, s, false); word != AdminPairingOpen {
			t.Fatalf("a second code: %s", word)
		}
		phone := adPhone(t, w.auth, code.Code)
		st := adPairStatus(t, s)
		if st.Phase != ownerwire.PairPending || len(st.Words) != 8 || st.PendingID == "" {
			t.Fatalf("pending %+v", st)
		}
		if word := adWord(adCall(t, s, AdminPairConfirm, AdminPendingParams{PendingID: strings.Repeat("0", len(st.PendingID))}, &AdminPaired{})); word != AdminPairingChanged {
			t.Fatalf("another pending id: %s", word)
		}
		var paired AdminPaired
		t.Run("marker open failure", func(t *testing.T) {
			adTestMarkerRefusal(t, filepath.Dir(w.path), "admin: pair confirm: "+seatauth.ErrOwnerRecovery.Error()+": ", func() string {
				if word := adWord(adCall(t, s, AdminPairConfirm, AdminPendingParams{PendingID: st.PendingID}, &paired)); word != AdminOwnerRecovery {
					t.Fatalf("pair.confirm: %s", word)
				}
				return rec.logText()
			})
		})
		if err := adCall(t, s, AdminPairConfirm, AdminPendingParams{PendingID: st.PendingID}, &paired); err != nil {
			t.Fatalf("pair.confirm: %v", err)
		}
		if paired.Words != strings.Join(st.Words, " ") || paired.ID != seatkeys.KeyDisplayID(phone.CredentialID) || paired.Kind == "" {
			t.Fatalf("paired %+v", paired)
		}
		if word := adWord(adCall(t, s, AdminPairConfirm, AdminPendingParams{PendingID: st.PendingID}, &AdminPaired{})); word != AdminSeatConfirmNeeded {
			t.Fatalf("a second confirm: %s", word)
		}
		// The list, reopened, holds exactly that credential.
		if err := w.keys.Close(); err != nil {
			t.Fatal(err)
		}
		again, err := seatkeys.OpenKeys(w.path)
		if err != nil {
			t.Fatal(err)
		}
		defer again.Close()
		keys, err := again.Keys()
		if err != nil {
			t.Fatal(err)
		}
		if len(keys) != 1 || keys[0].ID != paired.ID || keys[0].Words != paired.Words || keys[0].Revoked {
			t.Fatalf("keys %+v", keys)
		}
	})

	cgCase("LaterPairNeedsSeatConfirm", func(t *testing.T) {
		t.Run("one usable credential listed", func(t *testing.T) {
			r := newCGRig(t)
			pairing := &adRecPairing{AdminPairing: r.auth}
			rec := &adRec{}
			cfg := adConfig(r, rec)
			cfg.Pairing = pairing
			s := adNew(t, cfg)
			for _, replace := range []bool{false, true} {
				if _, word := adPairCode(t, s, replace); word != AdminSeatConfirmNeeded {
					t.Fatalf("pair.code: %s", word)
				}
			}
			if pairing.starts != 2 {
				t.Fatalf("%d PairStart calls", pairing.starts)
			}
		})
		t.Run("a credential added between the code and the confirm", func(t *testing.T) {
			r := newCGRig(t)
			w := adNewPairWorld(t, r)
			pairing := &adRecPairing{AdminPairing: w.auth}
			s, _ := adService(t, r, w, pairing)
			code, word := adPairCode(t, s, false)
			if word != "" {
				t.Fatalf("pair.code: %s", word)
			}
			adPhone(t, w.auth, code.Code)
			st := adPairStatus(t, s)
			adAddKey(t, w.keys, "", cgStart)
			if word := adWord(adCall(t, s, AdminPairConfirm, AdminPendingParams{PendingID: st.PendingID}, &AdminPaired{})); word != AdminSeatConfirmNeeded {
				t.Fatalf("pair.confirm: %s", word)
			}
			if pairing.cfs != 1 {
				t.Fatal("PairConfirm did not check enrollment")
			}
			if keys, _ := w.keys.Keys(); len(keys) != 1 {
				t.Fatalf("%d keys", len(keys))
			}
			if again := adPairStatus(t, s); again.Phase != ownerwire.PairPending || again.PendingID != st.PendingID {
				t.Fatalf("the credential is not pending any more: %+v", again)
			}
			// A reject still works: it only lowers what anyone may do.
			if err := adCall(t, s, AdminPairReject, AdminPendingParams{PendingID: st.PendingID}, &AdminEmpty{}); err != nil {
				t.Fatalf("pair.reject: %v", err)
			}
			if word := adWord(adCall(t, s, AdminPairReject, AdminPendingParams{PendingID: st.PendingID}, &AdminEmpty{})); word != AdminNoPairing {
				t.Fatalf("a second reject: %s", word)
			}
		})
		for _, damage := range []string{"revoked", "missing list", "missing marker", "damaged list"} {
			t.Run(damage, func(t *testing.T) {
				r := newCGRig(t)
				w := adNewPairWorld(t, r)
				gone := adAddKey(t, w.keys, "platform-passkey", cgStart)
				var err error
				switch damage {
				case "revoked":
					err = w.keys.RevokeKeys([]string{gone.ID}, cgStart)
				case "missing list":
					err = os.Remove(w.path)
				case "missing marker":
					err = os.Remove(filepath.Join(filepath.Dir(w.path), seatkeys.EnrollmentMarker))
				case "damaged list":
					err = os.Truncate(w.path, 9)
				}
				if err != nil {
					t.Fatal(err)
				}
				s, _ := adService(t, r, w, w.auth)
				if code, word := adPairCode(t, s, false); word != AdminOwnerRecovery || code.Code != "" {
					t.Fatalf("code %+v, word %s", code, word)
				}
				if word := adWord(adCall(t, s, AdminPairConfirm, AdminPendingParams{PendingID: "abcdabcdabcdabcd"}, &AdminPaired{})); word != AdminOwnerRecovery {
					t.Fatalf("pair.confirm: %s", word)
				}

			})
		}
		t.Run("a list that cannot be read", func(t *testing.T) {
			r := newCGRig(t)
			w := adNewPairWorld(t, r)
			s, _ := adService(t, r, w, w.auth)
			if err := w.keys.Close(); err != nil {
				t.Fatal(err)
			}
			if _, word := adPairCode(t, s, false); word != AdminKeysUnavailable {
				t.Fatalf("pair.code: %s", word)
			}
		})
	})
}

// Two pairing sessions can both reach the words before either owner confirms.
// The store, shared by both, must give bootstrap to exactly one of them.
func TestFirstPairingConcurrentConfirm(t *testing.T) {
	r := newCGRig(t)
	w := adNewPairWorld(t, r)
	other, err := seatauth.New(seatauth.Config{Keys: w.keys, Now: func() (time.Time, time.Time) { return cgStart, cgStart }})
	if err != nil {
		t.Fatal(err)
	}
	var confirms []func() string
	for _, auth := range []*seatauth.Auth{w.auth, other} {
		s, _ := adService(t, r, w, auth)
		code, word := adPairCode(t, s, false)
		if word != "" {
			t.Fatal(word)
		}
		adPhone(t, auth, code.Code)
		id := adPairStatus(t, s).PendingID
		confirms = append(confirms, func() string {
			return adWord(adCall(t, s, AdminPairConfirm, AdminPendingParams{PendingID: id}, &AdminPaired{}))
		})
	}
	start := make(chan struct{})
	results := make(chan string, 2)
	for _, confirm := range confirms {
		go func() { <-start; results <- confirm() }()
	}
	close(start)
	got := []string{<-results, <-results}
	keys, err := w.keys.EnrollmentKeys()
	if err != nil || len(keys) != 1 || !slices.Contains(got, "") || !slices.Contains(got, AdminSeatConfirmNeeded) {
		t.Fatalf("confirms %v keys %v err %v", got, keys, err)
	}
}

func TestRecoveryOnlyOpensStopBreakGlass(t *testing.T) {
	r := newCGRig(t)
	desk, connect := adPhaseDesk(t, r, []deskcontrol.Op{deskcontrol.OpStop, deskcontrol.OpSend})
	cfg := adConfig(r, &adRec{})
	cfg.Desk = desk
	s := adNew(t, cfg)
	conn := connect(cgOwner)
	if err := r.keys.RevokeKeys([]string{r.cred}, cgStart); err != nil {
		t.Fatal(err)
	}
	if _, word := adOpen(t, s, conn, []string{"send"}, 5, "", "tools"); word != AdminOwnerRecovery {
		t.Fatalf("send: %s", word)
	}
	if _, word := adOpen(t, s, conn, []string{"stop"}, 5, "owner recovery", "tools"); word != "" {
		t.Fatalf("stop: %s", word)
	}
}

func TestPristineGateCanStillPairAfterCardRefusal(t *testing.T) {
	r := newCGRig(t)
	w := adNewPairWorld(t, r)
	cfg := r.svc.cfg
	cfg.Keys, cfg.Auth = w.keys, w.auth
	cards, err := NewControlCards(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cards.common("window", "cc-test", "", cfg.Desks[0], cgStart); !errors.Is(err, ErrCardInvalid) {
		t.Fatalf("card before pairing: %v", err)
	}
	admin, _ := adService(t, r, w, w.auth)
	if code, word := adPairCode(t, admin, false); word != "" || code.Code == "" {
		t.Fatalf("first pairing refused: %s", word)
	}
}

func TestPairRefusalLogsFirstCredentialFailure(t *testing.T) {
	r := newCGRig(t)
	w := adNewPairWorld(t, r)
	s, rec := adService(t, r, w, w.auth)
	for _, tc := range []struct {
		cause     string
		err       error
		uncertain bool
	}{
		{"sync first credential: disk full", errors.Join(seatkeys.ErrFirstCredentialUncertain, seatkeys.ErrUncertain), true},
		{"write enrollment marker: disk full", nil, false},
		{"commit first credential: read only", nil, false},
		{"earlier store failure", seatkeys.ErrUncertain, false},
	} {
		err := errors.Join(seatauth.ErrOwnerRecovery, tc.err, errors.New(tc.cause))
		var refused *adminRefused
		if !errors.As(s.pairRefusal(AdminPairConfirm, err), &refused) || refused.word != AdminOwnerRecovery || refused.credentialUncertain != tc.uncertain {
			t.Errorf("%s: refusal %+v", tc.cause, refused)
		}
		if !strings.Contains(strings.Join(rec.logs, "\n"), tc.cause) {
			t.Errorf("missing cause %q in %v", tc.cause, rec.logs)
		}
	}
}
