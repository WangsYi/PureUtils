package engine

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"unsafe"
)

const (
	snapshotMagic   = "PFIDX01\x00"
	snapshotVersion = uint32(1)
)

// SaveSnapshot serializes the full Index state atomically to path using a compact
// binary format with FNV-64 integrity verification.
func (ix *Index) SaveSnapshot(path string) error {
	if path == "" {
		return errors.New("engine: empty snapshot path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}

	ix.mu.RLock()
	vols := append([]*VolumeIndex(nil), ix.volumes...)
	frec := make(map[string]int, len(ix.frecency))
	for k, v := range ix.frecency {
		frec[k] = v
	}
	ix.mu.RUnlock()

	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}

	bw := bufio.NewWriterSize(f, 256*1024)
	h := fnv.New64a()
	mw := io.MultiWriter(bw, h)

	writeErr := func() error {
		// Reserve 16-byte file header: magic (8B) + version (4B) + reserved (4B)
		if _, err := bw.WriteString(snapshotMagic); err != nil {
			return err
		}
		if err := writeUint32(bw, snapshotVersion); err != nil {
			return err
		}
		if err := writeUint32(bw, 0); err != nil {
			return err
		}

		// Frecency table
		if err := writeUint32(mw, uint32(len(frec))); err != nil {
			return err
		}
		for k, v := range frec {
			if err := writeSnapString(mw, k); err != nil {
				return err
			}
			if err := writeUint32(mw, uint32(v)); err != nil {
				return err
			}
		}

		// Volumes
		if err := writeUint32(mw, uint32(len(vols))); err != nil {
			return err
		}
		for _, vi := range vols {
			if err := writeSnapString(mw, vi.RootPath); err != nil {
				return err
			}
			var meta [38]byte
			meta[0] = vi.Letter
			if vi.IsNTFS {
				meta[1] = 1
			}
			binary.LittleEndian.PutUint32(meta[2:6], vi.Serial)
			binary.LittleEndian.PutUint64(meta[6:14], vi.JournalID)
			binary.LittleEndian.PutUint64(meta[14:22], uint64(vi.NextUsn))
			binary.LittleEndian.PutUint64(meta[22:30], vi.RootFRN)
			binary.LittleEndian.PutUint32(meta[30:34], uint32(vi.FileCount))
			binary.LittleEndian.PutUint32(meta[34:38], uint32(vi.DirCount))
			if _, err := mw.Write(meta[:]); err != nil {
				return err
			}
			if err := writeSnapString(mw, vi.Label); err != nil {
				return err
			}
			if err := writeSnapBytes(mw, vi.NameArena); err != nil {
				return err
			}
			if err := writeSnapBytes(mw, vi.LowerArena); err != nil {
				return err
			}
			if err := writeSnapBytes(mw, vi.PinyinArena); err != nil {
				return err
			}
			if err := writeUint32(mw, uint32(len(vi.Nodes))); err != nil {
				return err
			}
			var nb [32]byte
			for _, nd := range vi.Nodes {
				binary.LittleEndian.PutUint64(nb[0:8], nd.FileID)
				binary.LittleEndian.PutUint32(nb[8:12], nd.ParentIdx)
				binary.LittleEndian.PutUint32(nb[12:16], nd.NameOff)
				binary.LittleEndian.PutUint32(nb[16:20], nd.LowerOff)
				binary.LittleEndian.PutUint32(nb[20:24], nd.PinyinOff)
				binary.LittleEndian.PutUint16(nb[24:26], nd.NameLen)
				binary.LittleEndian.PutUint16(nb[26:28], nd.LowerLen)
				binary.LittleEndian.PutUint16(nb[28:30], nd.PinyinLen)
				binary.LittleEndian.PutUint16(nb[30:32], nd.Flags)
				if _, err := mw.Write(nb[:]); err != nil {
					return err
				}
			}
		}

		// Trailing FNV-64 checksum
		var sum [8]byte
		binary.LittleEndian.PutUint64(sum[:], h.Sum64())
		if _, err := bw.Write(sum[:]); err != nil {
			return err
		}
		return bw.Flush()
	}()

	_ = f.Close()
	if writeErr != nil {
		_ = os.Remove(tmp)
		return writeErr
	}
	return os.Rename(tmp, path)
}

// LoadSnapshot reads a previously persisted snapshot into ix after validating the trailing FNV-64 checksum.
func (ix *Index) LoadSnapshot(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return err
	}
	if st.Size() < 24 {
		return errors.New("engine: snapshot file truncated")
	}

	br := bufio.NewReaderSize(f, 256*1024)
	var hdr [16]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return err
	}
	if string(hdr[:8]) != snapshotMagic {
		return errors.New("engine: invalid snapshot magic")
	}
	if ver := binary.LittleEndian.Uint32(hdr[8:12]); ver != snapshotVersion {
		return fmt.Errorf("engine: unsupported snapshot version %d", ver)
	}

	h := fnv.New64a()
	tr := io.TeeReader(br, h)

	frecCnt, err := readUint32(tr)
	if err != nil || frecCnt > 100000 {
		return errors.New("engine: invalid snapshot frecency count")
	}
	frec := make(map[string]int, frecCnt)
	for i := uint32(0); i < frecCnt; i++ {
		k, kerr := readSnapString(tr)
		if kerr != nil {
			return kerr
		}
		v, verr := readUint32(tr)
		if verr != nil {
			return verr
		}
		frec[k] = int(v)
	}

	volCnt, err := readUint32(tr)
	if err != nil || volCnt > 64 {
		return errors.New("engine: invalid snapshot volume count")
	}
	vols := make([]*VolumeIndex, 0, volCnt)
	for i := uint32(0); i < volCnt; i++ {
		rootPath, rerr := readSnapString(tr)
		if rerr != nil {
			return rerr
		}
		var meta [38]byte
		if _, err := io.ReadFull(tr, meta[:]); err != nil {
			return err
		}
		label, lerr := readSnapString(tr)
		if lerr != nil {
			return lerr
		}
		nameArena, err := readSnapBytes(tr)
		if err != nil {
			return err
		}
		lowerArena, err := readSnapBytes(tr)
		if err != nil {
			return err
		}
		pinyinArena, err := readSnapBytes(tr)
		if err != nil {
			return err
		}
		nodeCnt, err := readUint32(tr)
		if err != nil || nodeCnt > 20_000_000 {
			return errors.New("engine: invalid snapshot node count")
		}
		nodes := make([]Node, nodeCnt)
		frnMap := make(map[uint64]uint32, nodeCnt)
		var nb [32]byte
		files, dirs, deleted := 0, 0, 0
		for j := uint32(0); j < nodeCnt; j++ {
			if _, err := io.ReadFull(tr, nb[:]); err != nil {
				return err
			}
			nd := Node{
				FileID:    binary.LittleEndian.Uint64(nb[0:8]),
				ParentIdx: binary.LittleEndian.Uint32(nb[8:12]),
				NameOff:   binary.LittleEndian.Uint32(nb[12:16]),
				LowerOff:  binary.LittleEndian.Uint32(nb[16:20]),
				PinyinOff: binary.LittleEndian.Uint32(nb[20:24]),
				NameLen:   binary.LittleEndian.Uint16(nb[24:26]),
				LowerLen:  binary.LittleEndian.Uint16(nb[26:28]),
				PinyinLen: binary.LittleEndian.Uint16(nb[28:30]),
				Flags:     binary.LittleEndian.Uint16(nb[30:32]),
			}
			nodes[j] = nd
			if nd.IsDeleted() {
				deleted++
			} else if !nd.IsRoot() {
				if nd.IsDir() {
					dirs++
				} else {
					files++
				}
			}
			if !nd.IsDeleted() && nd.FileID != 0 {
				frnMap[nd.FileID] = j
			}
		}

		vols = append(vols, &VolumeIndex{
			RootPath:     rootPath,
			Letter:       meta[0],
			IsNTFS:       meta[1] != 0,
			Serial:       binary.LittleEndian.Uint32(meta[2:6]),
			JournalID:    binary.LittleEndian.Uint64(meta[6:14]),
			NextUsn:      int64(binary.LittleEndian.Uint64(meta[14:22])),
			RootFRN:      binary.LittleEndian.Uint64(meta[22:30]),
			FileCount:    files,
			DirCount:     dirs,
			DeletedCount: deleted,
			Label:        label,
			Nodes:        nodes,
			NameArena:    nameArena,
			LowerArena:   lowerArena,
			PinyinArena:  pinyinArena,
			FRNToIdx:     frnMap,
		})
	}

	var wantSum [8]byte
	if _, err := io.ReadFull(br, wantSum[:]); err != nil {
		return err
	}
	if binary.LittleEndian.Uint64(wantSum[:]) != h.Sum64() {
		return errors.New("engine: snapshot checksum mismatch")
	}

	ix.mu.Lock()
	ix.volumes = vols
	ix.frecency = frec
	ix.mu.Unlock()
	_ = unsafe.Sizeof(Node{})
	return nil
}

func writeUint32(w io.Writer, v uint32) error {
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	_, err := w.Write(b[:])
	return err
}

func readUint32(r io.Reader) (uint32, error) {
	var b [4]byte
	if _, err := io.ReadFull(r, b[:]); err != nil {
		return 0, err
	}
	return binary.LittleEndian.Uint32(b[:]), nil
}

func writeSnapString(w io.Writer, s string) error {
	return writeSnapBytes(w, []byte(s))
}

func writeSnapBytes(w io.Writer, b []byte) error {
	if err := writeUint32(w, uint32(len(b))); err != nil {
		return err
	}
	if len(b) > 0 {
		_, err := w.Write(b)
		return err
	}
	return nil
}

func readSnapString(r io.Reader) (string, error) {
	b, err := readSnapBytes(r)
	return string(b), err
}

func readSnapBytes(r io.Reader) ([]byte, error) {
	n, err := readUint32(r)
	if err != nil {
		return nil, err
	}
	if n > 512<<20 {
		return nil, fmt.Errorf("engine: snapshot field too large (%d)", n)
	}
	if n == 0 {
		return nil, nil
	}
	b := make([]byte, n)
	if _, err := io.ReadFull(r, b); err != nil {
		return nil, err
	}
	return b, nil
}
