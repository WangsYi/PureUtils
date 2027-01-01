package purekit

import (
	"context"
	"fmt"
	"image"

	"pureutils/pkg/purekit/core"
)

const (
	// CapClipboardHistory is registered by PureClip to expose recent history
	// items, pending ingestion flush, and change notifications.
	CapClipboardHistory = "clipboard.history"
	// CapImagePreview is registered by PureImage to open image files/buffers
	// and advertise supported formats.
	CapImagePreview = "image.preview"
	// CapImagePin is registered by PureShot to create floating desktop pins.
	CapImagePin = "image.pin"
	// CapVideoPreview is registered by PureVideo to open local videos and
	// advertise supported video extensions.
	CapVideoPreview = "video.preview"
	// CapScreenRecord is registered by PureRecord to start region, window,
	// full-screen, or game recording.
	CapScreenRecord = "screen.record"
	// CapArchiveOpen is registered by PureZip to open archives and advertise
	// supported archive extensions.
	CapArchiveOpen = "archive.open"
	// CapImageOCR is registered by PureShot to recognize text from images.
	CapImageOCR = "image.ocr"
	// CapTextEdit is registered by PureEdit to open files or text buffers in
	// the lightweight code and Markdown editor.
	CapTextEdit = "text.edit"
)

// ClipboardHistoryRequest is the typed request envelope for CapClipboardHistory.
type ClipboardHistoryRequest struct {
	Action    string       `json:"action"` // "flush" | "list_recent" | "load_content" | "subscribe_changed" | "status"
	Limit     int          `json:"limit,omitempty"`
	EntryID   int64        `json:"entryId,omitempty"`
	OnChanged func()       `json:"-"`
}

// HistoryEntry summarizes one clipboard history entry without leaking SQLite details.
type HistoryEntry struct {
	ID            int64              `json:"id"`
	Kind          core.ClipboardKind `json:"kind"`
	Preview       string             `json:"preview"`
	SourceProcess string             `json:"sourceProcess,omitempty"`
}

// ClipboardHistoryResponse is returned by CapClipboardHistory handlers.
type ClipboardHistoryResponse struct {
	Entries     []HistoryEntry         `json:"entries,omitempty"`
	Content     *core.ClipboardContent `json:"content,omitempty"`
	Active      bool                   `json:"active"`
	Monitoring  bool                   `json:"monitoring"`
	Unsubscribe func()                 `json:"-"`
}

// ImagePreviewRequest is the typed request envelope for CapImagePreview.
type ImagePreviewRequest struct {
	Action string      `json:"action"` // "open_path" | "open_image" | "supported_exts" | "toggle_quick_preview" | "quick_preview_path"
	Path   string      `json:"path,omitempty"`
	Title  string      `json:"title,omitempty"`
	Image  image.Image `json:"-"`
}

// ImagePreviewResponse is returned by CapImagePreview handlers.
type ImagePreviewResponse struct {
	Extensions []string `json:"extensions,omitempty"`
}

// ImagePinRequest is the typed request envelope for CapImagePin.
type ImagePinRequest struct {
	Action  string                 `json:"action"` // "pin_image" | "pin_text" | "pin_content"
	Image   image.Image            `json:"-"`
	Text    string                 `json:"text,omitempty"`
	Content *core.ClipboardContent `json:"-"`
	Cascade int                    `json:"cascade,omitempty"`
}

// CallClipboardHistoryFlush flushes debounced clipboard ingestion if PureClip is active.
func CallClipboardHistoryFlush(ctx context.Context, b *Bus) error {
	_, err := b.Call(ctx, CapClipboardHistory, ClipboardHistoryRequest{Action: "flush"})
	return err
}

