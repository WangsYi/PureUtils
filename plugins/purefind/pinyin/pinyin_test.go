package pinyin

import (
	"testing"
)

func TestASCIIFastPathZeroAlloc(t *testing.T) {
	allocs := testing.AllocsPerRun(50, func() {
		full, init, ok := Convert("PureUtils-1.8.2-setup.exe")
		if ok || full != "" || init != "" {
			t.Fatalf("unexpected result: %q %q %v", full, init, ok)
		}
	})
	if allocs != 0 {
		t.Fatalf("ASCII Convert allocs = %.1f, want 0", allocs)
	}
	if HasHan("hello_world_123.txt") {
		t.Fatal("HasHan should be false for ASCII")
	}
}

func TestCommonChineseFilenames(t *testing.T) {
	cases := []struct {
		in       string
		wantFull string
		wantInit string
	}{
		{"截图工具.png", "jietugongju.png", "jtgj.png"},
		{"屏幕录像.mp4", "pingmuluxiang.mp4", "pmlx.mp4"},
		{"系统监控面板", "xitongjiankongmianban", "xtjkmb"},
		{"压缩包管理.zip", "yasuobaoguanli.zip", "ysbgl.zip"},
		{"文档资料2026.docx", "wendangziliao2026.docx", "wdzl2026.docx"},
		{"代码设计PureFind", "daimashejipurefind", "dmsjpurefind"},
		{"嗯嗯啰嗦沐祺梓轩", "enenluosuomuqizixuan", "eelsmqzx"},
		{"旅游攻略_v2.pdf", "lvyougonglue_v2.pdf", "lygl_v2.pdf"},
	}

	for _, tc := range cases {
		if !HasHan(tc.in) {
			t.Fatalf("HasHan(%q) = false, want true", tc.in)
		}
		full, init, ok := Convert(tc.in)
		if !ok {
			t.Fatalf("Convert(%q) ok = false", tc.in)
		}
		if full != tc.wantFull || init != tc.wantInit {
			t.Errorf("Convert(%q) = (%q, %q), want (%q, %q)", tc.in, full, init, tc.wantFull, tc.wantInit)
		}
	}
}

func TestBoundarySyllables(t *testing.T) {
	samples := []struct {
		r    rune
		want string
	}{
		{'啊', "a"}, {'埃', "ai"}, {'安', "an"}, {'昂', "ang"}, {'奥', "ao"},
		{'八', "ba"}, {'白', "bai"}, {'班', "ban"}, {'帮', "bang"}, {'包', "bao"},
		{'茶', "cha"}, {'大', "da"}, {'发', "fa"}, {'高', "gao"}, {'好', "hao"},
		{'机', "ji"}, {'开', "kai"}, {'来', "lai"}, {'马', "ma"}, {'那', "na"},
		{'拍', "pai"}, {'七', "qi"}, {'人', "ren"}, {'沙', "sha"}, {'他', "ta"},
		{'我', "wo"}, {'西', "xi"}, {'一', "yi"}, {'中', "zhong"}, {'做', "zuo"},
		{'捕', "bu"}, {'充', "chong"}, {'跟', "gen"}, {'耕', "geng"}, {'愧', "kui"},
		{'坤', "kun"}, {'扩', "kuo"}, {'拎', "lin"}, {'玲', "ling"}, {'彭', "peng"},
		{'喷', "pen"}, {'琼', "qiong"}, {'穷', "qiong"}, {'监', "jian"}, {'歼', "jian"},
		{'孙', "sun"}, {'所', "suo"}, {'他', "ta"}, {'爪', "zhua"}, {'拽', "zhuai"},
		{'坐', "zuo"},
	}
	for _, s := range samples {
		got, ok := Lookup(s.r)
		if !ok || got != s.want {
			t.Errorf("Lookup(%c) = (%q, %v), want (%q, true)", s.r, got, ok, s.want)
		}
	}
}
