package transport

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/pkg/sftp"
)

// RemoteFS is a remote filesystem over SFTP, carried by the system ssh client.
type RemoteFS struct {
	cmd    *exec.Cmd
	reap   sync.Once
	client *sftp.Client
	cancel context.CancelFunc
	// Windows servers expose drive paths as /C:/Users/...; ToSFTP converts native paths.
	windows bool
}

// OpenSFTP starts the SFTP subsystem through ssh and returns a filesystem. The session
// lives until Close (not until ctx ends), so it can outlive the scan that opened it.
func (c *Conn) OpenSFTP(ctx context.Context, windows bool) (*RemoteFS, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := c.sftpCommand(ctx)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		return nil, err
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second // a ProxyCommand that kept the error output must not hold Wait
	if err := cmd.Start(); err != nil {
		cancel()
		return nil, err
	}
	client, err := sftp.NewClientPipe(stdout, stdin, sftp.UseConcurrentReads(true), sftp.MaxConcurrentRequestsPerFile(16))
	if err != nil {
		cancel()
		_ = cmd.Wait()
		return nil, classify(err, stderr.String())
	}
	return &RemoteFS{client: client, cmd: cmd, cancel: cancel, windows: windows}, nil
}

// Client is the SFTP client, for callers that need operations RemoteFS does not wrap.
func (r *RemoteFS) Client() *sftp.Client { return r.client }

// Close ends the SFTP session and its ssh. The ssh is waited for (in the background, so a
// slow exit holds nobody up): a long-running hopsesh serve would otherwise keep every one
// it ever started as a finished process.
func (r *RemoteFS) Close() error {
	err := r.client.Close()
	r.cancel()
	r.reap.Do(func() { go func() { _ = r.cmd.Wait() }() })
	return err
}

// ToSFTP converts a native remote path (C:\Users\x on Windows) to SFTP form (/C:/Users/x).
func (r *RemoteFS) ToSFTP(p string) string {
	if !r.windows {
		return p
	}
	p = strings.ReplaceAll(p, `\`, "/")
	if len(p) >= 2 && p[1] == ':' {
		p = "/" + p
	}
	return p
}

// WriteFile uploads data atomically (temp name, then rename); used to deploy the helper.
func (r *RemoteFS) WriteFile(name string, data io.Reader, mode os.FileMode) error {
	p := r.ToSFTP(name)
	_ = r.client.MkdirAll(path.Dir(p))
	tmp := p + ".part"
	f, err := r.client.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	_ = r.client.Chmod(tmp, mode)
	_ = r.client.Remove(p)
	return r.client.PosixRename(tmp, p)
}
