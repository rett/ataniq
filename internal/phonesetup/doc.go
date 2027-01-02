// Package phonesetup is the command "ataniq phone": it sets up the phone service
// (cmd/ataniq-phone), pairs phones with it and shows how it stands. [Run] is all
// of it, and [World] is all that it takes from outside. Package phonectl has the
// service's settings and the link to it.
//
// # What holds
//
//   - A phone is paired only after the user typed the word yes below the words of
//     its key. What was typed before the words were shown does not count.
//   - However a pairing ends, by Ctrl-C too, it is rejected unless it was
//     confirmed. Only a kill of this program leaves one open, until the service
//     ends it after five minutes.
//   - The pairing code goes to the terminal and nowhere else: to no program, no
//     file and no error. What needs it refuses to run without a terminal.
//   - What another program prints is data. It is read up to a limit, checked, and
//     shown only without control characters.
//   - Nothing here runs sudo or changes Tailscale. The user gets the command.
package phonesetup
