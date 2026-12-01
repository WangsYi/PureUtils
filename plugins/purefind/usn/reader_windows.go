//go:build windows

package usn

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	fsctlEnumUsnData    uint32 = 0x000900b3
	fsctlReadUsnJournal uint32 = 0x000900bb
	fsctlQueryUsnJrn    uint32 = 0x000900f4

	errJournalDeleteInProgress = windows.Errno(1178)
	errJournalNotActive        = windows.Errno(1179)
	errJournalEntryDeleted     = windows.Errno(1181)

	usnEnumBufSize  = 256 * 1024
	usnBatchMaxSize = 4096
)

// Standard Windows USN_REASON flags.
const (
	ReasonDataOverwrite    uint32 = 0x00000001
	ReasonDataExtend       uint32 = 0x00000002
	ReasonFileCreate       uint32 = 0x00000100
	ReasonFileDelete       uint32 = 0x00000200
	ReasonRenameOldName    uint32 = 0x00001000
	ReasonRenameNewName    uint32 = 0x00002000
	ReasonBasicInfoChange  uint32 = 0x00008000
	ReasonClose            uint32 = 0x80000000
	DefaultWatchReasonMask uint32 = ReasonFileCreate | ReasonFileDelete | ReasonRenameOldName | ReasonRenameNewName | ReasonClose
)

// VolumeSource abstracts local or IPC-backed NTFS volume MFT and USN journal access.
type VolumeSource interface {
	ListVolumes(ctx context.Context) ([]VolumeInfo, error)
	EnumVolume(ctx context.Context, letter byte, onBatch func([]Record) error) (VolumeInfo, error)
	ReadUSN(ctx context.Context, letter byte, journalID uint64, startUsn int64, onBatch func([]USNEvent) error) (nextUsn int64, err error)
}

type usnJournalDataV0 struct {
	UsnJournalID    uint64
	FirstUsn        int64
	NextUsn         int64
	LowestValidUsn  int64
	MaxUsn          int64
	MaximumSize     uint64
	AllocationDelta uint64
}

type mftEnumDataV0 struct {
	StartFileReferenceNumber uint64
	LowUsn                   int64
	HighUsn                  int64
}

type readUsnJournalDataV0 struct {
	StartUsn          int64
	ReasonMask        uint32
	ReturnOnlyOnClose uint32
	Timeout           uint64
	BytesToWaitFor    uint64
	UsnJournalID      uint64
}

// NativeVolumeSource reads NTFS MFT records and USN journal events directly via Win32 DeviceIoControl.
type NativeVolumeSource struct{}

// NewNativeVolumeSource returns a VolumeSource reading mounted NTFS volumes via Win32 IOCTLs.
func NewNativeVolumeSource() *NativeVolumeSource {
	return &NativeVolumeSource{}
}

func normalizeDriveLetter(letter byte) byte {
	if letter >= 'a' && letter <= 'z' {
		return letter - ('a' - 'A')
	}
	return letter
}