// CallClipboardHistoryListRecent returns up to limit recent entries and active status.
func CallClipboardHistoryListRecent(ctx context.Context, b *Bus, limit int) (ClipboardHistoryResponse, error) {
	raw, err := b.Call(ctx, CapClipboardHistory, ClipboardHistoryRequest{Action: "list_recent", Limit: limit})
	if err != nil {
		return ClipboardHistoryResponse{}, err
	}
	res, ok := raw.(ClipboardHistoryResponse)
	if !ok {
		return ClipboardHistoryResponse{}, fmt.Errorf("purekit: unexpected %s response type %T", CapClipboardHistory, raw)
	}
	return res, nil
}

// CallClipboardHistoryLoadContent loads a replayable ClipboardContent by EntryID.
func CallClipboardHistoryLoadContent(ctx context.Context, b *Bus, entryID int64) (*core.ClipboardContent, error) {
	raw, err := b.Call(ctx, CapClipboardHistory, ClipboardHistoryRequest{Action: "load_content", EntryID: entryID})
	if err != nil {
		return nil, err
	}
	res, ok := raw.(ClipboardHistoryResponse)
	if !ok {
		return nil, fmt.Errorf("purekit: unexpected %s response type %T", CapClipboardHistory, raw)
	}
	return res.Content, nil
}

// CallClipboardHistorySubscribeChanged subscribes to PureClip history updates.
func CallClipboardHistorySubscribeChanged(ctx context.Context, b *Bus, fn func()) (func(), error) {
	raw, err := b.Call(ctx, CapClipboardHistory, ClipboardHistoryRequest{Action: "subscribe_changed", OnChanged: fn})
	if err != nil {
		return nil, err
	}
	res, ok := raw.(ClipboardHistoryResponse)
	if !ok {
		return nil, fmt.Errorf("purekit: unexpected %s response type %T", CapClipboardHistory, raw)
	}
	if res.Unsubscribe == nil {
		return func() {}, nil
	}
	return res.Unsubscribe, nil
}

// CallImagePreviewPath opens a file or folder path in PureImage.
func CallImagePreviewPath(ctx context.Context, b *Bus, path string) error {
	_, err := b.Call(ctx, CapImagePreview, ImagePreviewRequest{Action: "open_path", Path: path})
	return err
}

// CallImagePreviewImage opens an in-memory image in PureImage.
func CallImagePreviewImage(ctx context.Context, b *Bus, title string, img image.Image) error {
	_, err := b.Call(ctx, CapImagePreview, ImagePreviewRequest{Action: "open_image", Title: title, Image: img})
	return err
}

// CallImagePreviewSupportedExts queries supported image extensions from PureImage.
func CallImagePreviewSupportedExts(ctx context.Context, b *Bus) ([]string, error) {
	raw, err := b.Call(ctx, CapImagePreview, ImagePreviewRequest{Action: "supported_exts"})
	if err != nil {
		return nil, err
	}
	res, ok := raw.(ImagePreviewResponse)
	if !ok {
		return nil, fmt.Errorf("purekit: unexpected %s response type %T", CapImagePreview, raw)
	}
	return res.Extensions, nil
}

// CallImagePreviewToggleQuickPreview asks PureImage to toggle the floating quick preview window.
func CallImagePreviewToggleQuickPreview(ctx context.Context, b *Bus) error {
	_, err := b.Call(ctx, CapImagePreview, ImagePreviewRequest{Action: "toggle_quick_preview"})
	return err
}

// CallImageQuickPreviewPath asks PureImage to toggle or show floating quick preview for a path on disk.
func CallImageQuickPreviewPath(ctx context.Context, b *Bus, path string) error {
	_, err := b.Call(ctx, CapImagePreview, ImagePreviewRequest{Action: "quick_preview_path", Path: path})
	return err
}

// CallImagePinImage asks PureShot to pin an image on the desktop.
func CallImagePinImage(ctx context.Context, b *Bus, img image.Image, cascade int) error {
	_, err := b.Call(ctx, CapImagePin, ImagePinRequest{Action: "pin_image", Image: img, Cascade: cascade})
	return err
}

