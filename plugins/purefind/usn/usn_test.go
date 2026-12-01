//go:build windows

package usn

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf16"
)

type mockVolumeSource struct {
	vols      []VolumeInfo
	records   map[byte][]Record
	events    map[byte][]USNEvent
	nextUsn   map[byte]int64
	readErr   map[byte]error
	enumDelay time.Duration
}

func (m *mockVolumeSource) ListVolumes(ctx context.Context) ([]VolumeInfo, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	out := make([]VolumeInfo, len(m.vols))
	copy(out, m.vols)
	return out, nil
}

func (m *mockVolumeSource) EnumVolume(ctx context.Context, letter byte, onBatch func([]Record) error) (VolumeInfo, error) {
	letter = normalizeDriveLetter(letter)
	for _, v := range m.vols {
		if v.Letter == letter {
			recs := m.records[letter]
			for i := 0; i < len(recs); i += 3 {
				if ctx.Err() != nil {
					return VolumeInfo{}, ctx.Err()
				}
				if m.enumDelay > 0 {
					time.Sleep(m.enumDelay)
				}
				end := i + 3
				if end > len(recs) {
					end = len(recs)
				}
				if err := onBatch(recs[i:end]); err != nil {
					return VolumeInfo{}, err
				}
			}
			return v, nil
		}
	}
	return VolumeInfo{}, fmt.Errorf("%w (%c:)", ErrVolumeNotFound, letter)
}

func (m *mockVolumeSource) ReadUSN(ctx context.Context, letter byte, journalID uint64, startUsn int64, onBatch func([]USNEvent) error) (int64, error) {
	if ctx.Err() != nil {
		return startUsn, ctx.Err()
	}
	letter = normalizeDriveLetter(letter)
	if err := m.readErr[letter]; err != nil {
		return startUsn, err
	}
	evs := m.events[letter]
	if len(evs) > 0 && onBatch != nil {
		if err := onBatch(evs); err != nil {
			return startUsn, err
		}
	}
	if n, ok := m.nextUsn[letter]; ok {
		return n, nil
	}
	return startUsn, nil
}

func TestProtocolCodecsAndErrors(t *testing.T) {
	var buf bytes.Buffer
	wantPong := PongInfo{Version: ProtocolVersion, Elevated: true, PID: 12345}
	if err := writeFrame(&buf, OpPong, 0, encodePongPayload(wantPong)); err != nil {
		t.Fatal(err)
	}
	op, _, payload, err := readFrame(&buf)
	if err != nil || op != OpPong {
		t.Fatalf("readFrame pong = (%d, %v)", op, err)
	}
	gotPong, err := decodePongPayload(payload)
	if err != nil || gotPong != wantPong {
		t.Fatalf("decodePongPayload = %+v err=%v", gotPong, err)
	}

	wantVols := []VolumeInfo{
		{Letter: 'C', Label: "System", Serial: 0x11223344, JournalID: 99, FirstUsn: 100, NextUsn: 500, RootFRN: 5},
		{Letter: 'D', Label: "数据盘", Serial: 0xAABBCCDD, JournalID: 12, FirstUsn: 0, NextUsn: 2048, RootFRN: 5},
	}
	gotVols, err := decodeVolumeList(encodeVolumeList(wantVols))
	if err != nil || len(gotVols) != 2 || gotVols[1].Label != "数据盘" {
		t.Fatalf("decodeVolumeList = %+v err=%v", gotVols, err)
	}

	wantRecs := []Record{
		{FRN: 10, ParentFRN: 5, Attrs: 0x10, Name: "Docs"},
		{FRN: 11, ParentFRN: 10, Attrs: 0x20, Name: "PureUtils指南.pdf"},
	}
	gotRecs, err := decodeRecordBatch(encodeRecordBatch(wantRecs))
	if err != nil || len(gotRecs) != 2 || gotRecs[1].Name != "PureUtils指南.pdf" {
		t.Fatalf("decodeRecordBatch = %+v err=%v", gotRecs, err)
	}

	wantEvs := []USNEvent{
		{FRN: 12, ParentFRN: 10, Attrs: 0x20, Reason: ReasonFileCreate | ReasonClose, Usn: 640, Name: "new.png"},
	}
	gotEvs, err := decodeUSNBatch(encodeUSNBatch(wantEvs))
	if err != nil || len(gotEvs) != 1 || gotEvs[0] != wantEvs[0] {
		t.Fatalf("decodeUSNBatch = %+v err=%v", gotEvs, err)
	}

	rerr := decodeErrorPayload(encodeErrorPayload(ErrJournalWrapped))
	if !errors.Is(rerr, ErrJournalWrapped) {
		t.Fatalf("decoded error %v does not match ErrJournalWrapped", rerr)
	}
}

