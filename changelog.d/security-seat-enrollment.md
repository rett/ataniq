- The phone accepts only the three supported passkey kinds for a login.
  First pairing now records durable enrollment. Losing the last owner key or
  either copy of the enrollment evidence requires owner recovery.
  Card authorization now checks the stored owner class.
  Desk acts require the session's live owner credential and record its ID in
  the control journal. The owner can remove a passkey from the phone by
  signing its removal card. The scratch console reports when recovery or an
  owner passkey is required. Removing the last key requires owner recovery.
