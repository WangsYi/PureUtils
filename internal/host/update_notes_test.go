package host

import (
	"reflect"
	"testing"
)

func TestSummarizeUpdateNotesBilingualRelease(t *testing.T) {
	body := `> [!NOTE]
> **Beta 预发布测试版本**：可在「设置 → 高级 → 软件更新」中切换渠道。
>
> **Beta Pre-release**: Switch **Update Channel** to **Beta** in *Settings*.

### 更新内容

- **PureShot 截图 / 贴图识别二维码（Beta）**：新增纯 Go、零 cgo 共享包。
- **PureClip 剪贴板历史单项生成二维码（含大小限制）**：限制 2048 字节上限。
- **PureShot 截图与贴图共享取色笔及多格式切换**：支持 HEX / RGB / HSL / HSV。
- **PureShot 截图工具栏精简优化**：全部改为分组纯图标按钮。

---

### Highlights

- **PureShot QR Code Recognition (Beta)**: Added pure-Go QR decoding.
- **PureClip Single-Item QR Code Generator**: Enforces a 2048-byte limit.
- **Shared Screenshot & Pin Color Picker**: Unified sampling and formats.
- **Compact PureShot Capture Toolbar**: Icon-only grouped buttons.

---

**标准安装包 / Standard Installer**: ` + "`PureUtils-1.13.0-beta.2-setup.exe`" + ` (19.5 MB) · SHA-256: abc123
**Changelog**: https://github.com/WangsYi/PureUtils/compare/v1.13.0-beta.1...v1.13.0-beta.2`

	zh, zhTotal := summarizeUpdateNotes(body, false, 3)
	wantZH := []string{
		"PureShot 截图 / 贴图识别二维码（Beta）",
		"PureClip 剪贴板历史单项生成二维码（含大小限制）",
		"PureShot 截图与贴图共享取色笔及多格式切换",
	}
	if zhTotal != 4 || !reflect.DeepEqual(zh, wantZH) {
		t.Fatalf("zh summary = (%v, %d), want (%v, 4)", zh, zhTotal, wantZH)
	}

	en, enTotal := summarizeUpdateNotes(body, true, 3)
	wantEN := []string{
		"PureShot QR Code Recognition (Beta)",
		"PureClip Single-Item QR Code Generator",
		"Shared Screenshot & Pin Color Picker",
	}
	if enTotal != 4 || !reflect.DeepEqual(en, wantEN) {
		t.Fatalf("en summary = (%v, %d), want (%v, 4)", en, enTotal, wantEN)
	}
}

func TestSummarizeUpdateNotesFallbacks(t *testing.T) {
	items, total := summarizeUpdateNotes("Fast update notes", false, 3)
	if total != 1 || !reflect.DeepEqual(items, []string{"Fast update notes"}) {
		t.Fatalf("plain summary = (%v, %d)", items, total)
	}

	onlyNote, n := summarizeUpdateNotes("> [!NOTE]\n> **Beta**: just a callout", false, 3)
	if n != 0 || len(onlyNote) != 0 {
		t.Fatalf("expected empty summary for callout-only body, got (%v, %d)", onlyNote, n)
	}

	withLink, n := summarizeUpdateNotes("- Fixed [updater crash](https://example.com) on `Windows 11`", true, 3)
	if n != 1 || !reflect.DeepEqual(withLink, []string{"Fixed updater crash on Windows 11"}) {
		t.Fatalf("inline markdown cleanup = (%v, %d)", withLink, n)
	}
}
