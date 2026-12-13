//go:build windows

package usn

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"runtime"
	"sync"
	"sync/atomic"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const pipeBufferSize = 256 * 1024

var procWaitNamedPipeW = windows.NewLazySystemDLL("kernel32.dll").NewProc("WaitNamedPipeW")

// PipeServer exposes a VolumeSource over a Windows Named Pipe using a
// privilege-separated DACL (SYSTEM + Administrators + Interactive Users).
type PipeServer struct {
	pipeName string
	source   VolumeSource

	mu      sync.Mutex
	started bool
	readyCh chan error
	closed  atomic.Bool
	stopEv  windows.Handle
	wg      sync.WaitGroup
}

// NewPipeServer constructs a Named Pipe server backed by source.
func NewPipeServer(pipeName string, source VolumeSource) *PipeServer {
	if pipeName == "" {
		pipeName = DefaultPipeName
	}
	if source == nil {
		source = NewNativeVolumeSource()
	}
	return &PipeServer{
		pipeName: pipeName,
		source:   source,
	}
}

// PipeName returns the Windows named pipe path hosted by this server.
func (s *PipeServer) PipeName() string {
	return s.pipeName
}

// ListenAndServe creates the named pipe security descriptor and accepts client
// connections until ctx is canceled or Close is called.
func (s *PipeServer) ListenAndServe(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.closed.Load() {
		s.mu.Unlock()
		return errors.New("usn: pipe server closed")
	}
	if s.started {
		s.mu.Unlock()
		return errors.New("usn: pipe server already running")
	}
	stopEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	s.stopEv = stopEv
	s.started = true
	s.mu.Unlock()

	defer func() {
		_ = s.Close()
		s.wg.Wait()
		_ = windows.CloseHandle(stopEv)
	}()

	stopWatch := make(chan struct{})
	defer close(stopWatch)
	go func() {
		select {
		case <-ctx.Done():
			_ = s.Close()
		case <-stopWatch:
		}
	}()

	sa, saErr := buildPipeSecurityAttributes()
	pipePathPtr, _ := windows.UTF16PtrFromString(s.pipeName)
	pipeMode := uint32(windows.PIPE_TYPE_BYTE | windows.PIPE_READMODE_BYTE | windows.PIPE_WAIT | windows.PIPE_REJECT_REMOTE_CLIENTS)

	ioEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ioEv)

	signaledReady := false
	for {
		if s.closed.Load() || ctx.Err() != nil {
			return nil
		}
		var secAttr *windows.SecurityAttributes
		if saErr == nil {
			secAttr = sa
		}
		h, cerr := windows.CreateNamedPipe(
			pipePathPtr,
			windows.PIPE_ACCESS_DUPLEX|windows.FILE_FLAG_OVERLAPPED,
			pipeMode,
			windows.PIPE_UNLIMITED_INSTANCES,
			pipeBufferSize,
			pipeBufferSize,
			0,
			secAttr,
		)
		runtime.KeepAlive(secAttr)
		runtime.KeepAlive(pipePathPtr)
		if cerr != nil {
			return fmt.Errorf("CreateNamedPipe(%s): %w", s.pipeName, cerr)
		}
		if !signaledReady {
			signaledReady = true
			s.mu.Lock()
			ch := s.readyCh
			s.readyCh = nil
			s.mu.Unlock()
			if ch != nil {
				select {
				case ch <- nil:
				default:
				}
			}
		}

		if err := acceptNamedPipe(h, ioEv, stopEv); err != nil {
			_ = windows.CloseHandle(h)
			if s.closed.Load() || ctx.Err() != nil {
				return nil
			}
			continue
		}

		s.wg.Add(1)
		go func(pipeH windows.Handle) {
			defer s.wg.Done()
			s.serveConn(ctx, pipeH)
		}(h)
	}
}

