package engine

import (
	"path/filepath"
	"strings"
	"time"
)

// Category classifies indexed filesystem entries for O(1) filtering during scans.
type Category uint8

const (
	CatAll     Category = 0
	CatApp     Category = 1
	CatFolder  Category = 2
	CatImage   Category = 3
	CatVideo   Category = 4
	CatArchive Category = 5
	CatDoc     Category = 6
	CatCode    Category = 7
)

// IndexMode identifies which indexing backend is currently active.
type IndexMode string

const (
	ModeService      IndexMode = "service"
	ModeDirectNTFS   IndexMode = "direct"
	ModeHelper       IndexMode = "helper"
	ModeUserFallback IndexMode = "user"
)

// SortField determines how Search results are ordered.
type SortField uint8

const (
	SortRelevance SortField = iota
	SortName
	SortPath
	SortExt
	SortSize
	SortModTime
)

const (
	nodeParentRoot       uint32 = ^uint32(0)     // sentinel for volume root
	nodeParentUnresolved uint32 = ^uint32(0) - 1 // temporary during bulk load before FixParents

	flagIsDir     uint16 = 1 << 0
	flagHidden    uint16 = 1 << 1
	flagDeleted   uint16 = 1 << 2
	flagIsRoot    uint16 = 1 << 3
	flagHasPinyin uint16 = 1 << 4

	flagCatShift        = 5
	flagCatMask  uint16 = 0x07 << flagCatShift

	metaNameLenMask    uint32 = 0x3FF         // bits  0..9  (0..1023 bytes; NTFS max component <= 765 UTF-8 bytes)
	metaPinyinLenShift        = 10
	metaPinyinLenMask  uint32 = 0xFFF         // bits 10..21 (0..4095 bytes)
	metaFlagsShift            = 22
	metaFlagsMask      uint32 = 0x3FF         // bits 22..31 (10 flag bits)
	maxNodeNameLen            = int(metaNameLenMask)
	maxNodePinyinLen          = int(metaPinyinLenMask)
)

// Node is a 24-byte pointer-free filesystem entry stored sequentially in flat slices
// so Go's garbage collector skips scanning 1M+ nodes.
type Node struct {
	FileID    uint64
	ParentIdx uint32
	NameOff   uint32
	PinyinOff uint32
	Meta      uint32
}

func packNodeMeta(nameLen, pinyinLen, flags uint16) uint32 {
	nl := uint32(nameLen) & metaNameLenMask
	pl := uint32(pinyinLen) & metaPinyinLenMask
	fl := uint32(flags) & metaFlagsMask
	return nl | (pl << metaPinyinLenShift) | (fl << metaFlagsShift)
}

func (n Node) NameLen() uint16   { return uint16(n.Meta & metaNameLenMask) }
func (n Node) PinyinLen() uint16 { return uint16((n.Meta >> metaPinyinLenShift) & metaPinyinLenMask) }
func (n Node) Flags() uint16     { return uint16((n.Meta >> metaFlagsShift) & metaFlagsMask) }

func (n *Node) SetFlags(flags uint16) {
	n.Meta = (n.Meta &^ (metaFlagsMask << metaFlagsShift)) | ((uint32(flags) & metaFlagsMask) << metaFlagsShift)
}

func (n *Node) OrFlags(flags uint16) {
	n.Meta |= (uint32(flags) & metaFlagsMask) << metaFlagsShift
}

func (n Node) IsDir() bool     { return n.Flags()&flagIsDir != 0 }
func (n Node) IsHidden() bool  { return n.Flags()&flagHidden != 0 }
func (n Node) IsDeleted() bool { return n.Flags()&flagDeleted != 0 }
func (n Node) IsRoot() bool    { return n.Flags()&flagIsRoot != 0 }
func (n Node) HasPinyin() bool { return n.Flags()&flagHasPinyin != 0 }
func (n Node) Category() Category {
	return Category((n.Flags() & flagCatMask) >> flagCatShift)
}

func encodeCategoryFlags(cat Category) uint16 {
	return (uint16(cat) & 0x07) << flagCatShift
}

// SearchRequest describes one query against the Flat Arena index.
type SearchRequest struct {
	Query          string
	Category       Category
	ShowHidden     bool
	MatchCase      bool
	MatchWholeWord bool
	MatchPath      bool
	UseRegex       bool
	SortBy         SortField
	SortDesc       bool
	MaxResults     int // 0 uses default cap
}

// SearchResult describes one ranked or sorted file/folder hit returned by Search.
type SearchResult struct {
	FullPath   string
	Name       string
	Dir        string
	Category   Category
	IsDir      bool
	Hidden     bool
	Score      int
	VolumeIdx  int
	NodeIdx    uint32
	Size       int64
	ModTime    time.Time
	MetaLoaded bool
}

