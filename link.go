package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"
)

// One private full-duplex link per project. The transport has no
// knowledge of Codex, the review protocol or either terminal's lifetime.
type packet struct {
	Kind string          `json:"kind"`
	ID   string          `json:"id,omitempty"`
	From string          `json:"from,omitempty"`
	To   string          `json:"to,omitempty"`
	Body json.RawMessage `json:"body,omitempty"`
}

type delivery struct {
	conn net.Conn
	packet
}

type link struct {
	locks    []*os.File
	listener net.Listener
	path     string
	events   chan delivery
}

func projectPrefix() string {
	return fmt.Sprintf("/tmp/codex-duo-v2-%d-", os.Getuid())
}

func projectDir(root string) string {
	key := sha256.Sum256([]byte(root))
	return fmt.Sprintf("%s%x", projectPrefix(), key[:12])
}

func openLink(cfg config) (*link, error) {
	return listenLink(projectDir(cfg.root), cfg.role, cfg.name)
}

func privateDir(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	return checkPrivateDir(dir)
}

func checkPrivateDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 || int(info.Sys().(*syscall.Stat_t).Uid) != os.Getuid() {
		return errors.New("unsafe rendezvous directory")
	}
	return nil
}

func listenLink(dir, role, name string) (*link, error) {
	if err := privateDir(dir); err != nil {
		return nil, err
	}
	p := &link{path: dir + "/link.sock", events: make(chan delivery)}
	for _, key := range []string{"name-" + name, role} {
		f, e := os.OpenFile(dir+"/"+key+".lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
		if e != nil {
			p.close()
			return nil, e
		}
		p.locks = append(p.locks, f)
		if syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
			p.close()
			return nil, fmt.Errorf("%s already registered in this project", key)
		}
	}
	if role == "master" {
		// Only the holder of master.lock can remove a stale socket.
		if st, e := os.Lstat(p.path); e == nil && st.Mode()&os.ModeSocket != 0 {
			_ = os.Remove(p.path)
		}
		var err error
		p.listener, err = net.Listen("unix", p.path)
		if err == nil {
			err = os.Chmod(p.path, 0600)
		}
		if err != nil {
			p.close()
			return nil, err
		}
	}
	return p, nil
}

func (p *link) close() {
	if p.listener != nil {
		p.listener.Close()
	}
	for _, f := range p.locks {
		f.Close()
	}
}

func (p *link) serve(ctx context.Context) {
	for ctx.Err() == nil {
		var c net.Conn
		var err error
		if p.listener != nil {
			c, err = p.listener.Accept()
			if err != nil {
				return
			}
		} else {
			c, err = (&net.Dialer{}).DialContext(ctx, "unix", p.path)
			if err != nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(250 * time.Millisecond):
					continue
				}
			}
		}
		if _, ok := peerIdentity(c); !ok {
			c.Close()
			if p.listener == nil {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
			}
			continue
		}
		stop := context.AfterFunc(ctx, func() { c.Close() })
		p.read(ctx, c)
		stop()
		c.Close()
	}
}

func (p *link) read(ctx context.Context, c net.Conn) {
	emit := func(m packet) bool {
		select {
		case p.events <- delivery{c, m}:
			return true
		case <-ctx.Done():
			return false
		}
	}
	if !emit(packet{Kind: "connected"}) {
		return
	}
	scan := bufio.NewScanner(c)
	scan.Buffer(nil, 4<<20)
	for scan.Scan() {
		var m packet
		if json.Unmarshal(scan.Bytes(), &m) != nil || m.Kind == "connected" || m.Kind == "disconnected" || !emit(m) {
			break
		}
	}
	emit(packet{Kind: "disconnected"})
}

func send(c net.Conn, m packet) error {
	if c == nil {
		return errors.New("peer offline")
	}
	if err := c.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	return json.NewEncoder(c).Encode(m)
}

// Compare the kernel's peer credentials and executable, never a packet-supplied PID.
func peerIdentity(c net.Conn) (int, bool) {
	uc, ok := c.(*net.UnixConn)
	if !ok {
		return 0, false
	}
	raw, err := uc.SyscallConn()
	if err != nil {
		return 0, false
	}
	var pid int
	var path string
	if raw.Control(func(fd uintptr) { pid, path = unixPeer(int(fd)) }) != nil || pid <= 0 {
		return 0, false
	}
	exe, err := os.Executable()
	if err != nil {
		return 0, false
	}
	a, err := os.Stat(exe)
	if err != nil {
		return 0, false
	}
	b, err := os.Stat(path)
	return pid, err == nil && os.SameFile(a, b)
}
