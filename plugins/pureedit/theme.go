package pureedit

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/editor"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/richtext"

	pureui "pureutils/pkg/purekit/ui"
)

func buildEditorTheme(pal pureui.Palette, t *ui.Theme) *editor.Theme {
	ct := editor.DefaultTheme(t)
	if pal.Vibrant {
		ct.Background = ui.Transparent
	} else {
		ct.Background = pal.Bg
	}
	ct.Text = pal.Text
	ct.LineNumber = pal.TextMuted.Alpha(0.75)
	ct.ActiveLineNumber = pal.Text
	ct.Cursor = pal.Accent
	ct.Selection = pal.Accent.Alpha(0.24)
	ct.InactiveSelection = pal.Accent.Alpha(0.12)
	ct.IndentGuide = pal.Border
	ct.ActiveIndentGuide = pal.TextMuted.Alpha(0.55)
	ct.WrapGuide = pal.Border
	ct.Whitespace = pal.TextMuted.Alpha(0.42)
	if pal.Dark {
		ct.ActiveLine = ui.RGBA(255, 255, 255, 0.045)
		ct.MatchingBracket = ui.RGBA(255, 255, 255, 0.36)
	} else {
		ct.ActiveLine = ui.RGBA(0, 0, 0, 0.035)
		ct.MatchingBracket = ui.RGBA(0, 0, 0, 0.28)
	}
	return ct
}

func buildMarkdownTheme(pal pureui.Palette, t *ui.Theme, codeTheme *editor.Theme, fontSize float32) *markdown.Theme {
	if fontSize <= 0 {
		fontSize = 14
	}
	codeBg := pal.CardBg
	if pal.Vibrant {
		if pal.Dark {
			codeBg = ui.RGBA(255, 255, 255, 0.055)
		} else {
			codeBg = ui.RGBA(0, 0, 0, 0.04)
		}
	}
	th := markdown.DefaultTheme(t)
	th.FontSize = fontSize
	th.LineHeight = 1.62
	th.Text = pal.Text
	th.Muted = pal.TextMuted
	th.Link = pal.Accent
	th.CodeBackground = codeBg
	th.CodeBlockBackground = codeBg
	th.CodeBlockBorder = pal.Border
	th.CodeColors = codeTheme
	th.QuoteBar = pal.Accent
	th.QuoteText = pal.TextSecondary
	th.Rule = pal.Border
	th.TableBorder = pal.Border
	th.TableHeader = codeBg
	th.Checkbox = pal.Accent
	return th
}

func buildRichTextTheme(pal pureui.Palette, t *ui.Theme) *richtext.Theme {
	th := richtext.DefaultTheme(t)
	th.Text = pal.Text
	th.Muted = pal.TextMuted
	th.Link = pal.Accent
	th.Caret = pal.Accent
	th.Selection = pal.Accent.Alpha(0.24)
	th.QuoteBar = pal.Accent
	th.QuoteText = pal.TextSecondary
	th.Checkbox = pal.Accent
	th.Marker = pal.TextMuted
	if pal.Dark {
		th.CodeBackground = ui.RGBA(255, 255, 255, 0.09)
		th.CodeBlockBackground = ui.RGBA(255, 255, 255, 0.055)
	} else {
		th.CodeBackground = ui.RGBA(0, 0, 0, 0.055)
		th.CodeBlockBackground = ui.RGBA(0, 0, 0, 0.04)
	}
	th.ParagraphSpacing = 0.55
	return th
}