// CallImagePinText asks PureShot to pin a text card on the desktop.
func CallImagePinText(ctx context.Context, b *Bus, text string, cascade int) error {
	_, err := b.Call(ctx, CapImagePin, ImagePinRequest{Action: "pin_text", Text: text, Cascade: cascade})
	return err
}

// CallImagePinContent asks PureShot to pin ClipboardContent (image or text).
func CallImagePinContent(ctx context.Context, b *Bus, content *core.ClipboardContent, cascade int) error {
	_, err := b.Call(ctx, CapImagePin, ImagePinRequest{Action: "pin_content", Content: content, Cascade: cascade})
	return err
}

// VideoPreviewRequest is the typed request envelope for CapVideoPreview.
type VideoPreviewRequest struct {
	Action string `json:"action"` // "open_path" | "supported_exts"
	Path   string `json:"path,omitempty"`
}

// VideoPreviewResponse is returned by CapVideoPreview handlers.
type VideoPreviewResponse struct {
	Extensions []string `json:"extensions,omitempty"`
}

// CallVideoPreviewPath opens a video file or folder path in PureVideo.
func CallVideoPreviewPath(ctx context.Context, b *Bus, path string) error {
	_, err := b.Call(ctx, CapVideoPreview, VideoPreviewRequest{Action: "open_path", Path: path})
	return err
}

// CallVideoPreviewSupportedExts queries supported video extensions from PureVideo.
func CallVideoPreviewSupportedExts(ctx context.Context, b *Bus) ([]string, error) {
	raw, err := b.Call(ctx, CapVideoPreview, VideoPreviewRequest{Action: "supported_exts"})
	if err != nil {
		return nil, err
	}
	res, ok := raw.(VideoPreviewResponse)
	if !ok {
		return nil, fmt.Errorf("purekit: unexpected %s response type %T", CapVideoPreview, raw)
	}
	return res.Extensions, nil
}

// ScreenRecordRequest is the typed request envelope for CapScreenRecord.
type ScreenRecordRequest struct {
	Action string     `json:"action"` // "region" | "region_rect" | "window" | "screen" | "game"
	Rect   core.RectI `json:"rect,omitempty"`
}

// CallScreenRecordRegion asks PureRecord to start recording inside physical rect.
func CallScreenRecordRegion(ctx context.Context, b *Bus, rect core.RectI) error {
	_, err := b.Call(ctx, CapScreenRecord, ScreenRecordRequest{Action: "region_rect", Rect: rect})
	return err
}

// CallScreenRecordAction asks PureRecord to trigger a recording entry action.
func CallScreenRecordAction(ctx context.Context, b *Bus, action string) error {
	_, err := b.Call(ctx, CapScreenRecord, ScreenRecordRequest{Action: action})
	return err
}

// ArchiveOpenRequest is the typed request envelope for CapArchiveOpen.
type ArchiveOpenRequest struct {
	Action string `json:"action"` // "open_path" | "supported_exts"
	Path   string `json:"path,omitempty"`
}

// ArchiveOpenResponse is returned by CapArchiveOpen handlers.
type ArchiveOpenResponse struct {
	Extensions []string `json:"extensions,omitempty"`
}

// CallArchiveOpenPath opens an archive file inside PureZip.
func CallArchiveOpenPath(ctx context.Context, b *Bus, path string) error {
	_, err := b.Call(ctx, CapArchiveOpen, ArchiveOpenRequest{Action: "open_path", Path: path})
	return err
}

// CallArchiveSupportedExts queries supported archive extensions from PureZip.
func CallArchiveSupportedExts(ctx context.Context, b *Bus) ([]string, error) {
	raw, err := b.Call(ctx, CapArchiveOpen, ArchiveOpenRequest{Action: "supported_exts"})
	if err != nil {
		return nil, err
	}
	res, ok := raw.(ArchiveOpenResponse)
	if !ok {
		return nil, fmt.Errorf("purekit: unexpected %s response type %T", CapArchiveOpen, raw)
	}
	return res.Extensions, nil
}

