package profile

// The fixed ordinary user of [IdentityUser]. The ids and the name are
// constants and never an input: the two sides of a managed start run under
// different ids and must build the same plan and the same digest.
const (
	// UserUID and UserGID are the ids inside. Any id but 0 would do. A lead in
	// any mode can make a nested user and mount namespace by itself (unshare
	// with no id map) and holds every capability in it; what differs is the
	// tools a lead uses, which start bubblewrap. Bubblewrap writes an id map,
	// and the kernel lets no process without CAP_SETFCAP map the UID 0 of its
	// own user namespace into a new one, so bubblewrap fails under the root
	// mode. A non-zero id maps, so this mode lets those tools run.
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

// UserPlaces says whether the sandbox has the places that build and test tools
// of a real project look for: the made-up machine id at MachineIDInside, the
// empty folder at MntInside, and a new, empty tmpfs at VarTmpInside and at
// RunLockInside. Only [IdentityUser] has them, for every runtime. The folders
// /var and /run themselves stay on the read-only root.
func (m IdentityMode) UserPlaces() bool { return m == IdentityUser }
