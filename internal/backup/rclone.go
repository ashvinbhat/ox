package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
)

// archiveGlob matches the archives ox uploads, so listing and pruning never
// touch anything else on the remote.
const archiveGlob = "ox-backup-*.tar.gz"

// ErrNotSetUp means rclone or its remote is missing: `ox backup setup`
// prints the steps.
var ErrNotSetUp = errors.New("backups aren't set up: `ox backup setup` prints the steps")

type rclone struct{ bin string }

func (r rclone) run(ctx context.Context, args ...string) (string, error) {
	var out, stderr bytes.Buffer
	cmd := exec.CommandContext(ctx, r.bin, args...)
	cmd.Stdout, cmd.Stderr = &out, &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", fmt.Errorf("rclone isn't installed: %w", ErrNotSetUp)
		}
		msg := lastLine(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("rclone %s: %s", args[0], msg)
	}
	return out.String(), nil
}

// remoteName is the part of "name:folder" before the colon.
func remoteName(remote string) (string, error) {
	name, _, ok := strings.Cut(remote, ":")
	if !ok || name == "" {
		return "", fmt.Errorf("remote %q has no rclone remote name: want name: or name:folder", remote)
	}
	return name, nil
}

// remoteType is the type rclone gives the remote's name, "" when it has none.
func (r rclone) remoteType(ctx context.Context, remote string) (string, error) {
	name, err := remoteName(remote)
	if err != nil {
		return "", err
	}
	out, err := r.run(ctx, "listremotes", "--long")
	if err != nil {
		return "", err
	}
	for line := range strings.SplitSeq(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[0] == name+":" {
			return f[1], nil
		}
	}
	return "", nil
}

// checkCrypt refuses a remote that isn't an rclone crypt remote: the crypt
// layer is what encrypts a backup before it leaves the box.
func (r rclone) checkCrypt(ctx context.Context, remote string) error {
	typ, err := r.remoteType(ctx, remote)
	if err != nil {
		return err
	}
	switch typ {
	case "crypt":
		return nil
	case "":
		name, _ := remoteName(remote)
		return fmt.Errorf("rclone has no remote named %s: %w", name, ErrNotSetUp)
	default:
		return fmt.Errorf("%s is a %s remote, not crypt: a backup would go up unencrypted", remote, typ)
	}
}

func (r rclone) upload(ctx context.Context, src, remote, name string) error {
	_, err := r.run(ctx, "copyto", src, remoteFile(remote, name))
	return err
}

func (r rclone) download(ctx context.Context, remote, name, dst string) error {
	_, err := r.run(ctx, "copyto", remoteFile(remote, name), dst)
	return err
}

// list names the archives on the remote.
func (r rclone) list(ctx context.Context, remote string) ([]string, error) {
	out, err := r.run(ctx, "lsf", "--files-only", "--include", archiveGlob, remote)
	if err != nil {
		return nil, err
	}
	var names []string
	for line := range strings.SplitSeq(out, "\n") {
		if line = strings.TrimSpace(line); line != "" {
			names = append(names, line)
		}
	}
	return names, nil
}

// prune deletes the archives older than keepDays.
func (r rclone) prune(ctx context.Context, remote string, keepDays int) error {
	_, err := r.run(ctx, "delete", "--min-age", fmt.Sprintf("%dd", keepDays), "--include", archiveGlob, remote)
	return err
}

func remoteFile(remote, name string) string {
	if strings.HasSuffix(remote, ":") || strings.HasSuffix(remote, "/") {
		return remote + name
	}
	return remote + "/" + name
}

// logStamp is the date rclone puts before each log line.
var logStamp = regexp.MustCompile(`^\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2} `)

// lastLine is rclone's last log line, which names what failed.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return logStamp.ReplaceAllString(l, "")
		}
	}
	return ""
}

// CheckRemote checks, without touching the remote, that rclone runs and
// knows the remote as crypt.
func CheckRemote(ctx context.Context, o Options) error {
	return rclone{bin: o.Rclone}.checkCrypt(ctx, o.Remote)
}
