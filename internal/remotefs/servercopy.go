package remotefs

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Errors of a copy the server makes, apart from its failing: the server
// that cannot make one has it made through the app instead.
var (
	// ErrNoExec is a server the app cannot run a command on: no SSH
	// channel for one, or a shell that refuses it.
	ErrNoExec = errors.New("no shell on the server to copy with")
	// ErrNoCp is a server without cp.
	ErrNoCp = errors.New("no cp on the server")
	// ErrPathsUnseen is a shell that does not see the paths SFTP shows,
	// as one chrooted apart from the files.
	ErrPathsUnseen = errors.New("the server's shell does not see the copy's paths")
	// ErrTargetDir is a file copied onto a folder of its name.
	ErrTargetDir = errors.New("a folder is in the way")
)

// copyExit... are what the script of CopyOnServer exits with, before cp
// runs, to tell them apart from cp's own failures.
const (
	copyExitNoPaths   = 21
	copyExitTargetDir = 22
)

// CopyOnServer copies src to dst on the server itself, with cp over an
// exec channel of its own, so that no bytes of it cross the network. A
// folder that dst is replaces its files with those of a folder src, and
// keeps the others, as a copy through the app does; a link is copied as a
// link. ErrNoExec, ErrNoCp and ErrPathsUnseen say that the server cannot
// make the copy, rather than that it failed.
func CopyOnServer(ctx context.Context, client *ssh.Client, src, dst string) error {
	if client == nil {
		return ErrNoExec
	}
	dir := path.Dir(dst)
	q := ShellQuote
	script := fmt.Sprintf(`[ -e %[1]s ] || [ -L %[1]s ] || exit %[3]d
[ -d %[2]s ] || exit %[3]d
if [ -L %[1]s ] || [ ! -d %[1]s ]; then
	[ -d %[4]s ] && exit %[5]d
	cp -R -- %[1]s %[4]s
elif [ -d %[4]s ]; then
	cp -R -- %[1]s/. %[4]s/
else
	cp -R -- %[1]s %[4]s
fi`, q(src), q(dir), copyExitNoPaths, q(dst), copyExitTargetDir)
	stderr, err := runSh(ctx, client, script)
	if err == nil {
		return nil
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitStatus() {
		case 127:
			return fmt.Errorf("%w: %s", ErrNoCp, stderr)
		case copyExitNoPaths:
			return ErrPathsUnseen
		case copyExitTargetDir:
			return ErrTargetDir
		}
	}
	if msg := strings.TrimSpace(stderr); msg != "" {
		return fmt.Errorf("cp: %s", msg)
	}
	return err
}

// runSh runs script with sh on the server, over an exec channel of its
// own, stopping it when ctx ends, and returns the last lines it printed to
// stderr. ErrNoExec is a server that runs no shell.
func runSh(ctx context.Context, client *ssh.Client, script string) (string, error) {
	sess, err := client.NewSession()
	if err != nil {
		return "", ErrNoExec
	}
	defer sess.Close()
	stderr := &tailBuffer{max: 4 << 10}
	sess.Stderr = stderr
	// Through sh whatever the login shell is, which runs the command.
	if err := sess.Start("sh -c " + ShellQuote(script)); err != nil {
		return "", ErrNoExec
	}
	defer context.AfterFunc(ctx, func() {
		sess.Signal(ssh.SIGKILL)
		sess.Close()
	})()
	err = sess.Wait()
	if err := ctx.Err(); err != nil {
		return "", err
	}
	return stderr.lines(3), err
}
