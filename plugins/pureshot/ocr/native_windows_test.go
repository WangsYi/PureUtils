//go:build windows

package ocr

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
)

// Valid 341-byte .7z archive containing pureocr_engine.dll, PP-OCRv5_mobile_det_fp16.mnn,
// PP-OCRv5_mobile_rec_fp16.mnn, ppocr_keys_v5.txt, and LICENSES-pureocr-engine.txt.
const testBundle7zBase64 = "N3q8ryccAASoChWZEwEAAAAAAAAiAAAAAAAAAEjHucfgADcAM10Ad67T4/MAsJEyf1pEafJesZ2I5epmoOdeLLZHeyy7NCW6hwvCaNO6bpryEZNePB1tDLi9AAAAgTMHrg/Rp0+UoJCgd17FQBiPV9V5OtWjM1kVzP6S8sSs2OAIjjxkIpZ0iJBa++PRJwvu4RdUFweiivFhW7otrTAQSIZtDvBFFD8z5JlcU3vvQVQud1s99X/r8fm+IZ8B1D+fmJRF/361SvoXldZgFHmhzURui2SyBuoujURMXjnaE0FwcuL8tLYtFEJETAUELgC1PJlQ6jV/XnPBpUEh1uVkovKXQUC+eZ6qUwKXYkWnqu2NDuEYA+SD3WZd+X7fmQ4yoxuzRqfaVyY/iY2wjveCqMXogBcGOwEJgNgABwsBAAEjAwEBBV0AEAAADIGCCgE4v7JSAAA="

func decodeTestBundle7z(t *testing.T) ([]byte, string) {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(testBundle7zBase64)
	if err != nil {
		t.Fatalf("DecodeString: %v", err)
	}
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:])
}

func TestBuildMirrorCandidatesOrder(t *testing.T) {
	raw := "https://github.com/WangsYi/PureUtils/releases/download/pureocr-engine/pureocr-engine-x64.7z"
	ov := map[string]string{
		"ghproxy": "https://mirror-a.example/",
		"ghfast":  "https://mirror-b.example/",
	}

	gotAuto := BuildMirrorCandidates("auto", "", raw, ov)
	if len(gotAuto) != 3 || !strings.HasPrefix(gotAuto[0], "https://mirror-a.example/") || !strings.HasPrefix(gotAuto[1], "https://mirror-b.example/") || gotAuto[2] != raw {
		t.Fatalf("auto order mismatch: %v", gotAuto)
	}

	gotGH := BuildMirrorCandidates("github", "", raw, ov)
	if gotGH[0] != raw {
		t.Fatalf("github order mismatch: %v", gotGH)
	}

	gotCustom := BuildMirrorCandidates("ghfast", "https://custom.local/dl", raw, ov)
	if gotCustom[0] != "https://custom.local/dl/"+raw || !strings.HasPrefix(gotCustom[1], "https://mirror-b.example/") {
		t.Fatalf("custom+ghfast mismatch: %v", gotCustom)
	}
}