// Start launches ListenAndServe in a background goroutine after confirming the
// first pipe instance can be created.
func (s *PipeServer) Start(ctx context.Context) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ready := make(chan error, 1)
	s.mu.Lock()
	s.readyCh = ready
	s.mu.Unlock()
	go func() {
		err := s.ListenAndServe(ctx)
		select {
		case ready <- err:
		default:
		}
	}()
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()
	select {
	case err := <-ready:
		return err
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

// Close signals the accept loop and all active pipe connections to stop.
func (s *PipeServer) Close() error {
	if s.closed.Swap(true) {
		return nil
	}
	s.mu.Lock()
	ev := s.stopEv
	s.mu.Unlock()
	if ev != 0 {
		_ = windows.SetEvent(ev)
	}
	return nil
}

func buildPipeSecurityAttributes() (*windows.SecurityAttributes, error) {
	sddl := "D:(A;;GA;;;SY)(A;;GA;;;BA)(A;;GRGW;;;IU)"
	if tu, err := windows.GetCurrentProcessToken().GetTokenUser(); err == nil && tu != nil && tu.User.Sid != nil {
		sddl += fmt.Sprintf("(A;;GA;;;%s)", tu.User.Sid.String())
	}
	sd, err := windows.SecurityDescriptorFromString(sddl)
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{
		Length:             uint32(unsafe.Sizeof(windows.SecurityAttributes{})),
		SecurityDescriptor: sd,
		InheritHandle:      0,
	}, nil
}

func acceptNamedPipe(h, ioEv, stopEv windows.Handle) error {
	_ = windows.ResetEvent(ioEv)
	var ov windows.Overlapped
	ov.HEvent = ioEv
	err := windows.ConnectNamedPipe(h, &ov)
	if err == nil || err == windows.ERROR_PIPE_CONNECTED {
		return nil
	}
	if err != windows.ERROR_IO_PENDING {
		return err
	}
	ev, werr := windows.WaitForMultipleObjects([]windows.Handle{ioEv, stopEv}, false, windows.INFINITE)
	if werr != nil || ev != windows.WAIT_OBJECT_0 {
		_ = windows.CancelIoEx(h, &ov)
		var dummy uint32
		_ = windows.GetOverlappedResult(h, &ov, &dummy, true)
		return context.Canceled
	}
	var dummy uint32
	return windows.GetOverlappedResult(h, &ov, &dummy, false)
}

func (s *PipeServer) serveConn(parentCtx context.Context, pipeH windows.Handle) {
	conn, err := newOverlappedPipeConn(pipeH, s.stopEv)
	if err != nil {
		_ = windows.CloseHandle(pipeH)
		return
	}
	defer func() {
		_ = conn.Close()
	}()

	reqCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	br := bufio.NewReaderSize(conn, pipeBufferSize)
	bw := bufio.NewWriterSize(conn, pipeBufferSize)

	for {
		op, _, payload, rerr := readFrame(br)
		if rerr != nil {
			return
		}
		if err := s.handleRequest(reqCtx, bw, op, payload); err != nil {
			return
		}
	}
}

func (s *PipeServer) handleRequest(ctx context.Context, bw *bufio.Writer, op byte, payload []byte) error {
	switch op {
	case OpPing:
		info := PongInfo{
			Version:  ProtocolVersion,
			Elevated: windows.GetCurrentProcessToken().IsElevated(),
			PID:      uint32(os.Getpid()),
		}
		return writeFrame(bw, OpPong, 0, encodePongPayload(info))

	case OpListVolumes:
		vols, err := s.source.ListVolumes(ctx)
		if err != nil {
			return writeFrame(bw, OpError, 0, encodeErrorPayload(err))
		}
		return writeFrame(bw, OpVolumeList, 0, encodeVolumeList(vols))

	case OpEnumVolume:
		if len(payload) < 1 {
			return writeFrame(bw, OpError, 0, encodeErrorPayload(errors.New("usn: missing drive letter")))
		}
		letter := normalizeDriveLetter(payload[0])
		vol, err := s.source.EnumVolume(ctx, letter, func(batch []Record) error {
			if len(batch) == 0 {
				return nil
			}
			return writeFrame(bw, OpRecordBatch, 0, encodeRecordBatch(batch))
		})
		if err != nil {
			return writeFrame(bw, OpError, 0, encodeErrorPayload(err))
		}
		return writeFrame(bw, OpEnumDone, 0, appendVolumeInfo(nil, vol))

	case OpReadUSN:
		letter, jrnID, startUsn, err := decodeReadUSNReq(payload)
		if err != nil {
			return writeFrame(bw, OpError, 0, encodeErrorPayload(err))
		}
		nextUsn, err := s.source.ReadUSN(ctx, letter, jrnID, startUsn, func(batch []USNEvent) error {
			if len(batch) == 0 {
				return nil
			}
			return writeFrame(bw, OpUSNBatch, 0, encodeUSNBatch(batch))
		})
		if err != nil {
			return writeFrame(bw, OpError, 0, encodeErrorPayload(err))
		}
		var out [8]byte
		binaryPutUint64(out[:], uint64(nextUsn))
		return writeFrame(bw, OpUSNDone, 0, out[:])

	default:
		return writeFrame(bw, OpError, 0, encodeErrorPayload(fmt.Errorf("usn: unknown op %d", op)))
	}
}

func binaryPutUint64(b []byte, v uint64) {
	b[0] = byte(v)
	b[1] = byte(v >> 8)
	b[2] = byte(v >> 16)
	b[3] = byte(v >> 24)
	b[4] = byte(v >> 32)
	b[5] = byte(v >> 40)
	b[6] = byte(v >> 48)
	b[7] = byte(v >> 56)
}

func binaryUint64(b []byte) uint64 {
	return uint64(b[0]) | uint64(b[1])<<8 | uint64(b[2])<<16 | uint64(b[3])<<24 |
		uint64(b[4])<<32 | uint64(b[5])<<40 | uint64(b[6])<<48 | uint64(b[7])<<56
}

// PipeClient connects to a PipeServer and implements VolumeSource over IPC.
type PipeClient struct {
	pipeName string
}

// NewPipeClient creates a Named Pipe IPC client targeting pipeName.
func NewPipeClient(pipeName string) *PipeClient {
	if pipeName == "" {
		pipeName = DefaultPipeName
	}
	return &PipeClient{pipeName: pipeName}
}

// PipeName returns the target named pipe path.
func (c *PipeClient) PipeName() string {
	return c.pipeName
}

func (c *PipeClient) dial(ctx context.Context) (*overlappedPipeConn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	pipePtr, _ := windows.UTF16PtrFromString(c.pipeName)
	deadline, hasDeadline := ctx.Deadline()
	if !hasDeadline {
		deadline = time.Now().Add(2 * time.Second)
	}

	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		h, err := windows.CreateFile(
			pipePtr,
			windows.GENERIC_READ|windows.GENERIC_WRITE,
			0,
			nil,
			windows.OPEN_EXISTING,
			windows.FILE_FLAG_OVERLAPPED,
			0,
		)
		runtime.KeepAlive(pipePtr)
		if err == nil {
			stopEv, evErr := windows.CreateEvent(nil, 1, 0, nil)
			if evErr != nil {
				_ = windows.CloseHandle(h)
				return nil, evErr
			}
			conn, cerr := newOverlappedPipeConn(h, stopEv)
			if cerr != nil {
				_ = windows.CloseHandle(stopEv)
				_ = windows.CloseHandle(h)
				return nil, cerr
			}
			conn.ownStopEv = true
			return conn, nil
		}
		if errors.Is(err, windows.ERROR_PIPE_BUSY) && time.Now().Before(deadline) {
			remMs := uint32(time.Until(deadline).Milliseconds())
			if remMs > 200 {
				remMs = 200
			}
			if remMs == 0 {
				remMs = 1
			}
			_, _, _ = procWaitNamedPipeW.Call(uintptr(unsafe.Pointer(pipePtr)), uintptr(remMs))
			runtime.KeepAlive(pipePtr)
			continue
		}
		return nil, fmt.Errorf("connect pipe %s: %w", c.pipeName, err)
	}
}