// ImageOCRRequest is the typed request envelope for CapImageOCR.
type ImageOCRRequest struct {
	Action string      `json:"action"` // "recognize" | "show_window"
	Image  image.Image `json:"-"`
	Engine string      `json:"engine,omitempty"` // ""|"auto"|"windows"|"enhanced"
}

// OCRLine describes one recognized line of text and its image-space bounds.
type OCRLine struct {
	Text       string  `json:"text"`
	X          float32 `json:"x"`
	Y          float32 `json:"y"`
	W          float32 `json:"w"`
	H          float32 `json:"h"`
	Confidence float32 `json:"confidence,omitempty"`
}

// ImageOCRResponse is returned by CapImageOCR handlers.
type ImageOCRResponse struct {
	Text      string    `json:"text"`
	Lines     []OCRLine `json:"lines,omitempty"`
	EngineID  string    `json:"engineId,omitempty"`
	Language  string    `json:"language,omitempty"`
	ElapsedMs int64     `json:"elapsedMs,omitempty"`
}

// CallImageOCRRecognize asks PureShot (or another provider) to run OCR on img.
func CallImageOCRRecognize(ctx context.Context, b *Bus, img image.Image, engine string) (ImageOCRResponse, error) {
	raw, err := b.Call(ctx, CapImageOCR, ImageOCRRequest{
		Action: "recognize",
		Image:  img,
		Engine: engine,
	})
	if err != nil {
		return ImageOCRResponse{}, err
	}
	res, ok := raw.(ImageOCRResponse)
	if !ok {
		return ImageOCRResponse{}, fmt.Errorf("purekit: unexpected %s response type %T", CapImageOCR, raw)
	}
	return res, nil
}

// CallImageOCRShowWindow asks PureShot (or another provider) to open the OCR result window for img.
func CallImageOCRShowWindow(ctx context.Context, b *Bus, img image.Image) error {
	_, err := b.Call(ctx, CapImageOCR, ImageOCRRequest{
		Action: "show_window",
		Image:  img,
	})
	return err
}

// TextEditRequest is the typed request envelope for CapTextEdit.
type TextEditRequest struct {
	Action   string `json:"action"` // "open_path" | "open_text" | "supported_exts"
	Path     string `json:"path,omitempty"`
	Title    string `json:"title,omitempty"`
	Text     string `json:"text,omitempty"`
	Language string `json:"language,omitempty"`
}

// TextEditResponse is returned by CapTextEdit handlers.
type TextEditResponse struct {
	Extensions []string `json:"extensions,omitempty"`
}

// CallTextEditPath opens a file path in PureEdit.
func CallTextEditPath(ctx context.Context, b *Bus, path string) error {
	_, err := b.Call(ctx, CapTextEdit, TextEditRequest{Action: "open_path", Path: path})
	return err
}

// CallTextEditText opens in-memory text in a new PureEdit tab.
func CallTextEditText(ctx context.Context, b *Bus, title, text, language string) error {
	_, err := b.Call(ctx, CapTextEdit, TextEditRequest{
		Action:   "open_text",
		Title:    title,
		Text:     text,
		Language: language,
	})
	return err
}

// CallTextEditSupportedExts queries supported text/code/Markdown extensions from PureEdit.
func CallTextEditSupportedExts(ctx context.Context, b *Bus) ([]string, error) {
	raw, err := b.Call(ctx, CapTextEdit, TextEditRequest{Action: "supported_exts"})
	if err != nil {
		return nil, err
	}
	res, ok := raw.(TextEditResponse)
	if !ok {
		return nil, fmt.Errorf("purekit: unexpected %s response type %T", CapTextEdit, raw)
	}
	return res.Extensions, nil
}
