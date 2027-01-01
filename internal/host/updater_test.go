package host

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/egoist/mygo/ui"

	"pureutils/pkg/purekit/config"
	"pureutils/pkg/purekit/core"
	"pureutils/pkg/purekit/i18n"
)

func buildFakeSetupEXE(size int, fill byte) ([]byte, string) {
	if size < 4096 {
		size = 4096
	}
	b := make([]byte, size)
	b[0] = 'M'
	b[1] = 'Z'
	for i := 2; i < len(b); i++ {
		b[i] = fill
	}
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:])
}

func TestUpdaterAPICheckDownloadInstallAndMirrors(t *testing.T) {
	setupBytes, setupSHA := buildFakeSetupEXE(8192, 0x5A)

	var srvURL string
	var mirrorHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/latest":
			fmt.Fprintf(w, `{
				"tag_name": "v1.2.0",
				"name": "PureUtils v1.2.0",
				"body": "新增 PureVideo 极速视频与自动更新功能",
				"html_url": "%s/releases/tag/v1.2.0",
				"assets": [
					{
						"name": "PureUtils-1.2.0-setup.exe",
						"size": %d,
						"digest": "sha256:%s",
						"browser_download_url": "%s/asset/PureUtils-1.2.0-setup.exe"
					}
				]
			}`, srvURL, len(setupBytes), setupSHA, srvURL)
		case "/ghproxy/asset/PureUtils-1.2.0-setup.exe":
			mirrorHits++
			// Simulate mirror outage so SourceAuto seamlessly falls back to ghfast/direct.
			http.Error(w, "bad gateway", http.StatusBadGateway)
		case "/ghfast/" + srvURL + "/asset/PureUtils-1.2.0-setup.exe",
			"/ghproxy/" + srvURL + "/asset/PureUtils-1.2.0-setup.exe":
			mirrorHits++
			if strings.HasPrefix(r.URL.Path, "/ghproxy/") {
				http.Error(w, "mirror down", http.StatusBadGateway)
				return
			}
			_, _ = w.Write(setupBytes)
		case "/asset/PureUtils-1.2.0-setup.exe":
			_, _ = w.Write(setupBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	var mu sync.Mutex
	var notified []string
	var installedPkg, installedExe string
	var quitCalled bool

	dataDir := filepath.Join(t.TempDir(), "updates")
	fakeExe := filepath.Join(t.TempDir(), "PureUtils.exe")
	u := NewUpdater(UpdaterOptions{
		CurrentVersion: "1.0.0",
		DataDir:        dataDir,
		ExePath:        fakeExe,
		APIURL:         srvURL + "/api/latest",
		MirrorPrefixes: map[string]string{
			UpdateSourceGHProxy: srvURL + "/ghproxy/",
			UpdateSourceGHFast:  srvURL + "/ghfast/",
		},
		MinAssetBytes: 1024,
		LaunchInstallerFn: func(installerPath, currentExe string) error {
			installedPkg = installerPath
			installedExe = currentExe
			return nil
		},
		OnNotify: func(title, body string) {
			mu.Lock()
			notified = append(notified, title+" | "+body)
			mu.Unlock()
		},
		OnQuit: func() {
			quitCalled = true
		},
	})

	cfg := config.DefaultHostConfig().Update
	snap, err := u.Check(context.Background(), cfg, false)
	if err != nil {
		t.Fatalf("Check failed: %v", err)
	}
	if snap.Status != UpdateAvailable || snap.Release == nil || snap.Release.TagName != "v1.2.0" {
		t.Fatalf("unexpected snapshot after Check: %+v", snap)
	}
	if snap.Release.AssetSHA256 != setupSHA {
		t.Fatalf("AssetSHA256 = %q, want %q", snap.Release.AssetSHA256, setupSHA)
	}
	if u.ShouldAutoCheck(24*time.Hour, time.Now()) {
		t.Fatal("ShouldAutoCheck should be false immediately after check")
	}

	mu.Lock()
	if len(notified) != 1 {
		t.Fatalf("expected 1 background availability notification, got %v", notified)
	}
	mu.Unlock()

	if err := u.Download(context.Background(), UpdateSourceAuto); err != nil {
		t.Fatalf("Download(SourceAuto) failed: %v", err)
	}
	if mirrorHits == 0 {
		t.Fatal("expected SourceAuto to hit configured mirror prefixes")
	}
	snap = u.Snapshot()
	if snap.Status != UpdateReady || snap.DownloadedPath == "" {
		t.Fatalf("expected UpdateReady, got %+v", snap)
	}

	if err := u.InstallAndRestart(); err != nil {
		t.Fatalf("InstallAndRestart: %v", err)
	}
	if !quitCalled || installedPkg != snap.DownloadedPath || installedExe != fakeExe {
		t.Fatalf("InstallAndRestart state: quit=%v pkg=%q exe=%q", quitCalled, installedPkg, installedExe)
	}
}

func TestUpdaterRedirectFallbackSHA256RejectAndCleanup(t *testing.T) {
	setupBytes, setupSHA := buildFakeSetupEXE(4096, 0x33)

	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api-forbidden":
			http.Error(w, "rate limit exceeded", http.StatusForbidden)
		case "/releases/latest":
			w.Header().Set("Location", srvURL+"/WangsYi/PureUtils/releases/tag/v1.3.0")
			w.WriteHeader(http.StatusFound)
		case "/bad-sha":
			bad := make([]byte, 4096)
			bad[0], bad[1] = 'M', 'Z'
			_, _ = w.Write(bad)
		case "/not-pe":
			_, _ = w.Write([]byte("html rate limit page instead of exe payload"))
		case "/good":
			_, _ = w.Write(setupBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	dataDir := filepath.Join(t.TempDir(), "updates")
	u := NewUpdater(UpdaterOptions{
		CurrentVersion: "1.2.0",
		DataDir:        dataDir,
		APIURL:         srvURL + "/api-forbidden",
		ReleasePageURL: srvURL + "/releases/latest",
		MirrorPrefixes: map[string]string{
			UpdateSourceGHProxy: "",
			UpdateSourceGHFast:  "",
		},
		MinAssetBytes: 1024,
	})

	snap, err := u.Check(context.Background(), config.UpdateConfig{DownloadSource: UpdateSourceGitHub}, true)
	if err != nil {
		t.Fatalf("Check with HTML redirect fallback failed: %v", err)
	}
	if snap.Status != UpdateAvailable || snap.Release == nil || snap.Release.TagName != "v1.3.0" {
		t.Fatalf("redirect fallback snapshot = %+v", snap)
	}
	if snap.Release.AssetName != "PureUtils-1.3.0-setup.exe" {
		t.Fatalf("AssetName = %q", snap.Release.AssetName)
	}

	// Reject corrupted SHA-256 download.
	u.mu.Lock()
	u.snap.Release.AssetURL = srvURL + "/bad-sha"
	u.snap.Release.AssetSHA256 = setupSHA
	u.mu.Unlock()
	if err := u.Download(context.Background(), UpdateSourceGitHub); err == nil {
		t.Fatal("expected SHA-256 mismatch error")
	}

	// Reject non-PE HTML error payload.
	u.mu.Lock()
	u.snap.Release.AssetURL = srvURL + "/not-pe"
	u.snap.Release.AssetSHA256 = ""
	u.mu.Unlock()
	if err := u.Download(context.Background(), UpdateSourceGitHub); err == nil {
		t.Fatal("expected invalid PE/size rejection")
	}

	// Succeed on valid download, then test CleanupOldDownloads removes old installers & .part files.
	u.mu.Lock()
	u.snap.Release.AssetURL = srvURL + "/good"
	u.snap.Release.AssetSHA256 = setupSHA
	u.mu.Unlock()
	if err := u.Download(context.Background(), UpdateSourceGitHub); err != nil {
		t.Fatalf("valid download failed: %v", err)
	}
	oldFile := filepath.Join(dataDir, "PureUtils-1.0.0-setup.exe")
	partFile := filepath.Join(dataDir, "PureUtils-1.3.0-setup.exe.part")
	_ = os.WriteFile(oldFile, []byte("MZold"), 0o600)
	_ = os.WriteFile(partFile, []byte("part"), 0o600)
	u.CleanupOldDownloads()
	if _, err := os.Stat(oldFile); !os.IsNotExist(err) {
		t.Fatal("expected obsolete installer cleaned up")
	}
	if _, err := os.Stat(partFile); !os.IsNotExist(err) {
		t.Fatal("expected .part file cleaned up")
	}
	if _, err := os.Stat(filepath.Join(dataDir, "PureUtils-1.3.0-setup.exe")); err != nil {
		t.Fatalf("expected newer v1.3.0 installer preserved: %v", err)
	}
}

func TestUpdaterUpToDateAndSettingsCardUI(t *testing.T) {
	setupBytes, setupSHA := buildFakeSetupEXE(4096, 0x11)
	curVer := core.ShortVersion(core.AppVersion)
	const newerVer = "99.0.0"
	const newerTag = "v99.0.0"
	var srvURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/same":
			fmt.Fprintf(w, `{"tag_name":"v%s","assets":[{"name":"PureUtils-%s-setup.exe","size":%d,"browser_download_url":"%s/setup.exe"}]}`, curVer, curVer, len(setupBytes), srvURL)
		case "/api/newer":
			fmt.Fprintf(w, `{"tag_name":"%s","body":"Fast update notes","assets":[{"name":"PureUtils-%s-setup.exe","size":%d,"digest":"sha256:%s","browser_download_url":"%s/setup.exe"}]}`, newerTag, newerVer, len(setupBytes), setupSHA, srvURL)
		case "/setup.exe":
			_, _ = w.Write(setupBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	a := testHostWithModules(t, CompiledModules(), nil, nil)
	a.updater.apiURL = srvURL + "/api/same"
	a.updater.minAssetBytes = 1024

	snap, err := a.updater.Check(context.Background(), a.HostConfig().Update, true)
	if err != nil || snap.Status != UpdateUpToDate {
		t.Fatalf("same-version Check = (%+v, %v), want UpdateUpToDate", snap, err)
	}

	a.updater.apiURL = srvURL + "/api/newer"
	snap, err = a.updater.Check(context.Background(), a.HostConfig().Update, true)
	if err != nil || snap.Status != UpdateAvailable {
		t.Fatalf("newer Check = (%+v, %v), want UpdateAvailable", snap, err)
	}

	v := newSettingsView(a, "advanced")
	tt := ui.NewTester(v.view, 860, 640)
	tt.Frame()
	if !tt.HasText("软件更新") || !tt.HasText("发现新版本 "+newerTag) {
		t.Fatalf("expected Software Update card in Settings > Advanced, texts=%v", tt.Texts())
	}
	if err := tt.Click("忽略此版本"); err != nil {
		t.Fatalf("click skip version: %v", err)
	}
	tt.Frame()
	if got := a.HostConfig().Update.SkippedVersion; got != newerTag {
		t.Fatalf("SkippedVersion = %q, want %s", got, newerTag)
	}

	if err := tt.Click("开关：自动下载更新"); err != nil {
		t.Fatalf("toggle AutoDownload: %v", err)
	}
	tt.Frame()
	if err := tt.Click("测试版 (Beta)"); err != nil {
		t.Fatalf("switch update channel to beta: %v", err)
	}
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("save settings: %v", err)
	}
	tt.Frame()
	if !a.HostConfig().Update.AutoDownload {
		t.Fatal("expected Update.AutoDownload=true persisted")
	}
	if got := a.HostConfig().Update.Channel; got != UpdateChannelBeta {
		t.Fatalf("Update.Channel = %q, want %q", got, UpdateChannelBeta)
	}
	if err := tt.Click("稳定版"); err != nil {
		t.Fatalf("switch update channel back to stable: %v", err)
	}
	tt.Frame()
	if err := tt.Click("保存"); err != nil {
		t.Fatalf("save settings after switching back to stable: %v", err)
	}
	tt.Frame()
	if got := a.HostConfig().Update.Channel; got != UpdateChannelStable {
		t.Fatalf("Update.Channel after switching back = %q, want %q", got, UpdateChannelStable)
	}
}

func TestUpdaterBetaChannelAPISelectionAndFallback(t *testing.T) {
	setupBytes, setupSHA := buildFakeSetupEXE(4096, 0x42)
	var srvURL string
	var includeFinal bool
	var apiForbidden bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/latest":
			fmt.Fprintf(w, `{
				"tag_name": "v1.7.1",
				"name": "PureUtils v1.7.1",
				"assets": [{
					"name": "PureUtils-1.7.1-setup.exe",
					"size": %d,
					"digest": "sha256:%s",
					"browser_download_url": "%s/setup.exe"
				}]
			}`, len(setupBytes), setupSHA, srvURL)
		case "/api/releases":
			if apiForbidden {
				http.Error(w, "rate limit", http.StatusForbidden)
				return
			}
			extra := ""
			if includeFinal {
				extra = fmt.Sprintf(`,{
					"tag_name": "v1.8.0",
					"name": "PureUtils v1.8.0",
					"prerelease": false,
					"assets": [{
						"name": "PureUtils-1.8.0-setup.exe",
						"size": %d,
						"digest": "sha256:%s",
						"browser_download_url": "%s/setup-final.exe"
					}]
				}`, len(setupBytes), setupSHA, srvURL)
			}
			fmt.Fprintf(w, `[
				{
					"tag_name": "v9.0.0-beta.1",
					"draft": true,
					"prerelease": true,
					"assets": [{
						"name": "PureUtils-9.0.0-beta.1-setup.exe",
						"size": %d,
						"browser_download_url": "%s/setup.exe"
					}]
				},
				{
					"tag_name": "purerecord-engine",
					"prerelease": true,
					"assets": [{
						"name": "purerecord-engine-x64.7z",
						"size": %d,
						"browser_download_url": "%s/dep.7z"
					}]
				},
				{
					"tag_name": "pureimage-codecs",
					"prerelease": true,
					"assets": [{
						"name": "pureimage-codecs-x64.7z",
						"size": %d,
						"browser_download_url": "%s/dep2.7z"
					}]
				},
				{
					"tag_name": "v1.7.1",
					"prerelease": false,
					"assets": [{
						"name": "PureUtils-1.7.1-setup.exe",
						"size": %d,
						"digest": "sha256:%s",
						"browser_download_url": "%s/setup.exe"
					}]
				},
				{
					"tag_name": "v1.8.0-beta.1",
					"prerelease": true,
					"assets": [{
						"name": "PureUtils-1.8.0-beta.1-setup.exe",
						"size": %d,
						"digest": "sha256:%s",
						"browser_download_url": "%s/setup-b1.exe"
					}]
				},
				{
					"tag_name": "v1.8.0-beta.2",
					"prerelease": true,
					"assets": [{
						"name": "PureUtils-1.8.0-beta.2-setup.exe",
						"size": %d,
						"digest": "sha256:%s",
						"browser_download_url": "%s/setup-b2.exe"
					}]
				}%s
			]`, len(setupBytes), srvURL, len(setupBytes), srvURL, len(setupBytes), srvURL,
				len(setupBytes), setupSHA, srvURL,
				len(setupBytes), setupSHA, srvURL,
				len(setupBytes), setupSHA, srvURL, extra)
		case "/releases":
			fmt.Fprint(w, `<html><body>
				<a href="/WangsYi/PureUtils/releases/tag/purerecord-engine">dep</a>
				<a href="/WangsYi/PureUtils/releases/tag/v1.7.1">v1.7.1</a>
				<a href="/WangsYi/PureUtils/releases/tag/v1.8.0-beta.1">v1.8.0-beta.1</a>
			</body></html>`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	srvURL = srv.URL

	u := NewUpdater(UpdaterOptions{
		CurrentVersion:  "1.7.1",
		DataDir:         filepath.Join(t.TempDir(), "updates"),
		APIURL:          srvURL + "/api/latest",
		ReleasesAPIURL:  srvURL + "/api/releases",
		ReleasesPageURL: srvURL + "/releases",
		MirrorPrefixes: map[string]string{
			UpdateSourceGHProxy: "",
			UpdateSourceGHFast:  "",
		},
		MinAssetBytes: 1024,
	})

	// Beta channel skips draft + dependency pre-releases and picks highest beta (v1.8.0-beta.2).
	snap, err := u.Check(context.Background(), config.UpdateConfig{
		Channel:        UpdateChannelBeta,
		DownloadSource: UpdateSourceGitHub,
	}, true)
	if err != nil {
		t.Fatalf("Beta Check failed: %v", err)
	}
	if snap.Status != UpdateAvailable || snap.Release == nil || snap.Release.TagName != "v1.8.0-beta.2" || !snap.Release.Prerelease {
		t.Fatalf("unexpected Beta snapshot: %+v", snap)
	}

	// Beta channel also picks a newer stable release (v1.8.0 > v1.8.0-beta.2).
	includeFinal = true
	snap, err = u.Check(context.Background(), config.UpdateConfig{
		Channel:        UpdateChannelBeta,
		DownloadSource: UpdateSourceGitHub,
	}, true)
	if err != nil {
		t.Fatalf("Beta->Stable Check failed: %v", err)
	}
	if snap.Status != UpdateAvailable || snap.Release == nil || snap.Release.TagName != "v1.8.0" || snap.Release.Prerelease {
		t.Fatalf("expected v1.8.0 stable selected on beta channel: %+v", snap)
	}
	includeFinal = false

	// Switching from v1.8.0-beta.1 to stable (v1.7.1) must not downgrade.
	uBeta := NewUpdater(UpdaterOptions{
		CurrentVersion:  "1.8.0-beta.1",
		DataDir:         filepath.Join(t.TempDir(), "updates2"),
		APIURL:          srvURL + "/api/latest",
		ReleasesAPIURL:  srvURL + "/api/releases",
		ReleasesPageURL: srvURL + "/releases",
		MirrorPrefixes: map[string]string{
			UpdateSourceGHProxy: "",
			UpdateSourceGHFast:  "",
		},
		MinAssetBytes: 1024,
	})
	snapStable, err := uBeta.Check(context.Background(), config.UpdateConfig{
		Channel:        UpdateChannelStable,
		DownloadSource: UpdateSourceGitHub,
	}, true)
	if err != nil || snapStable.Status != UpdateUpToDate {
		t.Fatalf("expected UpdateUpToDate when switching from beta to older stable, got (%+v, %v)", snapStable, err)
	}

	// When GitHub Releases API returns 403, Beta HTML fallback skips dependency tags and picks v1.8.0-beta.1.
	apiForbidden = true
	snapFB, err := u.Check(context.Background(), config.UpdateConfig{
		Channel:        UpdateChannelBeta,
		DownloadSource: UpdateSourceGitHub,
	}, true)
	if err != nil {
		t.Fatalf("Beta HTML fallback failed: %v", err)
	}
	if snapFB.Status != UpdateAvailable || snapFB.Release == nil || snapFB.Release.TagName != "v1.8.0-beta.1" || !snapFB.Release.Prerelease {
		t.Fatalf("unexpected Beta HTML fallback snapshot: %+v", snapFB)
	}
}

func TestSelectReleaseAssetPrefersStandardOverFull(t *testing.T) {
	assets := []githubReleaseAsset{
		{Name: "SHA256SUMS.txt"},
		{Name: "PureUtils-1.10.3-setup-full.exe"},
		{Name: "PureUtils-1.10.3-setup.exe"},
	}
	got, ok := selectReleaseAsset(assets, "v1.10.3", `C:\Users\demo\AppData\Local\Programs\PureUtils\PureUtils.exe`)
	if !ok || got.Name != "PureUtils-1.10.3-setup.exe" {
		t.Fatalf("expected standard setup first, got (%+v, %v)", got, ok)
	}

	// Even if a legacy -full-setup.exe name is listed before -setup.exe, still prefer standard.
	assets2 := []githubReleaseAsset{
		{Name: "PureUtils-1.10.3-full-setup.exe"},
		{Name: "PureUtils-1.10.3-setup.exe"},
	}
	got2, ok2 := selectReleaseAsset(assets2, "v1.10.3", "")
	if !ok2 || got2.Name != "PureUtils-1.10.3-setup.exe" {
		t.Fatalf("expected standard setup over full-setup, got (%+v, %v)", got2, ok2)
	}

	// Fallback to full installer if it is the only installer present.
	onlyFull := []githubReleaseAsset{
		{Name: "SHA256SUMS.txt"},
		{Name: "PureUtils-1.10.3-setup-full.exe"},
	}
	got3, ok3 := selectReleaseAsset(onlyFull, "v1.10.3", "")
	if !ok3 || got3.Name != "PureUtils-1.10.3-setup-full.exe" {
		t.Fatalf("expected fallback to setup-full when alone, got (%+v, %v)", got3, ok3)
	}
}

func TestRenderTrayIconWithUpdateBadge(t *testing.T) {
	baseImg, err := png.Decode(bytes.NewReader(iconPNG))
	if err != nil {
		t.Fatalf("decode iconPNG: %v", err)
	}
	badgedBytes, err := renderTrayIconWithUpdateBadge(iconPNG)
	if err != nil {
		t.Fatalf("renderTrayIconWithUpdateBadge: %v", err)
	}
	if bytes.Equal(badgedBytes, iconPNG) {
		t.Fatal("expected badged PNG bytes to differ from base iconPNG")
	}
	badgedImg, err := png.Decode(bytes.NewReader(badgedBytes))
	if err != nil {
		t.Fatalf("decode badged PNG: %v", err)
	}
	if badgedImg.Bounds().Size() != baseImg.Bounds().Size() {
		t.Fatalf("size mismatch: got %v, want %v", badgedImg.Bounds().Size(), baseImg.Bounds().Size())
	}

	// Verify the center of the top-right badge dot is vivid coral-orange (#FF5A36).
	w, h := badgedImg.Bounds().Dx(), badgedImg.Bounds().Dy()
	size := float64(min(w, h))
	r := max(3.0, size*0.22)
	ringR := r + max(1.5, size*0.055)
	pad := max(1.0, size*0.02)
	cx := int(float64(w) - ringR - pad)
	cy := int(ringR + pad)
	cr, cg, cb, ca := badgedImg.At(cx, cy).RGBA()
	if cr>>8 < 245 || (cg>>8) < 75 || (cg>>8) > 105 || (cb>>8) < 40 || (cb>>8) > 70 || ca>>8 < 245 {
		t.Fatalf("unexpected badge dot color at (%d,%d): RGBA=(%d,%d,%d,%d)", cx, cy, cr>>8, cg>>8, cb>>8, ca>>8)
	}
}

func TestTrayUpdateBadgeMenuAndOneClickUpdateAndRestart(t *testing.T) {
	prevPref, prevLang := i18n.Preference(), i18n.Current()
	defer func() {
		i18n.SetPreference(prevPref)
		i18n.Set(prevLang)
	}()

	setupBytes, setupSHA := buildFakeSetupEXE(8192, 0x4A)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/download/PureUtils-9.9.9-setup.exe":
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(setupBytes)))
			_, _ = w.Write(setupBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := testHostWithModules(t, CompiledModules(), nil, nil)
	updateDir := filepath.Join(t.TempDir(), "updates")

	var mu sync.Mutex
	var launchedPkg string
	quitDone := make(chan struct{}, 2)

	u := NewUpdater(UpdaterOptions{
		CurrentVersion: "1.0.0",
		DataDir:        updateDir,
		ExePath:        `C:\Users\demo\AppData\Local\Programs\PureUtils\PureUtils.exe`,
		HTTPClient:     srv.Client(),
		MirrorPrefixes: map[string]string{},
		MinAssetBytes:  1024,
		LaunchInstallerFn: func(installerPath, _ string) error {
			mu.Lock()
			launchedPkg = installerPath
			mu.Unlock()
			return nil
		},
		OnQuit: func() {
			select {
			case quitDone <- struct{}{}:
			default:
			}
		},
	})
	u.snap.Status = UpdateAvailable
	u.snap.Release = &ReleaseInfo{
		TagName:     "v9.9.9",
		Version:     "9.9.9",
		AssetName:   "PureUtils-9.9.9-setup.exe",
		AssetURL:    srv.URL + "/download/PureUtils-9.9.9-setup.exe",
		AssetSize:   int64(len(setupBytes)),
		AssetSHA256: setupSHA,
		IsInstaller: true,
	}
	a.updater = u

	// 1. UpdateAvailable in ZH and EN (zero Han in EN), rendered across Mica Dark/Light & non-vibrant fallback.
	i18n.SetPreference(i18n.PrefZH)
	entriesZH := a.buildTrayEntries()
	if len(entriesZH) == 0 || !entriesZH[0].Accent || entriesZH[0].Label != "更新并重启 (v9.9.9)" {
		t.Fatalf("unexpected ZH top tray entry: %+v", entriesZH[0])
	}
	for _, e := range entriesZH {
		if e.Label == "检查更新" {
			t.Fatal("expected redundant Check for Updates entry to be omitted while update is active")
		}
	}

	i18n.SetPreference(i18n.PrefEN)
	entriesEN := a.buildTrayEntries()
	if len(entriesEN) == 0 || !entriesEN[0].Accent || entriesEN[0].Label != "Update & Restart (v9.9.9)" {
		t.Fatalf("unexpected EN top tray entry: %+v", entriesEN[0])
	}
	for _, r := range entriesEN[0].Label {
		if unicode.Is(unicode.Han, r) {
			t.Fatalf("EN tray update entry contains Han character: %q", entriesEN[0].Label)
		}
	}

	a.showTrayMenu()
	dipW, dipH := measureTrayMenuDIPSize(a.trayMenuView.entries)
	tt := ui.NewTester(a.trayMenuView.view, dipW, dipH)
	for _, vibrant := range []bool{true, false} {
		tt.SetVibrancy(vibrant)
		for _, dark := range []bool{true, false} {
			tt.SetDark(dark)
			tt.Advance(500 * time.Millisecond)
			tt.Frame()
			if tt.Image() == nil {
				t.Fatalf("tray menu render nil for vibrant=%v dark=%v", vibrant, dark)
			}
		}
	}
	a.closeTrayMenu()

	// 2. Clicking top Update & Restart entry on UpdateAvailable downloads AND auto-installs + quits.
	entriesEN[0].OnClick()
	select {
	case <-quitDone:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out waiting for auto-install & quit, snap=%+v", u.Snapshot())
	}
	mu.Lock()
	gotPkg := launchedPkg
	mu.Unlock()
	if filepath.Base(gotPkg) != "PureUtils-9.9.9-setup.exe" {
		t.Fatalf("unexpected launched installer: %q", gotPkg)
	}

	// 3. UpdateReady shows immediate update & restart label and installs synchronously when clicked.
	mu.Lock()
	launchedPkg = ""
	mu.Unlock()
	u.mu.Lock()
	u.snap.Status = UpdateReady
	u.snap.DownloadedPath = gotPkg
	u.mu.Unlock()
	i18n.SetPreference(i18n.PrefZH)
	readyEntries := a.buildTrayEntries()
	if len(readyEntries) == 0 || readyEntries[0].Label != "立即更新并重启 (v9.9.9)" {
		t.Fatalf("unexpected ready tray entry: %+v", readyEntries[0])
	}
	readyEntries[0].OnClick()
	mu.Lock()
	gotPkg2 := launchedPkg
	mu.Unlock()
	if gotPkg2 != gotPkg {
		t.Fatalf("expected UpdateReady click to immediately launch %q, got %q", gotPkg, gotPkg2)
	}

	// 4. Skipping the version clears activeTrayUpdateSnapshot and restores normal Check for Updates.
	u.mu.Lock()
	u.snap.Status = UpdateAvailable
	u.mu.Unlock()
	if err := a.SkipUpdateVersion("v9.9.9"); err != nil {
		t.Fatalf("SkipUpdateVersion: %v", err)
	}
	if _, active := a.activeTrayUpdateSnapshot(); active {
		t.Fatal("expected skipped version to deactivate tray update badge")
	}
	afterSkip := a.buildTrayEntries()
	foundCheck := false
	for _, e := range afterSkip {
		if e.Label == "检查更新" {
			foundCheck = true
		}
	}
	if !foundCheck {
		t.Fatal("expected normal Check for Updates entry after skipping version")
	}
}
