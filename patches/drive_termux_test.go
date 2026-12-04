// SPDX-License-Identifier: BSD-3-Clause

//go:build ts_termux && !ts_omit_drive

package driveimpl

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"tailscale.com/drive"
)

func init() {
	// Termux may duplicate the executable in argv[1]. The daemon has the
	// fix_args_android.go workaround; test binaries need the same treatment
	// so testing's -test.run and -test.timeout flags are actually parsed.
	if runtime.GOOS == "android" && len(os.Args) > 1 && os.Args[1] == os.Args[0] {
		os.Args = append(os.Args[:1], os.Args[2:]...)
	}
}

func newTermuxTestFS(t *testing.T) *termuxFileSystemForRemote {
	t.Helper()
	// Upstream drive_test.go disables impersonation for host-side tests.
	// Inject an app UID so these tests also run in root-owned CI containers.
	s, err := newTermuxFileSystemForRemote(t.Logf, 10001)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return s
}

func termuxRequest(s *termuxFileSystemForRemote, method, path, body string, perms drive.Permissions) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, "http://taildrive"+path, strings.NewReader(body))
	w := httptest.NewRecorder()
	s.ServeHTTPWithPerms(perms, w, r)
	return w
}

func TestTermuxShareLifecycleAndPermissions(t *testing.T) {
	s := newTermuxTestFS(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "hello.txt"), []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	share := &drive.Share{Name: "docs", Path: dir, As: "old-desktop-user"}
	s.SetShares([]*drive.Share{share})
	if share.As != "old-desktop-user" {
		t.Fatal("modified caller's saved share")
	}
	rw := drive.Permissions{"*": drive.PermissionReadWrite}
	ro := drive.Permissions{"docs": drive.PermissionReadOnly}
	for _, tt := range []struct {
		name, method, path, body string
		perms                    drive.Permissions
		want                     int
	}{
		{"read", "GET", "/docs/hello.txt", "", ro, http.StatusOK},
		{"unauthorized read", "GET", "/docs/hello.txt", "", nil, http.StatusNotFound},
		{"read only write", "PUT", "/docs/denied.txt", "denied", ro, http.StatusForbidden},
		{"unauthorized write", "PUT", "/docs/denied.txt", "denied", nil, http.StatusNotFound},
		{"write", "PUT", "/docs/new.txt", "new content", rw, http.StatusCreated},
		{"read new file", "GET", "/docs/new.txt", "", rw, http.StatusOK},
		{"delete", "DELETE", "/docs/new.txt", "", rw, http.StatusNoContent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := termuxRequest(s, tt.method, tt.path, tt.body, tt.perms)
			if w.Code != tt.want {
				t.Fatalf("status = %d, want %d: %s", w.Code, tt.want, w.Body.String())
			}
		})
	}
	if _, err := os.Stat(filepath.Join(dir, "denied.txt")); !os.IsNotExist(err) {
		t.Fatalf("denied write reached filesystem: %v", err)
	}
	replacement := t.TempDir()
	if err := os.WriteFile(filepath.Join(replacement, "hello.txt"), []byte("replacement"), 0600); err != nil {
		t.Fatal(err)
	}
	s.SetShares([]*drive.Share{{Name: "docs", Path: replacement}})
	if w := termuxRequest(s, "GET", "/docs/hello.txt", "", ro); w.Code != http.StatusOK || w.Body.String() != "replacement" {
		t.Fatalf("updated path: %d %s", w.Code, w.Body.String())
	}
	// Renaming and removal must update the actual file server, too.
	s.SetShares([]*drive.Share{{Name: "renamed", Path: dir}})
	if w := termuxRequest(s, "GET", "/docs/hello.txt", "", rw); w.Code != http.StatusNotFound {
		t.Fatalf("old share still accessible: %d", w.Code)
	}
	if w := termuxRequest(s, "GET", "/renamed/hello.txt", "", rw); w.Code != http.StatusOK || w.Body.String() != "hello" {
		t.Fatalf("renamed share: %d %s", w.Code, w.Body.String())
	}
	s.SetShares(nil)
	if w := termuxRequest(s, "GET", "/renamed/hello.txt", "", rw); w.Code != http.StatusNotFound {
		t.Fatalf("removed share still accessible: %d", w.Code)
	}
	// A newly created adapter restores saved shares through the same method.
	restored := newTermuxTestFS(t)
	restored.SetShares([]*drive.Share{share})
	if w := termuxRequest(restored, "GET", "/docs/hello.txt", "", ro); w.Code != http.StatusOK {
		t.Fatalf("restored share: %d %s", w.Code, w.Body.String())
	}
}

