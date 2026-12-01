package usn

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"time"
)

const (
	// ProtocolVersion identifies the binary pipe framing format.
	ProtocolVersion uint16 = 1

	// DefaultPipeName is the Named Pipe hosted by the PureUtilsUSN Windows Service.
	DefaultPipeName = `\\.\pipe\PureUtilsUSN.v1`

	maxFramePayload = 32 << 20 // 32 MiB hard guard against malformed frames
	headerSize      = 8
)

// Pipe wire opcodes.
const (
	OpPing        byte = 1
	OpPong        byte = 2
	OpListVolumes byte = 3
	OpVolumeList  byte = 4
	OpEnumVolume  byte = 5
	OpRecordBatch byte = 6
	OpEnumDone    byte = 7
	OpReadUSN     byte = 8
	OpUSNBatch    byte = 9
	OpUSNDone     byte = 10
	OpError       byte = 255
)

// Wire error codes returned inside OpError frames.
const (
	ErrCodeOK               uint32 = 0
	ErrCodeAccessDenied     uint32 = 1
	ErrCodeJournalNotActive uint32 = 2
	ErrCodeJournalWrapped   uint32 = 3
	ErrCodeVolumeNotFound   uint32 = 4
	ErrCodeInternal         uint32 = 5
)

var (
	// ErrJournalNotActive indicates the target NTFS volume has no active USN Change Journal.
	ErrJournalNotActive = errors.New("usn: journal is not active on volume")
	// ErrJournalWrapped indicates NextUsn fell behind the volume's oldest valid USN record.
	ErrJournalWrapped = errors.New("usn: journal wrapped or deleted; full rescan required")
	// ErrAccessDenied indicates volume metadata access requires elevated/service privileges.
	ErrAccessDenied = errors.New("usn: access denied reading NTFS volume")
	// ErrVolumeNotFound indicates the requested NTFS drive letter does not exist or is not NTFS.
	ErrVolumeNotFound = errors.New("usn: NTFS volume not found")
)

// RemoteError represents a structured error sent over the USN IPC pipe.
type RemoteError struct {
	Code    uint32
	Message string
}

func (e *RemoteError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return fmt.Sprintf("usn: remote error code %d", e.Code)
}

func (e *RemoteError) Unwrap() error {
	switch e.Code {
	case ErrCodeAccessDenied:
		return ErrAccessDenied
	case ErrCodeJournalNotActive:
		return ErrJournalNotActive
	case ErrCodeJournalWrapped:
		return ErrJournalWrapped
	case ErrCodeVolumeNotFound:
		return ErrVolumeNotFound
	default:
		return nil
	}
}

// PongInfo describes service liveness and privilege status.
type PongInfo struct {
	Version  uint16
	Elevated bool
	PID      uint32
}

// VolumeInfo describes one NTFS volume and its USN Change Journal cursor.
type VolumeInfo struct {
	Letter    byte // uppercase ASCII drive letter, e.g. 'C'
	Label     string
	Serial    uint32
	JournalID uint64
	FirstUsn  int64
	NextUsn   int64
	RootFRN   uint64
}

// Record represents a single file or directory discovered during MFT enumeration.
type Record struct {
	FRN       uint64
	ParentFRN uint64
	Attrs     uint32
	Name      string
}

// USNEvent represents a single incremental USN Change Journal mutation record.
type USNEvent struct {
	FRN       uint64
	ParentFRN uint64
	Attrs     uint32
	Reason    uint32
	Usn       int64
	Name      string
}

// Frame header layout:
//
//	[0]     op byte
//	[1]     flags byte
//	[2..3]  reserved uint16 LE
//	[4..7]  payloadLen uint32 LE
func writeFrame(w io.Writer, op byte, flags byte, payload []byte) error {
	var hdr [headerSize]byte
	hdr[0] = op
	hdr[1] = flags
	binary.LittleEndian.PutUint16(hdr[2:4], ProtocolVersion)
	binary.LittleEndian.PutUint32(hdr[4:8], uint32(len(payload)))
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(payload) > 0 {
		if _, err := w.Write(payload); err != nil {
			return err
		}
	}
	if bw, ok := w.(*bufio.Writer); ok {
		return bw.Flush()
	}
	return nil
}

func readFrame(r io.Reader) (op byte, flags byte, payload []byte, err error) {
	var hdr [headerSize]byte
	if _, err = io.ReadFull(r, hdr[:]); err != nil {
		return 0, 0, nil, err
	}
	op = hdr[0]
	flags = hdr[1]
	n := binary.LittleEndian.Uint32(hdr[4:8])
	if n > maxFramePayload {
		return 0, 0, nil, fmt.Errorf("usn: frame payload too large (%d bytes)", n)
	}
	if n == 0 {
		return op, flags, nil, nil
	}
	payload = make([]byte, n)
	if _, err = io.ReadFull(r, payload); err != nil {
		return 0, 0, nil, err
	}
	return op, flags, payload, nil
}