func TestEngineManagerDownloadVerifyInstallAndUninstall(t *testing.T) {
	arcBytes, arcSHA := decodeTestBundle7z(t)

	var failMirror atomic.Bool
	failMirror.Store(true)
	var serveBadHash atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/release":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name": "pureocr-engine",
				"assets": []map[string]any{
					{"name": DefaultEngineAsset, "browser_download_url": "http://" + r.Host + "/gh/" + DefaultEngineAsset},
					{"name": DefaultChecksumsAsset, "browser_download_url": "http://" + r.Host + "/gh/" + DefaultChecksumsAsset},
				},
			})
		case strings.HasPrefix(r.URL.Path, "/m1/") && failMirror.Load():
			http.Error(w, "mirror temporary 502", http.StatusBadGateway)
		case strings.HasSuffix(r.URL.Path, "/"+DefaultChecksumsAsset):
			sum := arcSHA
			if serveBadHash.Load() {
				sum = strings.Repeat("0", 64)
			}
			_, _ = fmt.Fprintf(w, "%s  %s\n", sum, DefaultEngineAsset)
		case strings.HasSuffix(r.URL.Path, "/"+DefaultEngineAsset):
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(arcBytes)))
			_, _ = w.Write(arcBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := filepath.Join(t.TempDir(), "ocr")
	defer SetNativePluginDir("")

	mgr := NewEngineManager(dir)
	mgr.releaseAPIURL = srv.URL + "/api/release"
	mgr.mirrorPrefixes = map[string]string{
		"ghproxy": srv.URL + "/m1/",
		"ghfast":  srv.URL + "/m2/",
	}
	var probedPath string
	mgr.probeFn = func(dllPath string) (uint32, uint32, error) {
		probedPath = dllPath
		return NativeAPIVersion, CapPPOCRv5 | CapCPU, nil
	}

	// 1. Checksum mismatch must fail without leaving partial files installed.
	serveBadHash.Store(true)
	if err := mgr.Download(context.Background(), "auto", "", nil); err == nil || !strings.Contains(err.Error(), "SHA-256 mismatch") {
		t.Fatalf("expected SHA-256 mismatch error, got: %v", err)
	}
	if mgr.IsInstalled() {
		t.Fatal("bundle should not be installed after checksum mismatch")
	}

	// 2. Cancelled context aborts cleanly.
	serveBadHash.Store(false)
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := mgr.Download(cctx, "auto", "", nil); !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got: %v", err)
	}

	// 3. Successful fallback from m1 (502) -> m2 (200), extract real .7z, probe, install, manifest.
	var lastDL, lastTotal int64
	err := mgr.Download(context.Background(), "auto", "", func(dl, total int64) {
		lastDL = dl
		lastTotal = total
	})
	if err != nil {
		t.Fatalf("Download failed: %v", err)
	}
	if probedPath == "" || !mgr.IsInstalled() || lastDL != int64(len(arcBytes)) || lastTotal != int64(len(arcBytes)) {
		t.Fatalf("post-download state unexpected: probed=%q installed=%v dl=%d/%d", probedPath, mgr.IsInstalled(), lastDL, lastTotal)
	}
	if mgr.InstalledSizeBytes() <= 0 {
		t.Fatalf("expected positive InstalledSizeBytes, got %d", mgr.InstalledSizeBytes())
	}
	mf, ok := mgr.ReadManifest()
	if !ok || mf.Version != "pureocr-engine" || mf.SHA256 != arcSHA || mf.ModelName != NativeModelName {
		t.Fatalf("unexpected manifest: ok=%v mf=%+v", ok, mf)
	}
	if _, err := os.Stat(filepath.Join(dir, NativeLicenseFile)); err != nil {
		t.Fatalf("expected extracted license file: %v", err)
	}

	// 4. Uninstall cleans all bundle files and manifest.
	if err := mgr.Uninstall(); err != nil {
		t.Fatalf("Uninstall: %v", err)
	}
	if mgr.IsInstalled() || mgr.InstalledSizeBytes() != 0 {
		t.Fatalf("expected clean state after Uninstall, size=%d", mgr.InstalledSizeBytes())
	}
}

func TestBuildMirrorCandidatesDefaultIncludesBackupMirror(t *testing.T) {
	raw := "https://github.com/WangsYi/PureUtils/releases/download/pureocr-engine/pureocr-engine-x64.7z"
	want := []string{
		"https://gh-proxy.org/" + raw,
		"https://hk.gh-proxy.org/" + raw,
		"https://ghfast.top/" + raw,
		raw,
	}
	got := BuildMirrorCandidates("auto", "", raw, nil)
	if !slices.Equal(got, want) {
		t.Fatalf("default auto mirror order = %v, want %v", got, want)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestEngineManagerAutoSkipsDefaultGitHubAPIAndPromotesWorkingMirror(t *testing.T) {
	arcBytes, arcSHA := decodeTestBundle7z(t)

	var m1Hits, m2Hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/m1/"):
			m1Hits.Add(1)
			http.Error(w, "mirror 1 down", http.StatusBadGateway)
		case strings.HasPrefix(r.URL.Path, "/m2/") && strings.HasSuffix(r.URL.Path, "/"+DefaultChecksumsAsset):
			m2Hits.Add(1)
			_, _ = fmt.Fprintf(w, "%s  %s\n", arcSHA, DefaultEngineAsset)
		case strings.HasPrefix(r.URL.Path, "/m2/") && strings.HasSuffix(r.URL.Path, "/"+DefaultEngineAsset):
			m2Hits.Add(1)
			w.Header().Set("Content-Length", fmt.Sprintf("%d", len(arcBytes)))
			_, _ = w.Write(arcBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := filepath.Join(t.TempDir(), "ocr")
	defer SetNativePluginDir("")

	mgr := NewEngineManager(dir)
	mgr.releaseAPIURL = DefaultEngineAPI
	mgr.fallbackURL = srv.URL + "/gh/" + DefaultEngineAsset
	mgr.fallbackSumsURL = srv.URL + "/gh/" + DefaultChecksumsAsset
	mgr.mirrorPrefixes = map[string]string{
		"ghproxy": srv.URL + "/m1/",
		"ghfast":  srv.URL + "/m2/",
	}
	baseRT := http.DefaultTransport
	mgr.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.EqualFold(r.URL.Hostname(), "api.github.com") {
				return nil, fmt.Errorf("unexpected api.github.com request under auto mode: %s", r.URL.String())
			}
			return baseRT.RoundTrip(r)
		}),
	}
	mgr.probeFn = func(dllPath string) (uint32, uint32, error) {
		return NativeAPIVersion, CapPPOCRv5 | CapCPU, nil
	}

	var sawChecksum, sawDownload, sawInstall, sawSource bool
	err := mgr.DownloadWithProgress(context.Background(), "auto", "", func(pr DownloadProgress) {
		if strings.TrimSpace(pr.SourceLabel) != "" {
			sawSource = true
		}
		switch pr.Stage {
		case "checksum":
			sawChecksum = true
		case "download":
			sawDownload = true
		case "install":
			sawInstall = true
		}
	})
	if err != nil {
		t.Fatalf("DownloadWithProgress failed: %v", err)
	}
	if !mgr.IsInstalled() {
		t.Fatal("expected bundle installed")
	}
	if got := m1Hits.Load(); got != 1 {
		t.Fatalf("expected failing m1 hit exactly once (checksum only, promoted away for archive), got %d", got)
	}
	if got := m2Hits.Load(); got != 2 {
		t.Fatalf("expected healthy m2 hit twice (checksum + archive), got %d", got)
	}
	if !sawChecksum || !sawDownload || !sawInstall || !sawSource {
		t.Fatalf("missing progress flags: checksum=%v download=%v install=%v source=%v",
			sawChecksum, sawDownload, sawInstall, sawSource)
	}
}