func TestParseUSNRecordStreamV2AndV3(t *testing.T) {
	encodeV2 := func(frn, pfrn uint64, usn int64, reason, attrs uint32, name string) []byte {
		u16 := utf16.Encode([]rune(name))
		nameBytes := len(u16) * 2
		recLen := (60 + nameBytes + 7) &^ 7
		b := make([]byte, recLen)
		binary.LittleEndian.PutUint32(b[0:4], uint32(recLen))
		binary.LittleEndian.PutUint16(b[4:6], 2)
		binary.LittleEndian.PutUint64(b[8:16], frn)
		binary.LittleEndian.PutUint64(b[16:24], pfrn)
		binary.LittleEndian.PutUint64(b[24:32], uint64(usn))
		binary.LittleEndian.PutUint32(b[40:44], reason)
		binary.LittleEndian.PutUint32(b[52:56], attrs)
		binary.LittleEndian.PutUint16(b[56:58], uint16(nameBytes))
		binary.LittleEndian.PutUint16(b[58:60], 60)
		for i, c := range u16 {
			binary.LittleEndian.PutUint16(b[60+i*2:62+i*2], c)
		}
		return b
	}

	encodeV3 := func(frn, pfrn uint64, usn int64, reason, attrs uint32, name string) []byte {
		u16 := utf16.Encode([]rune(name))
		nameBytes := len(u16) * 2
		recLen := (76 + nameBytes + 7) &^ 7
		b := make([]byte, recLen)
		binary.LittleEndian.PutUint32(b[0:4], uint32(recLen))
		binary.LittleEndian.PutUint16(b[4:6], 3)
		binary.LittleEndian.PutUint64(b[8:16], frn)
		binary.LittleEndian.PutUint64(b[24:32], pfrn)
		binary.LittleEndian.PutUint64(b[40:48], uint64(usn))
		binary.LittleEndian.PutUint32(b[56:60], reason)
		binary.LittleEndian.PutUint32(b[68:72], attrs)
		binary.LittleEndian.PutUint16(b[72:74], uint16(nameBytes))
		binary.LittleEndian.PutUint16(b[74:76], 76)
		for i, c := range u16 {
			binary.LittleEndian.PutUint16(b[76+i*2:78+i*2], c)
		}
		return b
	}

	var stream bytes.Buffer
	stream.Write(encodeV2(100, 5, 1024, ReasonFileCreate, 0x20, "截图.png"))
	stream.Write(encodeV3(101, 100, 2048, ReasonRenameNewName, 0x10, "Workspace"))

	evs, err := ParseUSNRecordStream(stream.Bytes())
	if err != nil {
		t.Fatalf("ParseUSNRecordStream: %v", err)
	}
	if len(evs) != 2 {
		t.Fatalf("len(evs) = %d, want 2", len(evs))
	}
	if evs[0].FRN != 100 || evs[0].Name != "截图.png" || evs[0].Reason != ReasonFileCreate {
		t.Fatalf("unexpected v2 event: %+v", evs[0])
	}
	if evs[1].FRN != 101 || evs[1].ParentFRN != 100 || evs[1].Name != "Workspace" {
		t.Fatalf("unexpected v3 event: %+v", evs[1])
	}
}

var testPipeCounter atomic.Uint64

func TestPipeServerAndClientRoundTrip(t *testing.T) {
	pipeName := fmt.Sprintf(`\\.\pipe\PureUtilsUSN-test-%d-%d`, os.Getpid(), testPipeCounter.Add(1))
	mock := &mockVolumeSource{
		vols: []VolumeInfo{
			{Letter: 'C', Label: "Win", Serial: 123, JournalID: 777, FirstUsn: 100, NextUsn: 1000, RootFRN: 5},
		},
		records: map[byte][]Record{
			'C': {
				{FRN: 10, ParentFRN: 5, Attrs: 0x10, Name: "Users"},
				{FRN: 11, ParentFRN: 10, Attrs: 0x10, Name: "Demo"},
				{FRN: 12, ParentFRN: 11, Attrs: 0x20, Name: "notes.txt"},
				{FRN: 13, ParentFRN: 11, Attrs: 0x20, Name: "测试图片.png"},
				{FRN: 14, ParentFRN: 5, Attrs: 0x10, Name: "Apps"},
			},
		},
		events: map[byte][]USNEvent{
			'C': {
				{FRN: 15, ParentFRN: 14, Attrs: 0x20, Reason: ReasonFileCreate | ReasonClose, Usn: 1200, Name: "tool.exe"},
			},
		},
		nextUsn: map[byte]int64{'C': 1250},
		readErr: map[byte]error{},
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	srv := NewPipeServer(pipeName, mock)
	if err := srv.Start(ctx); err != nil {
		t.Fatalf("srv.Start: %v", err)
	}
	defer srv.Close()

	cli := NewPipeClient(pipeName)
	pong, err := cli.Ping(ctx)
	if err != nil {
		t.Fatalf("cli.Ping: %v", err)
	}
	if pong.Version != ProtocolVersion || pong.PID == 0 {
		t.Fatalf("unexpected pong: %+v", pong)
	}

	vols, err := cli.ListVolumes(ctx)
	if err != nil || len(vols) != 1 || vols[0].Letter != 'C' {
		t.Fatalf("ListVolumes = %+v err=%v", vols, err)
	}

	var gotRecs []Record
	vol, err := cli.EnumVolume(ctx, 'c', func(batch []Record) error {
		gotRecs = append(gotRecs, batch...)
		return nil
	})
	if err != nil || vol.Serial != 123 || len(gotRecs) != 5 {
		t.Fatalf("EnumVolume = (%+v, len=%d, err=%v)", vol, len(gotRecs), err)
	}

	var gotEvs []USNEvent
	nextUsn, err := cli.ReadUSN(ctx, 'C', 777, 1000, func(batch []USNEvent) error {
		gotEvs = append(gotEvs, batch...)
		return nil
	})
	if err != nil || nextUsn != 1250 || len(gotEvs) != 1 || gotEvs[0].Name != "tool.exe" {
		t.Fatalf("ReadUSN = (%d, %+v, err=%v)", nextUsn, gotEvs, err)
	}

	// Verify wrapped error propagation across pipe.
	mock.readErr['C'] = ErrJournalWrapped
	if _, err := cli.ReadUSN(ctx, 'C', 777, 1250, nil); !errors.Is(err, ErrJournalWrapped) {
		t.Fatalf("expected ErrJournalWrapped, got %v", err)
	}
}

func TestServiceStatusReadOnly(t *testing.T) {
	if _, _, _, err := ServiceStatus(); err != nil {
		t.Fatalf("ServiceStatus unexpected error: %v", err)
	}
}
