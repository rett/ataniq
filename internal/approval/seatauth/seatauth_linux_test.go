package seatauth_test

import "testing"

// The cases of the leaf are run as subtests of one test, each in the file of
// its own part.
func TestSeatAuth(t *testing.T) {
	t.Run("LoginRoundTrip", loginRoundTrip)
	t.Run("StaleChallengeRefused", staleChallengeRefused)
	t.Run("WrongOriginRefused", wrongOriginRefused)
	t.Run("RevokedKeyRefused", revokedKeyRefused)
	t.Run("RevokedKeyToldInRecovery", revokedKeyToldInRecovery)
	t.Run("CounterNeverLowered", counterNeverLowered)
	t.Run("PairRedeemedOnce", pairRedeemedOnce)
	t.Run("PairForOtherRelyingPartyRefused", pairForOtherRelyingPartyRefused)
	t.Run("ServesGatePorts", servesGatePorts)
	t.Run("ErrorsCarryGateWords", errorsCarryGateWords)
	t.Run("SeatSourceOnly", func(t *testing.T) {
		seatSourceOnly(t)
		seatSourceDrawsNothing(t)
	})
	t.Run("ErrorsHoldNothingTheSeatSent", func(t *testing.T) {
		errorsHoldNothingTheSeatSent(t)
		pairErrorsHoldNothing(t)
	})
}