func TestEngineManagerReleaseNotFound404(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer srv.Close()

	mgr := NewEngineManager(filepath.Join(t.TempDir(), "ocr"))
	mgr.releaseAPIURL = ""
	mgr.fallbackURL = srv.URL + "/gh/" + DefaultEngineAsset
	mgr.fallbackSumsURL = srv.URL + "/gh/" + DefaultChecksumsAsset
	mgr.mirrorPrefixes = map[string]string{
		"ghproxy": srv.URL + "/m1/",
		"ghfast":  srv.URL + "/m2/",
	}

	err := mgr.Download(context.Background(), "auto", "", nil)
	if !errors.Is(err, ErrEngineReleaseNotFound) {
		t.Fatalf("err = %v, want errors.Is(err, ErrEngineReleaseNotFound)", err)
	}
}

func TestEngineManagerImportLocal(t *testing.T) {
	arcBytes, arcSHA := decodeTestBundle7z(t)

	srcDir := t.TempDir()
	good7z := filepath.Join(srcDir, "pureocr-engine-x64.7z")
	if err := os.WriteFile(good7z, arcBytes, 0o600); err != nil {
		t.Fatal(err)
	}
	badFile := filepath.Join(srcDir, "not7z.zip")
	if err := os.WriteFile(badFile, arcBytes, 0o600); err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(t.TempDir(), "ocr")
	defer SetNativePluginDir("")

	mgr := NewEngineManager(dir)
	mgr.probeFn = func(dllPath string) (uint32, uint32, error) {
		return NativeAPIVersion, CapPPOCRv5 | CapCPU, nil
	}

	if err := mgr.ImportLocal(badFile); err == nil {
		t.Fatal("expected error for non-.7z file")
	}
	if err := mgr.ImportLocal(good7z); err != nil {
		t.Fatalf("ImportLocal failed: %v", err)
	}
	if !mgr.IsInstalled() {
		t.Fatal("expected bundle installed after ImportLocal")
	}
	mf, ok := mgr.ReadManifest()
	if !ok || mf.Version != "local-import" || mf.SHA256 != arcSHA {
		t.Fatalf("unexpected manifest after ImportLocal: ok=%v mf=%+v", ok, mf)
	}
}

type stubOCRBackend struct {
	id        string
	label     string
	available bool
	err       error
	lines     []Line
	calls     int
}

func (b *stubOCRBackend) ID() string      { return b.id }
func (b *stubOCRBackend) Label() string   { return b.label }
func (b *stubOCRBackend) Available() bool { return b.available }
func (b *stubOCRBackend) Recognize(_ context.Context, _ *image.RGBA, _ Options) (*Result, error) {
	b.calls++
	if b.err != nil {
		return nil, b.err
	}
	return &Result{
		EngineID:    b.id,
		EngineLabel: b.label,
		Lines:       b.lines,
	}, nil
}

