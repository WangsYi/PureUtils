package pureclip

import (
	"image/color"
	"testing"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/core"
)

func TestRecordHasLink(t *testing.T) {
	cases := []struct {
		name string
		rec  Record
		want bool
	}{
		{
			name: "plain_https_url",
			rec:  Record{Kind: core.KindText, Body: "https://github.com/WangsYi/PureUtils"},
			want: true,
		},
		{
			name: "http_url_in_chinese_sentence",
			rec:  Record{Kind: core.KindText, Body: "查看文档https://example.com/docs?a=1&b=2吧"},
			want: true,
		},
		{
			name: "localhost_port_url",
			rec:  Record{Kind: core.KindText, Body: "server listening at http://localhost:8080/health"},
			want: true,
		},
		{
			name: "ipv6_url",
			rec:  Record{Kind: core.KindText, Body: "http://[2001:db8::1]:8080/api"},
			want: true,
		},
		{
			name: "ftp_url",
			rec:  Record{Kind: core.KindText, Body: "ftp://files.example.com/release.zip"},
			want: true,
		},
		{
			name: "markdown_link",
			rec:  Record{Kind: core.KindText, Body: "[PureUtils](https://pureutils.dev)"},
			want: true,
		},
		{
			name: "uppercase_scheme",
			rec:  Record{Kind: core.KindText, Body: "HTTPS://EXAMPLE.COM/Path"},
			want: true,
		},
		{
			name: "www_domain",
			rec:  Record{Kind: core.KindText, Body: "visit www.example.com/hello"},
			want: true,
		},
		{
			name: "url_only_in_body_not_preview",
			rec:  Record{Kind: core.KindText, Preview: "First line summary", Body: "First line summary\nhttps://example.com/body-only"},
			want: true,
		},
		{
			name: "rich_text_html_anchor_href",
			rec: Record{
				Kind:        core.KindRichText,
				Preview:     "PureUtils Releases",
				Body:        "PureUtils Releases",
				PayloadJSON: EncodePayload(Payload{HTML: `<a href="https://github.com/WangsYi/PureUtils/releases">PureUtils Releases</a>`}),
			},
			want: true,
		},
		{
			name: "rich_text_xmlns_only_not_link",
			rec: Record{
				Kind:        core.KindRichText,
				Preview:     "Office paragraph",
				Body:        "Office paragraph",
				PayloadJSON: EncodePayload(Payload{HTML: `<html xmlns="http://www.w3.org/TR/REC-html40"><body>Office paragraph</body></html>`}),
			},
			want: false,
		},
		{
			name: "plain_text_no_link",
			rec:  Record{Kind: core.KindText, Body: "just normal clipboard text"},
			want: false,
		},
		{
			name: "bare_scheme_without_host",
			rec:  Record{Kind: core.KindText, Body: `if strings.HasPrefix(s, "https://") { return }`},
			want: false,
		},
		{
			name: "prefixed_identifier_not_url",
			rec:  Record{Kind: core.KindText, Body: "my_https://example.com"},
			want: false,
		},
		{
			name: "filename_and_code_dots_not_link",
			rec:  Record{Kind: core.KindText, Body: "README.md config.json fmt.Println(app.go) www.1.2"},
			want: false,
		},
		{
			name: "files_kind_ignored",
			rec:  Record{Kind: core.KindFiles, Preview: "https://example.com", Body: "https://example.com"},
			want: false,
		},
		{
			name: "image_kind_ignored",
			rec:  Record{Kind: core.KindImage, Preview: "https://example.com", Body: "https://example.com"},
			want: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := recordHasLink(tc.rec); got != tc.want {
				t.Fatalf("recordHasLink(%+v) = %v, want %v", tc.rec, got, tc.want)
			}
		})
	}
}

func TestPureClipLinksFilterTab(t *testing.T) {
	h := newTestHost(t, nil)
	p := NewPlugin()
	if err := p.Init(h); err != nil {
		t.Fatal(err)
	}
	if err := p.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = p.Stop() }()

	// Link items
	_ = h.io.Write(&core.ClipboardContent{Text: "https://github.com/WangsYi/PureUtils"})
	h.watcher.Fire()
	h.clip.FlushPending()
	_ = h.io.Write(&core.ClipboardContent{Text: "官方文档：www.example.com/guide"})
	h.watcher.Fire()
	h.clip.FlushPending()
	_ = h.io.Write(&core.ClipboardContent{
		Text: "Release Notes",
		HTML: `<a href="https://github.com/WangsYi/PureUtils/releases">Release Notes</a>`,
	})
	h.watcher.Fire()
	h.clip.FlushPending()

	// Non-link items
	_ = h.io.Write(&core.ClipboardContent{Text: "README.md and fmt.Println(x)"})
	h.watcher.Fire()
	h.clip.FlushPending()
	_ = h.io.Write(&core.ClipboardContent{Files: []string{`D:\docs\index.html`}})
	h.watcher.Fire()
	h.clip.FlushPending()
	_ = h.clip.WriteImage(encodeTestPNG(t, 8, 8, color.RGBA{G: 200, A: 255}), "PureShot")

	hv := newHistoryView(p)
	tt := ui.NewTester(hv.view, historyWidth, historyHeight)
	tt.Frame()

	if err := tt.Click("链接"); err != nil {
		t.Fatalf("click 链接 filter: %v", err)
	}
	tt.Frame()
	if hv.filter != filterLinks {
		t.Fatalf("hv.filter = %d, want %d", hv.filter, filterLinks)
	}
	if len(hv.items) != 3 {
		t.Fatalf("链接 filter items = %d, want 3: %+v", len(hv.items), hv.items)
	}
	for _, it := range hv.items {
		if !recordHasLink(it) {
			t.Fatalf("non-link item leaked into 链接 filter: %+v", it)
		}
	}

	// Query within the Links tab further narrows matches.
	hv.query = "guide"
	hv.applyFilter(true)
	if len(hv.items) != 1 || hv.items[0].Preview != "官方文档：www.example.com/guide" {
		t.Fatalf("query inside 链接 filter got %+v", hv.items)
	}

	// Verify deep search params target text/rich-text rows.
	kind, fav := hv.currentFilterParams()
	if kind == nil || *kind != core.KindText || fav != nil {
		t.Fatalf("currentFilterParams for filterLinks = (%v, %v), want (KindText, nil)", kind, fav)
	}

	// Reopening resets back to filterAll.
	hv.resetForShow(false)
	if hv.filter != filterAll || hv.query != "" || len(hv.items) != 6 {
		t.Fatalf("resetForShow got filter=%d query=%q items=%d, want filter=%d query=\"\" items=6",
			hv.filter, hv.query, len(hv.items), filterAll)
	}
}