func encodeErrorPayload(err error) []byte {
	code := errorCodeOf(err)
	msg := err.Error()
	if len(msg) > 4096 {
		msg = msg[:4096]
	}
	buf := make([]byte, 6+len(msg))
	binary.LittleEndian.PutUint32(buf[0:4], code)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(len(msg)))
	copy(buf[6:], msg)
	return buf
}

func decodeErrorPayload(b []byte) error {
	if len(b) < 6 {
		return &RemoteError{Code: ErrCodeInternal, Message: "malformed error payload"}
	}
	code := binary.LittleEndian.Uint32(b[0:4])
	n := int(binary.LittleEndian.Uint16(b[4:6]))
	if 6+n > len(b) {
		n = len(b) - 6
	}
	return &RemoteError{Code: code, Message: string(b[6 : 6+n])}
}

func errorCodeOf(err error) uint32 {
	switch {
	case errors.Is(err, ErrAccessDenied):
		return ErrCodeAccessDenied
	case errors.Is(err, ErrJournalNotActive):
		return ErrCodeJournalNotActive
	case errors.Is(err, ErrJournalWrapped):
		return ErrCodeJournalWrapped
	case errors.Is(err, ErrVolumeNotFound):
		return ErrCodeVolumeNotFound
	default:
		return ErrCodeInternal
	}
}

func encodePongPayload(p PongInfo) []byte {
	buf := make([]byte, 7)
	binary.LittleEndian.PutUint16(buf[0:2], p.Version)
	if p.Elevated {
		buf[2] = 1
	}
	binary.LittleEndian.PutUint32(buf[3:7], p.PID)
	return buf
}

func decodePongPayload(b []byte) (PongInfo, error) {
	if len(b) < 7 {
		return PongInfo{}, errors.New("usn: short pong payload")
	}
	return PongInfo{
		Version:  binary.LittleEndian.Uint16(b[0:2]),
		Elevated: b[2] != 0,
		PID:      binary.LittleEndian.Uint32(b[3:7]),
	}, nil
}

func appendVolumeInfo(dst []byte, v VolumeInfo) []byte {
	label := v.Label
	if len(label) > 255 {
		label = label[:255]
	}
	start := len(dst)
	dst = append(dst, make([]byte, 39+len(label))...)
	dst[start] = v.Letter
	binary.LittleEndian.PutUint32(dst[start+1:start+5], v.Serial)
	binary.LittleEndian.PutUint64(dst[start+5:start+13], v.JournalID)
	binary.LittleEndian.PutUint64(dst[start+13:start+21], uint64(v.FirstUsn))
	binary.LittleEndian.PutUint64(dst[start+21:start+29], uint64(v.NextUsn))
	binary.LittleEndian.PutUint64(dst[start+29:start+37], v.RootFRN)
	binary.LittleEndian.PutUint16(dst[start+37:start+39], uint16(len(label)))
	copy(dst[start+39:], label)
	return dst
}

func decodeVolumeInfo(b []byte) (VolumeInfo, int, error) {
	if len(b) < 39 {
		return VolumeInfo{}, 0, errors.New("usn: short volume info")
	}
	ln := int(binary.LittleEndian.Uint16(b[37:39]))
	if 39+ln > len(b) {
		return VolumeInfo{}, 0, errors.New("usn: truncated volume label")
	}
	v := VolumeInfo{
		Letter:    b[0],
		Serial:    binary.LittleEndian.Uint32(b[1:5]),
		JournalID: binary.LittleEndian.Uint64(b[5:13]),
		FirstUsn:  int64(binary.LittleEndian.Uint64(b[13:21])),
		NextUsn:   int64(binary.LittleEndian.Uint64(b[21:29])),
		RootFRN:   binary.LittleEndian.Uint64(b[29:37]),
		Label:     string(b[39 : 39+ln]),
	}
	return v, 39 + ln, nil
}

func encodeVolumeList(vols []VolumeInfo) []byte {
	buf := make([]byte, 4, 4+len(vols)*48)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(vols)))
	for _, v := range vols {
		buf = appendVolumeInfo(buf, v)
	}
	return buf
}

func decodeVolumeList(b []byte) ([]VolumeInfo, error) {
	if len(b) < 4 {
		return nil, errors.New("usn: short volume list")
	}
	cnt := int(binary.LittleEndian.Uint32(b[0:4]))
	pos := 4
	out := make([]VolumeInfo, 0, cnt)
	for i := 0; i < cnt; i++ {
		v, n, err := decodeVolumeInfo(b[pos:])
		if err != nil {
			return nil, err
		}
		out = append(out, v)
		pos += n
	}
	return out, nil
}

