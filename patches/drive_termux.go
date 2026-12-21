// SPDX-License-Identifier: BSD-3-Clause

//go:build ts_termux && !ts_omit_drive

package driveimpl

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"sync"

	"tailscale.com/drive"
	"tailscale.com/types/logger"
)

// NewTermuxFileSystemForRemote serves files as the Android app UID. Unlike the
// desktop Unix implementation it never invokes sudo/su or looks up OS users.
// The common implementation can also be exercised by host-side tests.
func NewTermuxFileSystemForRemote(logf logger.Logf) (drive.FileSystemForRemote, error) {
	return newTermuxFileSystemForRemote(logf, os.Geteuid())
}

func newTermuxFileSystemForRemote(logf logger.Logf, uid int) (*termuxFileSystemForRemote, error) {
	if uid <= 0 {
		return nil, errors.New("termux-taildrive: refusing to serve files as root")
	}
	if drive.AllowShareAs() {
		return nil, errors.New("termux-taildrive: user impersonation must be disabled")
	}
	fileServer, err := NewFileServer()
	if err != nil {
		return nil, fmt.Errorf("termux-taildrive: create file server: %w", err)
	}
	remote := NewFileSystemForRemote(logf)
	remote.SetFileServerAddr(fileServer.Addr())
	s := &termuxFileSystemForRemote{
		remote: remote,
		files:  fileServer,
		server: &http.Server{Handler: fileServer},
		done:   make(chan struct{}),
	}
	go func() {
		defer close(s.done)
		if err := s.server.Serve(fileServer.ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			remote.logf("termux-taildrive: file server stopped: %v", err)
		}
	}()
	remote.logf("termux-taildrive: serving as app UID %d", uid)
	return s, nil
}

type termuxFileSystemForRemote struct {
	remote *FileSystemForRemote
	files  *FileServer
	server *http.Server
	done   chan struct{}
	mu     sync.Mutex // serializes share updates and shutdown
	closed bool
}

var _ drive.FileSystemForRemote = (*termuxFileSystemForRemote)(nil)

// SetFileServerAddr deliberately ignores GUI file-server registration. This
// adapter owns its server; LocalAPI callers must not replace its token/address.
func (s *termuxFileSystemForRemote) SetFileServerAddr(string) {}

func (s *termuxFileSystemForRemote) SetShares(shares []*drive.Share) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	paths := make(map[string]string, len(shares))
	localShares := make([]*drive.Share, 0, len(shares))
	for _, share := range shares {
		local := *share
		local.As = "" // saved desktop usernames have no meaning on Android
		localShares = append(localShares, &local)
		paths[local.Name] = local.Path
	}
	// Both the actual files and the peer-facing routing must follow every
	// change, including restoration from state, rename, and removal.
	s.files.SetShares(paths)
	s.remote.SetShares(localShares)
}

func (s *termuxFileSystemForRemote) ServeHTTPWithPerms(perms drive.Permissions, w http.ResponseWriter, r *http.Request) {
	// Preserve upstream filtering and read-only enforcement on peer requests.
	s.remote.ServeHTTPWithPerms(perms, w, r)
}

func (s *termuxFileSystemForRemote) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	// Close active connections as well as the listener, including when Close
	// races the serving goroutine's startup. Do not log the secret token.
	err := s.server.Close()
	<-s.done
	return errors.Join(err, s.remote.Close())
}
