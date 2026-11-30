//go:build windows

package engine

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const createNoWindow = 0x08000000

// FFmpegBackend uses external ffmpeg.exe / ffprobe.exe for live capture fallback,
// local development testing, and media probing/transcoding when the native DLL
// is not yet installed.
type FFmpegBackend struct {
	ffmpegPath  string
	ffprobePath string
}

// ResolveFFmpegPaths locates ffmpeg.exe and optional sibling ffprobe.exe.
func ResolveFFmpegPaths(explicit string) (ffmpegPath, ffprobePath string) {
	if p := strings.TrimSpace(explicit); p != "" {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			ffmpegPath = p
		}
	}
	if ffmpegPath == "" {
		if p, err := exec.LookPath("ffmpeg.exe"); err == nil {
			ffmpegPath = p
		} else if p, err := exec.LookPath("ffmpeg"); err == nil {
			ffmpegPath = p
		}
	}
	if ffmpegPath == "" {
		return "", ""
	}
	sib := filepath.Join(filepath.Dir(ffmpegPath), "ffprobe.exe")
	if info, err := os.Stat(sib); err == nil && !info.IsDir() {
		ffprobePath = sib
	} else if p, err := exec.LookPath("ffprobe.exe"); err == nil {
		ffprobePath = p
	}
	return ffmpegPath, ffprobePath
}

// NewFFmpegBackend constructs an FFmpegBackend using explicit path or PATH discovery.
func NewFFmpegBackend(explicit string) *FFmpegBackend {
	ff, fp := ResolveFFmpegPaths(explicit)
	return &FFmpegBackend{ffmpegPath: ff, ffprobePath: fp}
}

func (b *FFmpegBackend) Name() string        { return "FFmpeg (gdigrab + libx264)" }
func (b *FFmpegBackend) Available() bool     { return b != nil && b.ffmpegPath != "" }
func (b *FFmpegBackend) SupportsPause() bool { return false }
func (b *FFmpegBackend) SupportsAudio() bool { return false }

func (b *FFmpegBackend) Start(req CaptureRequest) (LiveSession, error) {
	if !b.Available() {
		return nil, errors.New("ffmpeg.exe not found")
	}
	if req.OutputPath == "" {
		return nil, errors.New("empty recording output path")
	}
	fps := req.FPS
	if fps <= 0 {
		fps = 30
	}
	w := EvenFloor(req.Rect.W)
	h := EvenFloor(req.Rect.H)
	if w < 16 || h < 16 {
		return nil, fmt.Errorf("invalid recording dimensions %dx%d", req.Rect.W, req.Rect.H)
	}
	drawMouse := "0"
	if req.IncludeCursor {
		drawMouse = "1"
	}

	args := []string{
		"-y",
		"-f", "gdigrab",
		"-framerate", strconv.Itoa(fps),
		"-draw_mouse", drawMouse,
		"-offset_x", strconv.Itoa(req.Rect.X),
		"-offset_y", strconv.Itoa(req.Rect.Y),
		"-video_size", fmt.Sprintf("%dx%d", w, h),
		"-i", "desktop",
		"-c:v", "libx264",
		"-preset", "veryfast",
		"-tune", "zerolatency",
		"-pix_fmt", "yuv420p",
		"-profile:v", "high",
		"-level:v", "4.1",
		"-fps_mode", "cfr",
		"-r", strconv.Itoa(fps),
	}
	if req.TargetVideoKbps > 0 {
		args = append(args,
			"-b:v", fmt.Sprintf("%dk", req.TargetVideoKbps),
			"-maxrate", fmt.Sprintf("%dk", req.TargetVideoKbps*11/10),
			"-bufsize", fmt.Sprintf("%dk", req.TargetVideoKbps*2),
		)
	} else {
		args = append(args, "-crf", "20")
	}
	args = append(args, "-movflags", "+faststart", req.OutputPath)

	cmd := exec.Command(b.ffmpegPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	return &ffmpegSession{
		cmd:        cmd,
		outputPath: req.OutputPath,
		fps:        fps,
	}, nil
}

type ffmpegSession struct {
	mu         sync.Mutex
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	stderr     bytes.Buffer
	outputPath string
	fps        int
	startedAt  time.Time
	active     bool
	doneCh     chan error
}

func (s *ffmpegSession) Start() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.active || s.cmd == nil {
		return errors.New("ffmpeg session already started or closed")
	}
	stdin, err := s.cmd.StdinPipe()
	if err != nil {
		return err
	}
	s.stdin = stdin
	s.cmd.Stderr = &s.stderr
	if err := s.cmd.Start(); err != nil {
		return err
	}
	s.startedAt = time.Now()
	s.active = true
	s.doneCh = make(chan error, 1)
	go func() {
		s.doneCh <- s.cmd.Wait()
	}()
	return nil
}