func (c *PipeClient) withConn(ctx context.Context, fn func(br *bufio.Reader, bw *bufio.Writer) error) error {
	conn, err := c.dial(ctx)
	if err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-done:
		}
	}()
	defer func() {
		close(done)
		_ = conn.Close()
	}()

	br := bufio.NewReaderSize(conn, pipeBufferSize)
	bw := bufio.NewWriterSize(conn, pipeBufferSize)
	return fn(br, bw)
}

// Ping verifies server responsiveness and reports its privilege level.
func (c *PipeClient) Ping(ctx context.Context) (PongInfo, error) {
	var out PongInfo
	err := c.withConn(ctx, func(br *bufio.Reader, bw *bufio.Writer) error {
		if err := writeFrame(bw, OpPing, 0, nil); err != nil {
			return err
		}
		op, _, payload, err := readFrame(br)
		if err != nil {
			return err
		}
		if op == OpError {
			return decodeErrorPayload(payload)
		}
		if op != OpPong {
			return fmt.Errorf("usn: unexpected ping reply op %d", op)
		}
		var perr error
		out, perr = decodePongPayload(payload)
		return perr
	})
	return out, err
}

// ListVolumes lists fixed NTFS volumes exposed by the pipe server.
func (c *PipeClient) ListVolumes(ctx context.Context) ([]VolumeInfo, error) {
	var vols []VolumeInfo
	err := c.withConn(ctx, func(br *bufio.Reader, bw *bufio.Writer) error {
		if err := writeFrame(bw, OpListVolumes, 0, nil); err != nil {
			return err
		}
		op, _, payload, err := readFrame(br)
		if err != nil {
			return err
		}
		if op == OpError {
			return decodeErrorPayload(payload)
		}
		if op != OpVolumeList {
			return fmt.Errorf("usn: unexpected list-volumes op %d", op)
		}
		var derr error
		vols, derr = decodeVolumeList(payload)
		return derr
	})
	return vols, err
}

