//go:build windows

package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
)

// ExportResult captures metadata for a finished recording / conversion artifact.
type ExportResult struct {
	OutputPath        string
	PresetID          string
	Format            string
	SizeBytes         int64
	DurationSec       float64
	Width             int
	Height            int
	Transcoded        bool
	PassThrough       bool
	CopiedToClipboard bool
	OversizedWarning  string
	EngineName        string
}

// BuildOutputPath expands pattern with extension inside folder, ensuring parent dir exists and avoiding collisions.
func BuildOutputPath(folder, pattern, ext string) (string, error) {
	if strings.TrimSpace(folder) == "" {
		return "", errors.New("empty recording save folder")
	}
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	name := core.BuildFileName(pattern, ext)
	return core.UniquePath(folder, filepath.Join(folder, name)), nil
}

// FinishAndConvert inspects rawPath and converts/remuxes/copies it into destPath
// according to preset's WeChat compatibility constraints.
func FinishAndConvert(
	ctx context.Context,
	backend Backend,
	rawPath string,
	destPath string,
	preset Preset,
	preferHW bool,
	onProgress func(stage string),
) (*ExportResult, error) {
	if backend == nil {
		return nil, errors.New(i18n.S("未检测到可用录屏与转码引擎", "No recording/transcoding engine available"))
	}
	if strings.TrimSpace(rawPath) == "" || strings.TrimSpace(destPath) == "" {
		return nil, errors.New("invalid source or destination path")
	}
	rawStat, err := os.Stat(rawPath)
	if err != nil {
		return nil, fmt.Errorf("stat raw recording: %w", err)
	}
	if rawStat.Size() == 0 {
		return nil, errors.New("recorded file is empty")
	}
	if err := os.MkdirAll(filepath.Dir(destPath), 0o755); err != nil {
		return nil, err
	}

	if onProgress != nil {
		onProgress(i18n.S("正在分析录制文件参数…", "Analyzing recorded media…"))
	}
	info, err := backend.ProbeMedia(rawPath)
	if err != nil {
		info = MediaInfo{SizeBytes: rawStat.Size(), DurationSec: 1.0}
	}
	if info.SizeBytes <= 0 {
		info.SizeBytes = rawStat.Size()
	}

	res := &ExportResult{
		OutputPath:  destPath,
		PresetID:    preset.ID,
		Format:      preset.Format,
		DurationSec: info.DurationSec,
		Width:       info.Width,
		Height:      info.Height,
		EngineName:  backend.Name(),
	}

	if preset.Format == "gif" {
		plans := ComputeGIFPlans(info.Width, info.Height, info.DurationSec, preset)
		var lastErr error
		var finalSize int64
		var chosen GIFTranscodePlan
		tmpOut := destPath + ".tmp.gif"
		defer func() { _ = os.Remove(tmpOut) }()

		for i, plan := range plans {
			if ctx != nil && ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if onProgress != nil {
				onProgress(i18n.F("正在生成调色板动图 (%dx%d @ %dfps)...", "Generating palette GIF (%dx%d @ %dfps)...", plan.Width, plan.Height, plan.FPS))
			}
			_ = os.Remove(tmpOut)
			if err := backend.TranscodeGIF(ctx, rawPath, tmpOut, plan); err != nil {
				lastErr = err
				continue
			}
			st, serr := os.Stat(tmpOut)
			if serr != nil || st.Size() == 0 {
				lastErr = fmt.Errorf("gif output missing after attempt %d", i+1)
				continue
			}
			finalSize = st.Size()
			chosen = plan
			if preset.MaxBytes <= 0 || finalSize <= preset.MaxBytes {
				break
			}
		}
		if finalSize == 0 {
			if lastErr != nil {
				return nil, lastErr
			}
			return nil, errors.New("GIF conversion produced no output")
		}
		if err := moveOrReplaceFile(tmpOut, destPath); err != nil {
			return nil, err
		}
		res.SizeBytes = finalSize
		res.Width = chosen.Width
		res.Height = chosen.Height
		res.Transcoded = true
		if preset.MaxBytes > 0 && finalSize > preset.MaxBytes {
			res.OversizedWarning = i18n.F("视频较长，最小压缩仍为 %.1f MB（超出预设上限）", "Clip is long; smallest GIF is %.1f MB (above target)", float64(finalSize)/(1024*1024))
		}
		return res, nil
	}

	// MP4 path: zero-wait pass-through if already compliant.
	if IsMP4Compliant(info, preset) || (preset.MaxBytes == 0 && strings.EqualFold(info.VideoCodec, "h264") && strings.EqualFold(info.PixFmt, "yuv420p") && info.FastStart) {
		if !sameCleanPath(rawPath, destPath) {
			if err := copyFile(rawPath, destPath); err != nil {
				return nil, err
			}
		}
		st, _ := os.Stat(destPath)
		if st != nil {
			res.SizeBytes = st.Size()
		} else {
			res.SizeBytes = info.SizeBytes
		}
		res.PassThrough = true
		return res, nil
	}

	// Transcode MP4 cleanly for WeChat compatibility & byte budget.
	if onProgress != nil {
		onProgress(i18n.F("正在按「%s」压缩转码…", "Converting for %s…", preset.ShortTitle()))
	}
	tmpOut := destPath + ".tmp.mp4"
	defer func() { _ = os.Remove(tmpOut) }()

	plan := ComputeMP4Plan(info.Width, info.Height, int(info.FPS+0.5), info.DurationSec, preset, info.HasAudio, 0.92)
	if err := backend.TranscodeMP4(ctx, rawPath, tmpOut, plan, preferHW); err != nil {
		return nil, err
	}
	st, err := os.Stat(tmpOut)
	if err != nil {
		return nil, err
	}

	if preset.MaxBytes > 0 && st.Size() > preset.MaxBytes {
		if onProgress != nil {
			onProgress(i18n.S("体积略超上限，正在二次精调码率…", "Tightening bitrate to fit WeChat limit…"))
		}
		_ = os.Remove(tmpOut)
		retryPlan := ComputeMP4Plan(info.Width, info.Height, int(info.FPS+0.5), info.DurationSec, preset, info.HasAudio, 0.80)
		if err := backend.TranscodeMP4(ctx, rawPath, tmpOut, retryPlan, preferHW); err != nil {
			return nil, err
		}
		st, err = os.Stat(tmpOut)
		if err != nil {
			return nil, err
		}
		plan = retryPlan
	}

	if err := moveOrReplaceFile(tmpOut, destPath); err != nil {
		return nil, err
	}
	res.SizeBytes = st.Size()
	res.Width = plan.Width
	res.Height = plan.Height
	res.Transcoded = true
	if preset.MaxBytes > 0 && res.SizeBytes > preset.MaxBytes {
		res.OversizedWarning = i18n.F("当前为 %.1f MB，略高于微信直发建议上限", "%.1f MB exceeds recommended WeChat direct limit", float64(res.SizeBytes)/(1024*1024))
	}
	return res, nil
}

func sameCleanPath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

func moveOrReplaceFile(src, dst string) error {
	_ = os.Remove(dst)
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	if err := copyFile(src, dst); err != nil {
		return err
	}
	_ = os.Remove(src)
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}