func (s *ffmpegSession) SetPaused(bool) error {
	return errors.New("pause not supported by FFmpeg fallback backend")
}

func (s *ffmpegSession) Stop() error {
	s.mu.Lock()
	if !s.active {
		s.mu.Unlock()
		return nil
	}
	stdin := s.stdin
	doneCh := s.doneCh
	cmd := s.cmd
	s.active = false
	s.mu.Unlock()

	if stdin != nil {
		_, _ = io.WriteString(stdin, "q\n")
		_ = stdin.Close()
	}
	select {
	case err := <-doneCh:
		if err != nil {
			if st, serr := os.Stat(s.outputPath); serr == nil && st.Size() > 512 {
				return nil
			}
			return fmt.Errorf("ffmpeg record stop: %w (%s)", err, tailString(s.stderr.String(), 240))
		}
		return nil
	case <-time.After(8 * time.Second):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-doneCh
		return errors.New("ffmpeg record stop timed out")
	}
}

func (s *ffmpegSession) Stats() (LiveStats, error) {
	s.mu.Lock()
	active := s.active
	started := s.startedAt
	fps := s.fps
	s.mu.Unlock()

	var bytesWritten int64
	if st, err := os.Stat(s.outputPath); err == nil {
		bytesWritten = st.Size()
	}
	var elapsedMs int64
	if !started.IsZero() {
		elapsedMs = time.Since(started).Milliseconds()
	}
	return LiveStats{
		ElapsedMs:     elapsedMs,
		BytesWritten:  bytesWritten,
		FramesEncoded: elapsedMs * int64(fps) / 1000,
		Active:        active,
		CaptureMethod: "FFmpeg",
	}, nil
}

func (s *ffmpegSession) Close() {
	_ = s.Stop()
}