func TestServiceRoutingAndFallback(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 24, 16))
	win := &stubOCRBackend{
		id:        EngineWindows,
		label:     "Windows OCR",
		available: true,
		lines:     []Line{{Text: "from-windows"}},
	}
	nat := &stubOCRBackend{
		id:        EngineEnhanced,
		label:     NativeModelName,
		available: false,
		lines:     []Line{{Text: "from-native"}},
	}

	svc := NewServiceWithBackends(t.TempDir(), win, nat)

	// 1. Auto uses Windows when enhanced is not installed.
	res, err := svc.Recognize(context.Background(), img, Options{EngineMode: EngineAuto})
	if err != nil || res.EngineID != EngineWindows || res.Text != "from-windows" {
		t.Fatalf("auto->win = %+v err=%v", res, err)
	}

	// 2. Explicit enhanced fails cleanly when not installed.
	if _, err := svc.Recognize(context.Background(), img, Options{EngineMode: EngineEnhanced}); !errors.Is(err, ErrEnhancedNotInstalled) {
		t.Fatalf("explicit enhanced err = %v, want ErrEnhancedNotInstalled", err)
	}

	// 3. Auto prefers enhanced when available.
	nat.available = true
	res, err = svc.Recognize(context.Background(), img, Options{EngineMode: EngineAuto})
	if err != nil || res.EngineID != EngineEnhanced || res.Text != "from-native" {
		t.Fatalf("auto->native = %+v err=%v", res, err)
	}

	// 4. Explicit Windows still selects winrt even when enhanced is installed.
	res, err = svc.Recognize(context.Background(), img, Options{EngineMode: EngineWindows})
	if err != nil || res.EngineID != EngineWindows {
		t.Fatalf("explicit windows = %+v err=%v", res, err)
	}

	// 5. Auto falls back to WinRT if enhanced fails cleanly.
	nat.err = errors.New("boom")
	res, err = svc.Recognize(context.Background(), img, Options{EngineMode: EngineAuto})
	if err != nil || res.EngineID != EngineWindows {
		t.Fatalf("fallback win = %+v err=%v", res, err)
	}
}

func TestBundledOCRSnapshotAndMetadataFromCandidateDir(t *testing.T) {
	tmp := t.TempDir()
	t.Chdir(tmp)

	bundledDir := filepath.Join(tmp, "libs", "ocr")
	if err := os.MkdirAll(bundledDir, 0o755); err != nil {
		t.Fatal(err)
	}
	payloads := map[string]string{
		NativeDLLName:  "fake-dll-payload",
		NativeDetModel: "fake-det-model",
		NativeRecModel: "fake-rec-model",
		NativeKeysFile: "a\nb\n",
	}
	var wantBytes int64
	for name, body := range payloads {
		if err := os.WriteFile(filepath.Join(bundledDir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		wantBytes += int64(len(body))
	}

	emptyMgrDir := filepath.Join(tmp, "managed-ocr")
	svc := NewServiceWithBackends(emptyMgrDir, &stubOCRBackend{id: EngineWindows, available: true}, &stubOCRBackend{id: EngineEnhanced, available: true})
	if svc.Manager().IsInstalled() {
		t.Fatal("expected managed targetDir to be empty before download")
	}
	snap := svc.Snapshot()
	if !snap.EnhancedInstalled {
		t.Fatalf("expected Snapshot.EnhancedInstalled=true from bundled candidate dir, got %+v", snap)
	}
	if snap.EnhancedDiskBytes != wantBytes {
		t.Fatalf("Snapshot.EnhancedDiskBytes = %d, want %d", snap.EnhancedDiskBytes, wantBytes)
	}
	if snap.EnhancedModel != NativeModelName {
		t.Fatalf("Snapshot.EnhancedModel = %q, want %q", snap.EnhancedModel, NativeModelName)
	}

	// Verify bundled manifest.json overrides version/model and adds to bundleSizeBytes.
	mfBytes, err := json.Marshal(Manifest{Version: "pureocr-engine", ModelName: "PP-OCRv5 Mobile (FP16)"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bundledDir, nativeManifest), mfBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	snap2 := svc.Snapshot()
	if snap2.EnhancedVersion != "pureocr-engine" || snap2.EnhancedDiskBytes != wantBytes+int64(len(mfBytes)) {
		t.Fatalf("Snapshot with manifest = %+v, want version=pureocr-engine bytes=%d", snap2, wantBytes+int64(len(mfBytes)))
	}
}
