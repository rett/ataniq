package profile

// The fixed ordinary user of [IdentityUser]. The ids and the name are
// constants and never an input: the two sides of a managed start run under
// different ids and must build the same plan and the same digest.
const (
	// UserUID and UserGID are the ids inside. Any id but 0 would do: the
	// kernel lets no process without CAP_SETFCAP map the UID 0 of its own
	// user namespace into a new one, so a lead that is UID 0 with every
	// capability dropped cannot start a sandbox of its own.
	UserUID = 1000
	UserGID = 1000
	// UserName is the login name inside, in USER, LOGNAME and the passwd file.
	UserName = "lead"
)

// userPasswd and userGroup are the whole passwd and group file of
// [IdentityUser]: the lead, root and nobody. Files of the host's root, and of
// any other user of the host, show inside as the overflow id 65534, so that id
// has a name. Neither root nor nobody has a home or a shell that works.
const (
	userPasswd = "root:x:0:0:root:/:/bin/false\n" +
		UserName + ":x:1000:1000:" + UserName + ":" + HomeInside + ":" + DefaultShell + "\n" +
		"nobody:x:65534:65534:nobody:/:/bin/false\n"
	userGroup = "root:x:0:\n" + UserName + ":x:1000:\nnobody:x:65534:\n"
)

// UserFiles is the content of the passwd and the group file the sandbox shows
// under the identity mode, and ok false for a mode that shows the host's. The
// content is fixed and in the profile digest, and nothing of the host is in it.
// Whoever starts the sandbox writes both files, byte for byte, at
// [Inputs].PasswdFile and GroupFile before the start.
func (m IdentityMode) UserFiles() (passwd, group string, ok bool) {
	if m != IdentityUser {
		return "", "", false
	}
	return userPasswd, userGroup, true
}
