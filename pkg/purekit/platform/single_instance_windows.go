//go:build windows

package platform

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

var procAllowSetForegroundWindow = user32.NewProc("AllowSetForegroundWindow")

const (
	asfwAny                  = ^uintptr(0)
	singleInstanceIOTimeout  = 3 * time.Second
	singleInstanceMaxPayload = 1 << 20
)

type singleInstanceIPCMessage struct {
	Args []string `json:"args"`
}

// SingleInstanceLock coordinates single-instance execution on Windows using
// newline-delimited JSON and an explicit "OK\n" acknowledgment over AF_UNIX
// sockets so half-close EOF timing never drops forwarded commands.
type SingleInstanceLock struct {
	ln       net.Listener
	path     string
	sockInfo os.FileInfo

	closeOnce sync.Once
	closed    chan struct{}

	mu         sync.Mutex
	handler    func([]string)
	pending    [][]string
	dispatchMu sync.Mutex
}

func singleInstanceSocketPath(appName string) string {
	sum := sha256.Sum256([]byte(appName))
	file := fmt.Sprintf("pureutils-ipc-%d-%s.sock", os.Getuid(), hex.EncodeToString(sum[:4]))
	for _, dir := range []string{os.TempDir(), os.Getenv("TEMP"), os.Getenv("TMP")} {
		dir = strings.TrimSpace(dir)
		if dir == "" {
			continue
		}
		cand := filepath.Join(dir, file)
		if len(cand) < 100 {
			return cand
		}
	}
	return filepath.Join(os.TempDir(), file)
}

func writeAllBytes(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		data = data[n:]
	}
	return nil
}

func dialAndForwardSingleInstance(sockPath string, args []string) bool {
	conn, err := net.DialTimeout("unix", sockPath, time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()

	// Transfer foreground activation rights to the resident primary instance.
	procAllowSetForegroundWindow.Call(asfwAny)
	_ = conn.SetDeadline(time.Now().Add(singleInstanceIOTimeout))

	msgBytes, err := json.Marshal(singleInstanceIPCMessage{Args: args})
	if err != nil {
		return false
	}
	msgBytes = append(msgBytes, '\n')
	if err := writeAllBytes(conn, msgBytes); err != nil {
		return false
	}

	br := bufio.NewReader(io.LimitReader(conn, 1024))
	ack, err := br.ReadString('\n')
	return err == nil && strings.TrimSpace(ack) == "OK"
}

// AcquireSingleInstanceLock acquires the named single-instance lock for appName.
// When another instance already owns the lock, args are reliably forwarded with
// explicit "OK\n" acknowledgment and (nil, false, nil) is returned.
func AcquireSingleInstanceLock(appName string, args []string) (*SingleInstanceLock, bool, error) {
	return acquireSingleInstanceLockAt(singleInstanceSocketPath(appName), args)
}

func acquireSingleInstanceLockAt(sockPath string, args []string) (*SingleInstanceLock, bool, error) {
	for attempt := 0; attempt < 5; attempt++ {
		if dialAndForwardSingleInstance(sockPath, args) {
			return nil, false, nil
		}
		_ = os.Remove(sockPath)
		ln, err := net.Listen("unix", sockPath)
		if err == nil {
			if ul, ok := ln.(*net.UnixListener); ok {
				ul.SetUnlinkOnClose(false)
			}
			info, _ := os.Stat(sockPath)
			lock := &SingleInstanceLock{
				ln:       ln,
				path:     sockPath,
				sockInfo: info,
				closed:   make(chan struct{}),
			}
			go lock.acceptLoop()
			return lock, true, nil
		}
		if !errors.Is(err, syscall.EADDRINUSE) && !errors.Is(err, syscall.Errno(10048)) {
			return nil, true, err
		}
		time.Sleep(time.Duration(attempt+1) * 20 * time.Millisecond)
	}
	return nil, true, errors.New("single instance lock exhausted retries")
}

// ForwardSingleInstanceArgs forwards args to a running primary instance for appName.
func ForwardSingleInstanceArgs(appName string, args []string) bool {
	return dialAndForwardSingleInstance(singleInstanceSocketPath(appName), args)
}

// SetHandler registers fn to receive forwarded argument slices from secondary launches
// and immediately flushes any arguments buffered before SetHandler was called.
func (l *SingleInstanceLock) SetHandler(fn func([]string)) {
	if l == nil {
		return
	}
	l.dispatchMu.Lock()
	defer l.dispatchMu.Unlock()

	l.mu.Lock()
	l.handler = fn
	pending := l.pending
	l.pending = nil
	l.mu.Unlock()

	if fn == nil {
		return
	}
	for _, args := range pending {
		fn(args)
	}
}

// Close releases the single-instance listener and removes its socket file if unchanged.
func (l *SingleInstanceLock) Close() {
	if l == nil {
		return
	}
	l.closeOnce.Do(func() {
		close(l.closed)
		if l.ln != nil {
			_ = l.ln.Close()
		}
		if l.path != "" && l.sockInfo != nil {
			if cur, err := os.Stat(l.path); err == nil && os.SameFile(cur, l.sockInfo) {
				_ = os.Remove(l.path)
			}
		}
	})
}

func (l *SingleInstanceLock) acceptLoop() {
	for {
		conn, err := l.ln.Accept()
		if err != nil {
			return
		}
		go l.handleConn(conn)
	}
}

func (l *SingleInstanceLock) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(singleInstanceIOTimeout))

	r := bufio.NewReader(io.LimitReader(conn, singleInstanceMaxPayload))
	line, err := r.ReadBytes('\n')
	if err != nil && len(line) == 0 {
		return
	}
	line = bytes.TrimSpace(line)
	if len(line) == 0 {
		return
	}
	var msg singleInstanceIPCMessage
	if err := json.Unmarshal(line, &msg); err != nil {
		return
	}
	l.dispatch(msg.Args)
	_ = writeAllBytes(conn, []byte("OK\n"))
}

func (l *SingleInstanceLock) dispatch(args []string) {
	copied := append([]string(nil), args...)

	l.dispatchMu.Lock()
	defer l.dispatchMu.Unlock()

	l.mu.Lock()
	fn := l.handler
	if fn == nil {
		l.pending = append(l.pending, copied)
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()

	fn(copied)
}