// EnumVolume streams full MFT records for letter from the pipe server.
func (c *PipeClient) EnumVolume(ctx context.Context, letter byte, onBatch func([]Record) error) (VolumeInfo, error) {
	var vol VolumeInfo
	err := c.withConn(ctx, func(br *bufio.Reader, bw *bufio.Writer) error {
		if err := writeFrame(bw, OpEnumVolume, 0, []byte{normalizeDriveLetter(letter)}); err != nil {
			return err
		}
		for {
			op, _, payload, err := readFrame(br)
			if err != nil {
				return err
			}
			switch op {
			case OpRecordBatch:
				recs, derr := decodeRecordBatch(payload)
				if derr != nil {
					return derr
				}
				if onBatch != nil && len(recs) > 0 {
					if err := onBatch(recs); err != nil {
						return err
					}
				}
			case OpEnumDone:
				v, _, derr := decodeVolumeInfo(payload)
				if derr != nil {
					return derr
				}
				vol = v
				return nil
			case OpError:
				return decodeErrorPayload(payload)
			default:
				return fmt.Errorf("usn: unexpected enum op %d", op)
			}
		}
	})
	return vol, err
}

// ReadUSN reads incremental USN journal events since startUsn from the pipe server.
func (c *PipeClient) ReadUSN(ctx context.Context, letter byte, journalID uint64, startUsn int64, onBatch func([]USNEvent) error) (int64, error) {
	nextUsn := startUsn
	err := c.withConn(ctx, func(br *bufio.Reader, bw *bufio.Writer) error {
		if err := writeFrame(bw, OpReadUSN, 0, encodeReadUSNReq(normalizeDriveLetter(letter), journalID, startUsn)); err != nil {
			return err
		}
		for {
			op, _, payload, err := readFrame(br)
			if err != nil {
				return err
			}
			switch op {
			case OpUSNBatch:
				evs, derr := decodeUSNBatch(payload)
				if derr != nil {
					return derr
				}
				if onBatch != nil && len(evs) > 0 {
					if err := onBatch(evs); err != nil {
						return err
					}
				}
			case OpUSNDone:
				if len(payload) < 8 {
					return errors.New("usn: short usn-done payload")
				}
				nextUsn = int64(binaryUint64(payload[:8]))
				return nil
			case OpError:
				return decodeErrorPayload(payload)
			default:
				return fmt.Errorf("usn: unexpected read-usn op %d", op)
			}
		}
	})
	return nextUsn, err
}

