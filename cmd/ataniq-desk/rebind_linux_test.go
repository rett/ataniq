package main

import (
	"strings"
	"testing"
	"testing/synctest"

	"ataniq/internal/clientapi"
)

func TestDeskRequestAcrossLaunches(t *testing.T) {
	for _, approved := range []bool{false, true} {
		name := "denied"
		if approved {
			name = "opened"
		}
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newControlPeer(t)
				w := f.worker()
				w.press('w')
				if approved {
					f.approveWorkerWindow(w)
				}
				launch := &clientapi.DirectoryLaunch{Epoch: 13, Intent: strings.Repeat("b", 32)}
				f.mu.Lock()
				f.row.Launch = launch
				if !approved {
					f.pending = ""
				}
				f.mu.Unlock()
				w.next()
				if approved {
					if w.screen.requestLaunch != launch.ID() {
						t.Error("opening did not rebind to the new launch")
					}
					f.setWorld(deskWorld{"ended", "refused"})
					w.next()
					if w.screen.requestID != windowID {
						t.Fatal("refusal retired the opening")
					}
					f.setWorld(deskWorld{"ended", "readable"})
					w.next()
				}
				if w.screen.requestID != "" || w.screen.can(clientapi.OpWindowClose) || !w.screen.can(clientapi.OpWindowRequest) {
					t.Fatal("ended request still held after a successful read on its new launch")
				}
			})
		})
	}
}
