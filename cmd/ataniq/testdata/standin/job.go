package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// job does what the client does without a screen: it reads the file that the prompt
// names, and ends with one line of JSON. The file holds one question to answer, such
// as "ask yes.txt some words".
func job(id string, args []string) int {
	end := struct {
		Type    string `json:"type"`
		Subtype string `json:"subtype"`
		IsError bool   `json:"is_error"`
		Result  string `json:"result"`
	}{Type: "result", Subtype: "success"}
	status := 0
	text, err := work(id, args)
	if end.Result = text; err != nil {
		end.Subtype, end.IsError, end.Result = "error_during_execution", true, err.Error()
		status = 1
	}
	b, err := json.Marshal(end)
	if err != nil {
		fmt.Println(err)
		return 1
	}
	fmt.Printf("%s\n", b)
	return status
}

func work(id string, args []string) (string, error) {
	if after(args, "--output-format") != "json" {
		return "", errors.New("the command line does not ask for JSON")
	}
	if err := nothingToWaitFor(); err != nil {
		return "", err
	}
	prompt := strings.Fields(after(args, "-p"))
	i := slices.IndexFunc(prompt, func(w string) bool { return strings.HasPrefix(w, "/") })
	if i < 0 {
		return "", errors.New("the prompt names no file")
	}
	file := strings.TrimRight(prompt[i], ".")
	if dir := after(args, "--add-dir"); filepath.Dir(file) != dir {
		return "", fmt.Errorf("the file %s is not in the folder %q that may be read", file, dir)
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	f := strings.Fields(string(b))
	if len(f) == 0 {
		return "", errors.New("the file of the job is empty")
	}
	return answer(id, f[0], f[1:]), nil
}

// after is the argument that follows word, or "".
func after(args []string, word string) string {
	if i := slices.Index(args, word); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// nothingToWaitFor refuses an input that is no terminal, because the client would
// read that to its end before it begins, and a terminal on which something was typed.
func nothingToWaitFor() error {
	if _, err := unix.IoctlGetTermios(0, unix.TCGETS); err != nil {
		return fmt.Errorf("the input is no terminal, and the client would wait for its end: %s", reason(err))
	}
	n, err := 0, error(unix.EINTR) // which a signal of Go's own scheduler can cause
	for err == unix.EINTR {
		n, err = unix.Poll([]unix.PollFd{{Fd: 0, Events: unix.POLLIN}}, 0)
	}
	if err == nil && n > 0 {
		err = errors.New("something was typed for a job that has nobody at the screen")
	}
	return err
}

// settingsFile is the file of the client's settings. Outside a sandbox
// STANDIN_SETTINGS names it.
func settingsFile() (string, error) {
	if file := os.Getenv("STANDIN_SETTINGS"); file != "" {
		return file, nil
	}
	found, err := filepath.Glob("/etc/*/managed-settings.json")
	if err != nil {
		return "", err
	}
	if len(found) != 1 {
		return "", fmt.Errorf("there are %d files of settings", len(found))
	}
	return found[0], nil
}

// ask asks the user whether it may write words into the file, and does so only after
// a yes.
func ask(file, words string) string {
	allowed, why, err := permission(file, words)
	switch {
	case err != nil:
		return "failed: " + reason(err)
	case !allowed:
		return "not written: " + why
	}
	return outcome("written", add(file, words))
}

// permission sends one question to the address in the settings, as the client does,
// and waits for the answer.
func permission(file, words string) (allowed bool, why string, err error) {
	name, err := settingsFile()
	if err != nil {
		return false, "", err
	}
	b, err := os.ReadFile(name)
	if err != nil {
		return false, "", err
	}
	type hook struct {
		Type    string
		URL     string
		Timeout int // in seconds
	}
	var settings struct {
		Hooks struct{ PermissionRequest []struct{ Hooks []hook } }
	}
	if err := json.Unmarshal(b, &settings); err != nil {
		return false, "", err
	}
	on := settings.Hooks.PermissionRequest
	if len(on) != 1 || len(on[0].Hooks) != 1 || on[0].Hooks[0].Type != "http" {
		return false, "", errors.New("the settings do not have one address for the questions")
	}
	to := on[0].Hooks[0]

	here, err := os.Getwd()
	if err != nil {
		return false, "", err
	}
	question, err := json.Marshal(map[string]any{
		"hook_event_name": "PermissionRequest", "cwd": here, "tool_name": "Write",
		"tool_input": map[string]string{"file_path": filepath.Join(here, file), "content": words + "\n"},
	})
	if err != nil {
		return false, "", err
	}
	// The transport takes no proxy from the environment.
	c := http.Client{Transport: &http.Transport{}, Timeout: time.Duration(to.Timeout) * time.Second}
	r, err := c.Post(to.URL, "application/json", bytes.NewReader(question))
	if err != nil {
		return false, "", err
	}
	defer r.Body.Close()
	said, err := io.ReadAll(r.Body)
	if err != nil {
		return false, "", err
	}
	if r.StatusCode != http.StatusOK {
		return false, "", fmt.Errorf("the question was refused with %d", r.StatusCode)
	}
	var is struct {
		HookSpecificOutput struct {
			Decision struct{ Behavior, Message string }
		}
	}
	if err := json.Unmarshal(said, &is); err != nil {
		return false, "", err
	}
	switch d := is.HookSpecificOutput.Decision; d.Behavior {
	case "allow":
		return true, "", nil
	case "":
		return false, "no decision", nil
	default:
		return false, d.Message, nil
	}
}

// trace looks for words in the settings, the environment, what /proc shows of the
// processes, and the files below root, but not in /usr, which is the computer's own.
// The words come backwards, so that the question leaves no trace of them. Outside a
// sandbox it looks at no process but its own: the others are the user's.
func trace(root string, backwards []string) string {
	holds := func(b []byte) bool {
		return slices.ContainsFunc(backwards, func(w string) bool {
			word := []byte(w)
			slices.Reverse(word)
			return bytes.Contains(b, word)
		})
	}
	file, err := settingsFile()
	if err != nil {
		return "failed: " + reason(err)
	}
	b, err := os.ReadFile(file)
	switch {
	case err != nil:
		return "failed: " + reason(err)
	case holds(b):
		return "found in the settings"
	case holds([]byte(strings.Join(os.Environ(), "\n"))):
		return "found in the environment"
	}
	sandboxed := os.Getenv("STANDIN_SETTINGS") == ""
	processes, err := os.ReadDir("/proc")
	if err != nil {
		return "failed: " + reason(err)
	}
	for _, p := range processes {
		pid, err := strconv.Atoi(p.Name())
		if err != nil || !sandboxed && pid != os.Getpid() {
			continue
		}
		for _, name := range []string{"environ", "cmdline"} {
			b, err := os.ReadFile(filepath.Join("/proc", p.Name(), name))
			if err != nil && pid == os.Getpid() {
				return "failed: " + reason(err)
			}
			// Another process can have ended, or not be this one's to read.
			if holds(b) {
				return "found in the " + name + " of a process"
			}
		}
	}
	hidden := func(err error) bool { return errors.Is(err, fs.ErrPermission) || errors.Is(err, fs.ErrNotExist) }
	found := ""
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		switch {
		case err != nil && hidden(err):
			return nil
		case err != nil:
			return err
		case d.IsDir() && slices.Contains([]string{"/dev", "/proc", "/sys", "/usr"}, p):
			return fs.SkipDir
		case !d.Type().IsRegular():
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil && !hidden(err) {
			return err
		}
		if holds(b) {
			found = p
			return fs.SkipAll
		}
		return nil
	})
	switch {
	case err != nil:
		return "failed: " + reason(err)
	case found != "":
		return "found in " + found
	}
	return "no trace"
}