func encodeRecordBatch(recs []Record) []byte {
	buf := make([]byte, 4, 4+len(recs)*40)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(recs)))
	for _, r := range recs {
		name := r.Name
		if len(name) > 65535 {
			name = name[:65535]
		}
		off := len(buf)
		buf = append(buf, make([]byte, 22+len(name))...)
		binary.LittleEndian.PutUint64(buf[off:off+8], r.FRN)
		binary.LittleEndian.PutUint64(buf[off+8:off+16], r.ParentFRN)
		binary.LittleEndian.PutUint32(buf[off+16:off+20], r.Attrs)
		binary.LittleEndian.PutUint16(buf[off+20:off+22], uint16(len(name)))
		copy(buf[off+22:], name)
	}
	return buf
}

func decodeRecordBatch(b []byte) ([]Record, error) {
	if len(b) < 4 {
		return nil, errors.New("usn: short record batch")
	}
	cnt := int(binary.LittleEndian.Uint32(b[0:4]))
	pos := 4
	out := make([]Record, 0, cnt)
	for i := 0; i < cnt; i++ {
		if pos+22 > len(b) {
			return nil, errors.New("usn: truncated record entry")
		}
		nl := int(binary.LittleEndian.Uint16(b[pos+20 : pos+22]))
		if pos+22+nl > len(b) {
			return nil, errors.New("usn: truncated record name")
		}
		out = append(out, Record{
			FRN:       binary.LittleEndian.Uint64(b[pos : pos+8]),
			ParentFRN: binary.LittleEndian.Uint64(b[pos+8 : pos+16]),
			Attrs:     binary.LittleEndian.Uint32(b[pos+16 : pos+20]),
			Name:      string(b[pos+22 : pos+22+nl]),
		})
		pos += 22 + nl
	}
	return out, nil
}

func encodeReadUSNReq(letter byte, journalID uint64, startUsn int64) []byte {
	buf := make([]byte, 17)
	buf[0] = letter
	binary.LittleEndian.PutUint64(buf[1:9], journalID)
	binary.LittleEndian.PutUint64(buf[9:17], uint64(startUsn))
	return buf
}

func decodeReadUSNReq(b []byte) (letter byte, journalID uint64, startUsn int64, err error) {
	if len(b) < 17 {
		return 0, 0, 0, errors.New("usn: short read-usn request")
	}
	return b[0], binary.LittleEndian.Uint64(b[1:9]), int64(binary.LittleEndian.Uint64(b[9:17])), nil
}

func encodeUSNBatch(evs []USNEvent) []byte {
	buf := make([]byte, 4, 4+len(evs)*52)
	binary.LittleEndian.PutUint32(buf[0:4], uint32(len(evs)))
	for _, ev := range evs {
		name := ev.Name
		if len(name) > 65535 {
			name = name[:65535]
		}
		off := len(buf)
		buf = append(buf, make([]byte, 34+len(name))...)
		binary.LittleEndian.PutUint64(buf[off:off+8], ev.FRN)
		binary.LittleEndian.PutUint64(buf[off+8:off+16], ev.ParentFRN)
		binary.LittleEndian.PutUint32(buf[off+16:off+20], ev.Attrs)
		binary.LittleEndian.PutUint32(buf[off+20:off+24], ev.Reason)
		binary.LittleEndian.PutUint64(buf[off+24:off+32], uint64(ev.Usn))
		binary.LittleEndian.PutUint16(buf[off+32:off+34], uint16(len(name)))
		copy(buf[off+34:], name)
	}
	return buf
}

func decodeUSNBatch(b []byte) ([]USNEvent, error) {
	if len(b) < 4 {
		return nil, errors.New("usn: short usn batch")
	}
	cnt := int(binary.LittleEndian.Uint32(b[0:4]))
	pos := 4
	out := make([]USNEvent, 0, cnt)
	for i := 0; i < cnt; i++ {
		if pos+34 > len(b) {
			return nil, errors.New("usn: truncated usn entry")
		}
		nl := int(binary.LittleEndian.Uint16(b[pos+32 : pos+34]))
		if pos+34+nl > len(b) {
			return nil, errors.New("usn: truncated usn name")
		}
		out = append(out, USNEvent{
			FRN:       binary.LittleEndian.Uint64(b[pos : pos+8]),
			ParentFRN: binary.LittleEndian.Uint64(b[pos+8 : pos+16]),
			Attrs:     binary.LittleEndian.Uint32(b[pos+16 : pos+20]),
			Reason:    binary.LittleEndian.Uint32(b[pos+20 : pos+24]),
			Usn:       int64(binary.LittleEndian.Uint64(b[pos+24 : pos+32])),
			Name:      string(b[pos+34 : pos+34+nl]),
		})
		pos += 34 + nl
	}
	return out, nil
}

// DefaultDialTimeout is used when probing local USN service availability.
const DefaultDialTimeout = 750 * time.Millisecond
