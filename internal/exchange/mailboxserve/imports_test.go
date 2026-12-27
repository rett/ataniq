package mailboxserve

import (
	"go/ast"
	"go/build"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// TestStartsNothingAndConnectsNowhere reads the source of the service and of
// every package of this module that it reaches. None of them imports a package
// that starts a program or speaks a network protocol. Two packages come near:
// net, which only servecheck imports and only for the list of the interfaces,
// and x/sys/unix, of which each package may use the names below and no other.
func TestStartsNothingAndConnectsNowhere(t *testing.T) {
	allowed := map[string][]string{
		"ataniq/internal/exchange/servecheck net": {"FlagLoopback", "Interface", "Interfaces"},
		"ataniq/internal/exchange/servecheck golang.org/x/sys/unix": {
			"AF_UNIX", "EAGAIN", "EINTR", "Fstat", "Getpeername", "GetsockoptInt", "POLLIN", "Poll", "PollFd", "Read",
			"SOCK_STREAM", "SOL_SOCKET", "SO_ACCEPTCONN", "SO_DOMAIN", "SO_TYPE", "S_IFMT", "S_IFSOCK", "Stat_t",
		},
		"ataniq/internal/exchange/servecheck syscall": {"Stat_t"},
		"ataniq/internal/exchange/mailboxserve net":   {"Interface"},
		"ataniq/internal/exchange/mailboxserve golang.org/x/sys/unix": {
			"AT_EMPTY_PATH", "AT_SYMLINK_NOFOLLOW", "EEXIST", "EINTR", "Flock", "Fstat", "Fstatat", "Fstatfs",
			"LOCK_EX", "LOCK_NB", "O_CLOEXEC", "O_CREAT", "O_DIRECTORY", "O_EXCL", "O_NOFOLLOW", "O_NONBLOCK", "O_RDONLY", "O_WRONLY",
			"Open", "Openat", "RENAME_NOREPLACE", "Renameat2", "STATX_ATTR_MOUNT_ROOT", "STATX_BASIC_STATS", "ST_RDONLY",
			"S_IFMT", "S_IFREG", "Stat_t", "Statfs_t", "Statx", "Statx_t", "Unlinkat",
		},
	}
	// The packages of the standard library that nothing here may import, with
	// what lies below them.
	denied := []string{"C", "crypto/tls", "log/syslog", "net", "os/exec", "os/user", "plugin", "syscall", "unsafe"}

	seen := map[string]bool{}
	var visit func(pkg string)
	visit = func(pkg string) {
		if seen[pkg] {
			return
		}
		seen[pkg] = true
		dir := filepath.Join("..", "..", "..", filepath.FromSlash(strings.TrimPrefix(pkg, "ataniq/")))
		p, err := build.ImportDir(dir, 0)
		if err != nil {
			t.Fatal(err)
		}
		if len(p.CgoFiles) != 0 {
			t.Errorf("%s has cgo files", pkg)
		}
		for _, name := range p.GoFiles {
			f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dir, name), nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			for _, imp := range f.Imports {
				path, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(path, "ataniq/") {
					visit(path)
					continue
				}
				near := strings.Contains(strings.Split(path, "/")[0], ".") ||
					slices.ContainsFunc(denied, func(d string) bool { return path == d || strings.HasPrefix(path, d+"/") })
				names, ok := allowed[pkg+" "+path]
				if near && !ok {
					t.Errorf("%s: %s imports %s", pkg, name, path)
				}
				if ok && imp.Name != nil {
					t.Errorf("%s: %s imports %s under another name", pkg, name, path)
				}
				if ok {
					for _, used := range usedNames(f, path[strings.LastIndex(path, "/")+1:]) {
						if !slices.Contains(names, used) {
							t.Errorf("%s: %s uses %s of %s", pkg, name, used, path)
						}
					}
				}
			}
			if slices.Contains(usedNames(f, "os"), "StartProcess") {
				t.Errorf("%s: %s starts a process", pkg, name)
			}
		}
	}
	visit("ataniq/internal/exchange/mailboxserve")
	for _, want := range []string{"mailboxwire", "servecheck", "wireline"} {
		if !seen["ataniq/internal/exchange/"+want] {
			t.Errorf("the walk did not reach %s", want)
		}
	}
	if !seen["ataniq/internal/inject/command"] {
		t.Error("the walk did not reach the rule for a body")
	}
	t.Logf("%d packages of this module", len(seen))
}

// usedNames are the names that the file takes from the package name pkg.
func usedNames(f *ast.File, pkg string) []string {
	var out []string
	ast.Inspect(f, func(n ast.Node) bool {
		if sel, ok := n.(*ast.SelectorExpr); ok {
			if x, ok := sel.X.(*ast.Ident); ok && x.Name == pkg {
				out = append(out, sel.Sel.Name)
			}
		}
		return true
	})
	return out
}