type overlappedPipeConn struct {
	h         windows.Handle
	readEv    windows.Handle
	writeEv   windows.Handle
	stopEv    windows.Handle
	ownStopEv bool

	readMu  sync.Mutex
	writeMu sync.Mutex
	closed  atomic.Bool
}

func newOverlappedPipeConn(h, stopEv windows.Handle) (*overlappedPipeConn, error) {
	rEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return nil, err
	}
	wEv, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		_ = windows.CloseHandle(rEv)
		return nil, err
	}
	return &overlappedPipeConn{
		h:       h,
		readEv:  rEv,
		writeEv: wEv,
		stopEv:  stopEv,
	}, nil
}

func (c *overlappedPipeConn) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.readMu.Lock()
	defer c.readMu.Unlock()
	if c.closed.Load() {
		return 0, io.EOF
	}
	_ = windows.ResetEvent(c.readEv)
	var ov windows.Overlapped
	ov.HEvent = c.readEv
	var n uint32
	err := windows.ReadFile(c.h, p, &n, &ov)
	if err == nil {
		if n == 0 {
			return 0, io.EOF
		}
		return int(n), nil
	}
	if err == windows.ERROR_BROKEN_PIPE || err == windows.ERROR_HANDLE_EOF {
		return 0, io.EOF
	}
	if err != windows.ERROR_IO_PENDING {
		return 0, err
	}
	ev, werr := windows.WaitForMultipleObjects([]windows.Handle{c.readEv, c.stopEv}, false, windows.INFINITE)
	if werr != nil || ev != windows.WAIT_OBJECT_0 {
		_ = windows.CancelIoEx(c.h, &ov)
		_ = windows.GetOverlappedResult(c.h, &ov, &n, true)
		return 0, io.EOF
	}
	if gerr := windows.GetOverlappedResult(c.h, &ov, &n, false); gerr != nil {
		if gerr == windows.ERROR_BROKEN_PIPE || gerr == windows.ERROR_HANDLE_EOF {
			return 0, io.EOF
		}
		return 0, gerr
	}
	if n == 0 {
		return 0, io.EOF
	}
	return int(n), nil
}

func (c *overlappedPipeConn) Write(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	written := 0
	for written < len(p) {
		if c.closed.Load() {
			return written, io.ErrClosedPipe
		}
		_ = windows.ResetEvent(c.writeEv)
		var ov windows.Overlapped
		ov.HEvent = c.writeEv
		var n uint32
		err := windows.WriteFile(c.h, p[written:], &n, &ov)
		if err == nil {
			written += int(n)
			continue
		}
		if err != windows.ERROR_IO_PENDING {
			return written, err
		}
		ev, werr := windows.WaitForMultipleObjects([]windows.Handle{c.writeEv, c.stopEv}, false, windows.INFINITE)
		if werr != nil || ev != windows.WAIT_OBJECT_0 {
			_ = windows.CancelIoEx(c.h, &ov)
			_ = windows.GetOverlappedResult(c.h, &ov, &n, true)
			return written, io.ErrClosedPipe
		}
		if gerr := windows.GetOverlappedResult(c.h, &ov, &n, false); gerr != nil {
			return written, gerr
		}
		written += int(n)
	}
	return written, nil
}

func (c *overlappedPipeConn) Close() error {
	if c.closed.Swap(true) {
		return nil
	}
	if c.ownStopEv && c.stopEv != 0 {
		_ = windows.SetEvent(c.stopEv)
	}
	_ = windows.CancelIoEx(c.h, nil)
	c.readMu.Lock()
	c.writeMu.Lock()
	_ = windows.CloseHandle(c.h)
	_ = windows.CloseHandle(c.readEv)
	_ = windows.CloseHandle(c.writeEv)
	if c.ownStopEv && c.stopEv != 0 {
		_ = windows.CloseHandle(c.stopEv)
	}
	c.writeMu.Unlock()
	c.readMu.Unlock()
	return nil
}