func openVolumeHandle(letter byte) (windows.Handle, error) {
	letter = normalizeDriveLetter(letter)
	if letter < 'A' || letter > 'Z' {
		return 0, ErrVolumeNotFound
	}
	volPath, _ := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\`+"%c:", letter))
	h, err := windows.CreateFile(
		volPath,
		windows.GENERIC_READ,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
			return 0, fmt.Errorf("%w (%c:): %v", ErrAccessDenied, letter, err)
		}
		if errors.Is(err, windows.ERROR_FILE_NOT_FOUND) || errors.Is(err, windows.ERROR_PATH_NOT_FOUND) {
			return 0, fmt.Errorf("%w (%c:): %v", ErrVolumeNotFound, letter, err)
		}
		return 0, fmt.Errorf("open volume %c:: %w", letter, err)
	}
	return h, nil
}

func queryVolumeRootFRN(letter byte) uint64 {
	rootPtr, _ := windows.UTF16PtrFromString(fmt.Sprintf(`%c:\`, letter))
	h, err := windows.CreateFile(
		rootPtr,
		0,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil,
		windows.OPEN_EXISTING,
		windows.FILE_FLAG_BACKUP_SEMANTICS,
		0,
	)
	if err != nil {
		return 0
	}
	defer windows.CloseHandle(h)

	var info windows.ByHandleFileInformation
	if err := windows.GetFileInformationByHandle(h, &info); err != nil {
		return 0
	}
	return (uint64(info.FileIndexHigh) << 32) | uint64(info.FileIndexLow)
}

func queryJournal(h windows.Handle, letter byte) (usnJournalDataV0, error) {
	var jrn usnJournalDataV0
	var returned uint32
	err := windows.DeviceIoControl(
		h,
		fsctlQueryUsnJrn,
		nil,
		0,
		(*byte)(unsafe.Pointer(&jrn)),
		uint32(unsafe.Sizeof(jrn)),
		&returned,
		nil,
	)
	if err != nil {
		return jrn, mapWinUSNError(letter, err)
	}
	return jrn, nil
}

func mapWinUSNError(letter byte, err error) error {
	switch {
	case errors.Is(err, windows.ERROR_ACCESS_DENIED):
		return fmt.Errorf("%w (%c:)", ErrAccessDenied, letter)
	case errors.Is(err, errJournalNotActive):
		return fmt.Errorf("%w (%c:)", ErrJournalNotActive, letter)
	case errors.Is(err, errJournalEntryDeleted),
		errors.Is(err, errJournalDeleteInProgress),
		errors.Is(err, windows.ERROR_INVALID_PARAMETER):
		return fmt.Errorf("%w (%c: %v)", ErrJournalWrapped, letter, err)
	default:
		return err
	}
}

// ListVolumes returns all mounted fixed NTFS volumes and their current USN journal state.
func (s *NativeVolumeSource) ListVolumes(ctx context.Context) ([]VolumeInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	buf := make([]uint16, 256)
	n, err := windows.GetLogicalDriveStrings(uint32(len(buf)), &buf[0])
	if err != nil {
		return nil, fmt.Errorf("GetLogicalDriveStrings: %w", err)
	}
	if int(n) > len(buf) {
		buf = make([]uint16, n+1)
		n, err = windows.GetLogicalDriveStrings(uint32(len(buf)), &buf[0])
		if err != nil {
			return nil, fmt.Errorf("GetLogicalDriveStrings retry: %w", err)
		}
	}

	var out []VolumeInfo
	pos := 0
	for pos < int(n) {
		end := pos
		for end < int(n) && buf[end] != 0 {
			end++
		}
		if end == pos {
			break
		}
		rootStr := windows.UTF16ToString(buf[pos:end])
		pos = end + 1

		rootPtr, _ := windows.UTF16PtrFromString(rootStr)
		if windows.GetDriveType(rootPtr) != windows.DRIVE_FIXED {
			continue
		}
		var labelBuf [128]uint16
		var fsBuf [32]uint16
		var serial, maxComp, fsFlags uint32
		if err := windows.GetVolumeInformation(
			rootPtr,
			&labelBuf[0],
			uint32(len(labelBuf)),
			&serial,
			&maxComp,
			&fsFlags,
			&fsBuf[0],
			uint32(len(fsBuf)),
		); err != nil {
			continue
		}
		fsName := strings.TrimSpace(windows.UTF16ToString(fsBuf[:]))
		if !strings.EqualFold(fsName, "NTFS") || len(rootStr) == 0 {
			continue
		}
		letter := normalizeDriveLetter(rootStr[0])
		info := VolumeInfo{
			Letter:  letter,
			Label:   strings.TrimSpace(windows.UTF16ToString(labelBuf[:])),
			Serial:  serial,
			RootFRN: queryVolumeRootFRN(letter),
		}
		if h, herr := openVolumeHandle(letter); herr == nil {
			if jrn, jerr := queryJournal(h, letter); jerr == nil {
				info.JournalID = jrn.UsnJournalID
				info.FirstUsn = jrn.FirstUsn
				info.NextUsn = jrn.NextUsn
			}
			_ = windows.CloseHandle(h)
		}
		out = append(out, info)
	}
	slices.SortFunc(out, func(a, b VolumeInfo) int {
		return int(a.Letter) - int(b.Letter)
	})
	return out, nil
}

// EnumVolume enumerates every MFT file and directory entry on the specified NTFS volume.
func (s *NativeVolumeSource) EnumVolume(ctx context.Context, letter byte, onBatch func([]Record) error) (VolumeInfo, error) {
	letter = normalizeDriveLetter(letter)
	vols, err := s.ListVolumes(ctx)
	if err != nil {
		return VolumeInfo{}, err
	}
	var vol VolumeInfo
	found := false
	for _, v := range vols {
		if v.Letter == letter {
			vol = v
			found = true
			break
		}
	}
	if !found {
		return VolumeInfo{}, fmt.Errorf("%w (%c:)", ErrVolumeNotFound, letter)
	}

	h, err := openVolumeHandle(letter)
	if err != nil {
		return VolumeInfo{}, err
	}
	defer windows.CloseHandle(h)

	jrn, err := queryJournal(h, letter)
	if err != nil {
		return VolumeInfo{}, err
	}
	vol.JournalID = jrn.UsnJournalID
	vol.FirstUsn = jrn.FirstUsn
	vol.NextUsn = jrn.NextUsn

	med := mftEnumDataV0{
		StartFileReferenceNumber: 0,
		LowUsn:                   0,
		HighUsn:                  jrn.NextUsn,
	}
	buf := make([]byte, usnEnumBufSize)
	batch := make([]Record, 0, usnBatchMaxSize)

	for {
		if ctx != nil && ctx.Err() != nil {
			return VolumeInfo{}, ctx.Err()
		}
		var returned uint32
		err := windows.DeviceIoControl(
			h,
			fsctlEnumUsnData,
			(*byte)(unsafe.Pointer(&med)),
			uint32(unsafe.Sizeof(med)),
			&buf[0],
			uint32(len(buf)),
			&returned,
			nil,
		)
		if err != nil {
			if errors.Is(err, windows.ERROR_HANDLE_EOF) {
				break
			}
			return VolumeInfo{}, mapWinUSNError(letter, err)
		}
		if returned < 8 {
			break
		}
		nextFRN := binary.LittleEndian.Uint64(buf[0:8])
		evs, perr := ParseUSNRecordStream(buf[8:returned])
		if perr != nil {
			return VolumeInfo{}, perr
		}
		for _, ev := range evs {
			batch = append(batch, Record{
				FRN:       ev.FRN,
				ParentFRN: ev.ParentFRN,
				Attrs:     ev.Attrs,
				Name:      ev.Name,
			})
			if len(batch) >= usnBatchMaxSize {
				if err := onBatch(batch); err != nil {
					return VolumeInfo{}, err
				}
				batch = batch[:0]
			}
		}
		if nextFRN <= med.StartFileReferenceNumber {
			break
		}
		med.StartFileReferenceNumber = nextFRN
	}

	if len(batch) > 0 && onBatch != nil {
		if err := onBatch(batch); err != nil {
			return VolumeInfo{}, err
		}
	}
	return vol, nil
}

// ReadUSN reads incremental USN change records from startUsn up to the current journal head.
func (s *NativeVolumeSource) ReadUSN(ctx context.Context, letter byte, journalID uint64, startUsn int64, onBatch func([]USNEvent) error) (int64, error) {
	letter = normalizeDriveLetter(letter)
	h, err := openVolumeHandle(letter)
	if err != nil {
		return startUsn, err
	}
	defer windows.CloseHandle(h)

	jrn, err := queryJournal(h, letter)
	if err != nil {
		return startUsn, err
	}
	if journalID != 0 && jrn.UsnJournalID != journalID {
		return startUsn, fmt.Errorf("%w (journal ID changed %d -> %d)", ErrJournalWrapped, journalID, jrn.UsnJournalID)
	}
	if startUsn < jrn.LowestValidUsn {
		return startUsn, fmt.Errorf("%w (startUsn %d < lowestValid %d)", ErrJournalWrapped, startUsn, jrn.LowestValidUsn)
	}

	req := readUsnJournalDataV0{
		StartUsn:          startUsn,
		ReasonMask:        DefaultWatchReasonMask,
		ReturnOnlyOnClose: 0,
		Timeout:           0,
		BytesToWaitFor:    0,
		UsnJournalID:      jrn.UsnJournalID,
	}
	buf := make([]byte, usnEnumBufSize)
	curUsn := startUsn

	for {
		if ctx != nil && ctx.Err() != nil {
			return curUsn, ctx.Err()
		}
		req.StartUsn = curUsn
		var returned uint32
		err := windows.DeviceIoControl(
			h,
			fsctlReadUsnJournal,
			(*byte)(unsafe.Pointer(&req)),
			uint32(unsafe.Sizeof(req)),
			&buf[0],
			uint32(len(buf)),
			&returned,
			nil,
		)
		if err != nil {
			if errors.Is(err, windows.ERROR_HANDLE_EOF) {
				break
			}
			return curUsn, mapWinUSNError(letter, err)
		}
		if returned <= 8 {
			if returned == 8 {
				nextUsn := int64(binary.LittleEndian.Uint64(buf[0:8]))
				if nextUsn > curUsn {
					curUsn = nextUsn
				}
			}
			break
		}
		nextUsn := int64(binary.LittleEndian.Uint64(buf[0:8]))
		evs, perr := ParseUSNRecordStream(buf[8:returned])
		if perr != nil {
			return curUsn, perr
		}
		if len(evs) > 0 && onBatch != nil {
			if err := onBatch(evs); err != nil {
				return curUsn, err
			}
		}
		if nextUsn <= curUsn {
			break
		}
		curUsn = nextUsn
		if len(evs) == 0 {
			break
		}
	}
	return curUsn, nil
}

// ParseUSNRecordStream parses a contiguous buffer of Windows USN_RECORD_V2 (or V3) structures.
func ParseUSNRecordStream(data []byte) ([]USNEvent, error) {
	var out []USNEvent
	off := 0
	for off+8 <= len(data) {
		recLen := int(binary.LittleEndian.Uint32(data[off : off+4]))
		if recLen < 8 || off+recLen > len(data) {
			break
		}
		rec := data[off : off+recLen]
		majorVer := binary.LittleEndian.Uint16(rec[4:6])
		switch majorVer {
		case 2:
			if recLen >= 60 {
				frn := binary.LittleEndian.Uint64(rec[8:16])
				parentFRN := binary.LittleEndian.Uint64(rec[16:24])
				usnVal := int64(binary.LittleEndian.Uint64(rec[24:32]))
				reason := binary.LittleEndian.Uint32(rec[40:44])
				attrs := binary.LittleEndian.Uint32(rec[52:56])
				nameLen := int(binary.LittleEndian.Uint16(rec[56:58]))
				nameOff := int(binary.LittleEndian.Uint16(rec[58:60]))
				name := decodeUTF16Name(rec, nameOff, nameLen)
				if name != "" {
					out = append(out, USNEvent{
						FRN:       frn,
						ParentFRN: parentFRN,
						Attrs:     attrs,
						Reason:    reason,
						Usn:       usnVal,
						Name:      name,
					})
				}
			}
		case 3:
			if recLen >= 76 {
				frn := binary.LittleEndian.Uint64(rec[8:16])
				parentFRN := binary.LittleEndian.Uint64(rec[24:32])
				usnVal := int64(binary.LittleEndian.Uint64(rec[40:48]))
				reason := binary.LittleEndian.Uint32(rec[56:60])
				attrs := binary.LittleEndian.Uint32(rec[68:72])
				nameLen := int(binary.LittleEndian.Uint16(rec[72:74]))
				nameOff := int(binary.LittleEndian.Uint16(rec[74:76]))
				name := decodeUTF16Name(rec, nameOff, nameLen)
				if name != "" {
					out = append(out, USNEvent{
						FRN:       frn,
						ParentFRN: parentFRN,
						Attrs:     attrs,
						Reason:    reason,
						Usn:       usnVal,
						Name:      name,
					})
				}
			}
		}
		off += recLen
	}
	return out, nil
}

func decodeUTF16Name(rec []byte, nameOff, nameLen int) string {
	if nameLen <= 0 || nameLen%2 != 0 || nameOff < 0 || nameOff+nameLen > len(rec) {
		return ""
	}
	raw := rec[nameOff : nameOff+nameLen]
	u16 := make([]uint16, len(raw)/2)
	for i := range u16 {
		u16[i] = binary.LittleEndian.Uint16(raw[i*2 : i*2+2])
	}
	return string(utf16.Decode(u16))
}