func (b *FFmpegBackend) ProbeMedia(path string) (MediaInfo, error) {
	if !b.Available() {
		return MediaInfo{}, errors.New("ffmpeg not available")
	}
	st, err := os.Stat(path)
	if err != nil {
		return MediaInfo{}, err
	}
	info := MediaInfo{
		SizeBytes: st.Size(),
		FastStart: isMP4FastStart(path),
	}
	if b.ffprobePath == "" {
		return info, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.ffprobePath,
		"-v", "quiet",
		"-print_format", "json",
		"-show_format",
		"-show_streams",
		path,
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := cmd.Output()
	if err != nil {
		return info, fmt.Errorf("ffprobe %s: %w", filepath.Base(path), err)
	}
	var parsed struct {
		Format struct {
			Duration string `json:"duration"`
			Size     string `json:"size"`
		} `json:"format"`
		Streams []struct {
			CodecType    string `json:"codec_type"`
			CodecName    string `json:"codec_name"`
			PixFmt       string `json:"pix_fmt"`
			Width        int    `json:"width"`
			Height       int    `json:"height"`
			AvgFrameRate string `json:"avg_frame_rate"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		return info, err
	}
	if d, err := strconv.ParseFloat(strings.TrimSpace(parsed.Format.Duration), 64); err == nil && d > 0 {
		info.DurationSec = d
	}
	for _, s := range parsed.Streams {
		switch s.CodecType {
		case "video":
			if info.Width == 0 {
				info.Width = s.Width
				info.Height = s.Height
				info.VideoCodec = strings.ToLower(s.CodecName)
				info.PixFmt = strings.ToLower(s.PixFmt)
				info.FPS = parseFFprobeRate(s.AvgFrameRate)
			}
		case "audio":
			if !info.HasAudio {
				info.HasAudio = true
				info.AudioCodec = strings.ToLower(s.CodecName)
			}
		}
	}
	return info, nil
}

func (b *FFmpegBackend) TranscodeMP4(ctx context.Context, inPath, outPath string, plan MP4TranscodePlan, _ bool) error {
	if !b.Available() {
		return errors.New("ffmpeg.exe not found")
	}
	w, h := EvenFloor(plan.Width), EvenFloor(plan.Height)
	fps := plan.FPS
	if fps <= 0 {
		fps = 30
	}
	vf := fmt.Sprintf("fps=%d,scale=%d:%d:flags=lanczos", fps, w, h)
	args := []string{
		"-y",
		"-i", inPath,
		"-vf", vf,
		"-c:v", "libx264",
		"-preset", "medium",
		"-profile:v", "high",
		"-level:v", "4.1",
		"-pix_fmt", "yuv420p",
		"-fps_mode", "cfr",
	}
	crf := plan.CRF
	if crf <= 0 {
		crf = 18
	}
	args = append(args, "-crf", strconv.Itoa(crf))
	if plan.VideoKbps > 0 {
		// CRF-capped VBV keeps near-lossless CRF quality on desktop UI while enforcing maxrate ceiling.
		args = append(args,
			"-maxrate", fmt.Sprintf("%dk", plan.VideoKbps),
			"-bufsize", fmt.Sprintf("%dk", max(plan.VideoKbps, plan.VideoKbps*3/2)),
		)
	}
	if plan.AudioKbps > 0 {
		args = append(args, "-c:a", "aac", "-b:a", fmt.Sprintf("%dk", plan.AudioKbps), "-ac", "2")
	} else {
		args = append(args, "-an")
	}
	args = append(args, "-movflags", "+faststart", outPath)

	return b.runCommand(ctx, args)
}

func (b *FFmpegBackend) TranscodeGIF(ctx context.Context, inPath, outPath string, plan GIFTranscodePlan) error {
	if !b.Available() {
		return errors.New("ffmpeg.exe not found")
	}
	fps := plan.FPS
	if fps <= 0 {
		fps = 12
	}
	colors := plan.MaxColors
	if colors < 16 {
		colors = 128
	}
	w, h := EvenFloor(plan.Width), EvenFloor(plan.Height)
	fc := fmt.Sprintf("[0:v]fps=%d,scale=%d:%d:flags=lanczos+accurate_rnd+full_chroma_int,split[s0][s1];[s0]palettegen=max_colors=%d:stats_mode=full[p];[s1][p]paletteuse=dither=sierra2_4a:diff_mode=rectangle", fps, w, h, colors)
	args := []string{
		"-y",
		"-i", inPath,
		"-filter_complex", fc,
		"-loop", "0",
		outPath,
	}
	return b.runCommand(ctx, args)
}

func (b *FFmpegBackend) runCommand(ctx context.Context, args []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	cmd := exec.CommandContext(ctx, b.ffmpegPath, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("ffmpeg failed: %w (%s)", err, tailString(stderr.String(), 320))
	}
	return nil
}

func parseFFprobeRate(s string) float64 {
	num, den, ok := strings.Cut(strings.TrimSpace(s), "/")
	if !ok {
		v, _ := strconv.ParseFloat(strings.TrimSpace(s), 64)
		return v
	}
	n, err1 := strconv.ParseFloat(num, 64)
	d, err2 := strconv.ParseFloat(den, 64)
	if err1 != nil || err2 != nil || d <= 0 {
		return 0
	}
	return n / d
}

// isMP4FastStart inspects top-level ISO BMFF atoms to verify moov precedes mdat.
func isMP4FastStart(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()

	var hdr [16]byte
	var offset int64
	for i := 0; i < 32; i++ {
		if _, err := f.ReadAt(hdr[:8], offset); err != nil {
			return false
		}
		sz := int64(binary.BigEndian.Uint32(hdr[:4]))
		tag := string(hdr[4:8])
		switch tag {
		case "moov":
			return true
		case "mdat":
			return false
		}
		if sz == 1 {
			if _, err := f.ReadAt(hdr[8:16], offset+8); err != nil {
				return false
			}
			sz = int64(binary.BigEndian.Uint64(hdr[8:16]))
		}
		if sz < 8 {
			return false
		}
		offset += sz
	}
	return false
}

func tailString(s string, maxLen int) string {
	s = strings.TrimSpace(s)
	if len(s) <= maxLen {
		return s
	}
	return s[len(s)-maxLen:]
}