// SearchResponse holds Search hits along with total match count and elapsed time.
type SearchResponse struct {
	Results      []SearchResult
	TotalMatches int
	Elapsed      time.Duration
	QueryError   string
}

// VolumeStats summarizes one indexed volume or fallback root directory.
type VolumeStats struct {
	RootPath  string
	Letter    byte
	Label     string
	IsNTFS    bool
	FileCount int
	DirCount  int
	JournalID uint64
	NextUsn   int64
}

// Stats summarizes live index capacity, backend mode, and memory usage.
type Stats struct {
	TotalFiles     int
	TotalDirs      int
	VolumeCount    int
	ApproxMemBytes int64
	MappedBytes    int64
	DeltaNodes     int
	Mode           IndexMode
	Indexing       bool
	ServiceAvail   bool
	LastError      string
	LastSync       time.Time
	Volumes        []VolumeStats
}

// FileMeta holds lazily-loaded size and modification timestamp for visible list rows.
type FileMeta struct {
	Size    int64
	ModTime time.Time
	IsDir   bool
	OK      bool
}

var extCategoryMap = map[string]Category{
	// Apps & Launchables
	".exe": CatApp, ".lnk": CatApp, ".msi": CatApp, ".appref-ms": CatApp,
	".bat": CatApp, ".cmd": CatApp, ".com": CatApp, ".url": CatApp,
	// Images
	".png": CatImage, ".jpg": CatImage, ".jpeg": CatImage, ".webp": CatImage,
	".gif": CatImage, ".bmp": CatImage, ".ico": CatImage, ".tif": CatImage,
	".tiff": CatImage, ".avif": CatImage, ".heic": CatImage, ".heif": CatImage,
	".jxl": CatImage, ".svg": CatImage, ".psd": CatImage, ".raw": CatImage,
	".cr2": CatImage, ".nef": CatImage, ".arw": CatImage, ".dng": CatImage,
	".tga": CatImage, ".qoi": CatImage,
	// Videos
	".mp4": CatVideo, ".mkv": CatVideo, ".avi": CatVideo, ".mov": CatVideo,
	".wmv": CatVideo, ".flv": CatVideo, ".webm": CatVideo, ".m4v": CatVideo,
	".mpg": CatVideo, ".mpeg": CatVideo, ".mts": CatVideo, ".m2ts": CatVideo,
	".rmvb": CatVideo, ".3gp": CatVideo, ".vob": CatVideo,
	// Archives
	".zip": CatArchive, ".7z": CatArchive, ".rar": CatArchive, ".tar": CatArchive,
	".gz": CatArchive, ".tgz": CatArchive, ".xz": CatArchive, ".bz2": CatArchive,
	".zst": CatArchive, ".iso": CatArchive, ".cab": CatArchive, ".wim": CatArchive,
	".txz": CatArchive, ".tbz2": CatArchive,
	// Documents
	".pdf": CatDoc, ".doc": CatDoc, ".docx": CatDoc, ".xls": CatDoc, ".xlsx": CatDoc,
	".ppt": CatDoc, ".pptx": CatDoc, ".txt": CatDoc, ".md": CatDoc, ".rtf": CatDoc,
	".csv": CatDoc, ".epub": CatDoc, ".wps": CatDoc, ".et": CatDoc, ".dps": CatDoc,
	".log": CatDoc, ".ini": CatDoc, ".conf": CatDoc, ".odt": CatDoc,
	// Code & Config
	".go": CatCode, ".py": CatCode, ".js": CatCode, ".ts": CatCode, ".tsx": CatCode,
	".jsx": CatCode, ".rs": CatCode, ".c": CatCode, ".cpp": CatCode, ".h": CatCode,
	".hpp": CatCode, ".cs": CatCode, ".java": CatCode, ".kt": CatCode, ".json": CatCode,
	".yaml": CatCode, ".yml": CatCode, ".toml": CatCode, ".xml": CatCode, ".html": CatCode,
	".css": CatCode, ".scss": CatCode, ".sql": CatCode, ".sh": CatCode, ".ps1": CatCode,
	".iss": CatCode, ".mod": CatCode, ".sum": CatCode,
}

// ClassifyName maps a filename and directory bit to a fast search Category.
func ClassifyName(name string, isDir bool) Category {
	if isDir {
		return CatFolder
	}
	ext := strings.ToLower(filepath.Ext(name))
	if cat, ok := extCategoryMap[ext]; ok {
		return cat
	}
	return CatAll
}