func TestTermuxFileServerTokenAndClose(t *testing.T) {
	s := newTermuxTestFS(t)
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	s.SetShares([]*drive.Share{{Name: "docs", Path: dir}})
	parts := strings.SplitN(s.files.Addr(), "|", 2)
	transport := &http.Transport{}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 3 * time.Second}
	for _, tt := range []struct {
		token string
		want  int
	}{{"wrong-token", http.StatusForbidden}, {parts[0], http.StatusOK}} {
		res, err := client.Get("http://" + parts[1] + "/" + tt.token + "/docs/file.txt")
		if err != nil {
			t.Fatal(err)
		}
		io.Copy(io.Discard, res.Body)
		res.Body.Close()
		if res.StatusCode != tt.want {
			t.Fatalf("token request status = %d, want %d", res.StatusCode, tt.want)
		}
	}
	// LocalAPI file-server registration must not redirect the owned server.
	s.SetFileServerAddr("attacker|127.0.0.1:1")
	if w := termuxRequest(s, "GET", "/docs/file.txt", "", drive.Permissions{"*": drive.PermissionReadOnly}); w.Code != http.StatusOK {
		t.Fatalf("file server address was replaced: %d", w.Code)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal("second close:", err)
	}
	s.SetShares([]*drive.Share{{Name: "docs", Path: dir}})
	conn, err := net.DialTimeout("tcp", parts[1], time.Second)
	if err == nil {
		conn.Close()
		t.Fatal("closed file server still accepts connections")
	}
}

func TestTermuxRejectsRoot(t *testing.T) {
	if s, err := newTermuxFileSystemForRemote(t.Logf, 0); err == nil {
		s.Close()
		t.Fatal("root file server accepted")
	}
}

func TestTermuxAndroidAppIdentity(t *testing.T) {
	if runtime.GOOS != "android" {
		t.Skip("requires the Android app sandbox")
	}
	// Unlike the host fixtures, exercise the production constructor, real
	// effective UID, and Android policy without upstream's test override.
	previous := drive.DisallowShareAs
	drive.DisallowShareAs = false
	defer func() { drive.DisallowShareAs = previous }()
	fs, err := NewTermuxFileSystemForRemote(t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	defer fs.Close()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "identity.txt"), []byte("app sandbox"), 0600); err != nil {
		t.Fatal(err)
	}
	fs.SetShares([]*drive.Share{{Name: "device", Path: dir}})
	r := httptest.NewRequest("GET", "http://taildrive/device/identity.txt", nil)
	w := httptest.NewRecorder()
	fs.ServeHTTPWithPerms(drive.Permissions{"device": drive.PermissionReadOnly}, w, r)
	if w.Code != http.StatusOK || w.Body.String() != "app sandbox" {
		t.Fatalf("app UID %d: %d %s", os.Geteuid(), w.Code, w.Body.String())
	}
}

func TestTermuxCloseDuringStartup(t *testing.T) {
	for range 20 {
		s := newTermuxTestFS(t)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTermuxConcurrentUpdatesAndClose(t *testing.T) {
	s := newTermuxTestFS(t)
	dir := t.TempDir()
	shares := []*drive.Share{{Name: "docs", Path: dir}}
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			for range 20 {
				s.SetShares(shares)
				termuxRequest(s, "PROPFIND", "/docs/", "", drive.Permissions{"*": drive.PermissionReadOnly})
				s.SetShares(nil)
			}
		})
	}
	wg.Go(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	wg.Wait()
}
