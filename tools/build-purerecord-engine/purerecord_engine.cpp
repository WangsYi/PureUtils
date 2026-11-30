#define PRE_BUILDING_DLL
#include "purerecord_engine.h"

#ifndef NOMINMAX
#define NOMINMAX
#endif
#ifndef WIN32_LEAN_AND_MEAN
#define WIN32_LEAN_AND_MEAN
#endif

#include <windows.h>
#include <objbase.h>
#include <d3d11.h>
#include <dxgi1_2.h>
#include <audioclient.h>
#include <mmdeviceapi.h>

#include <algorithm>
#include <cctype>
#include <cmath>
#include <cstdint>
#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <memory>
#include <string>
#include <vector>

extern "C" {
#include <libavcodec/avcodec.h>
#include <libavfilter/avfilter.h>
#include <libavfilter/buffersink.h>
#include <libavfilter/buffersrc.h>
#include <libavformat/avformat.h>
#include <libavutil/audio_fifo.h>
#include <libavutil/avutil.h>
#include <libavutil/channel_layout.h>
#include <libavutil/imgutils.h>
#include <libavutil/mathematics.h>
#include <libavutil/opt.h>
#include <libavutil/pixdesc.h>
#include <libavutil/samplefmt.h>
#include <libswresample/swresample.h>
#include <libswscale/swscale.h>
}

#ifndef AUDCLNT_STREAMFLAGS_LOOPBACK
#define AUDCLNT_STREAMFLAGS_LOOPBACK 0x00020000
#endif

#ifndef AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM
#define AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM 0x80000000
#endif

#ifndef AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY
#define AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY 0x08000000
#endif

#ifndef DXGI_ADAPTER_FLAG_REMOTE
#define DXGI_ADAPTER_FLAG_REMOTE 1
#endif

#ifndef DXGI_ADAPTER_FLAG_SOFTWARE
#define DXGI_ADAPTER_FLAG_SOFTWARE 2
#endif

#ifndef DXGI_ERROR_INVALID_CALL
#define DXGI_ERROR_INVALID_CALL ((HRESULT)0x887A0001L)
#endif

#ifndef DXGI_ERROR_NOT_FOUND
#define DXGI_ERROR_NOT_FOUND ((HRESULT)0x887A0002L)
#endif

#ifndef DXGI_ERROR_WAS_STILL_DRAWING
#define DXGI_ERROR_WAS_STILL_DRAWING ((HRESULT)0x887A000AL)
#endif

#ifndef DXGI_ERROR_ACCESS_LOST
#define DXGI_ERROR_ACCESS_LOST ((HRESULT)0x887A0026L)
#endif

#ifndef DXGI_ERROR_WAIT_TIMEOUT
#define DXGI_ERROR_WAIT_TIMEOUT ((HRESULT)0x887A0027L)
#endif

#ifndef D3D11_MAP_FLAG_DO_NOT_WAIT
#define D3D11_MAP_FLAG_DO_NOT_WAIT 0x100000L
#endif

#ifndef CREATE_WAITABLE_TIMER_HIGH_RESOLUTION
#define CREATE_WAITABLE_TIMER_HIGH_RESOLUTION 0x00000002
#endif

// ---- Thread-safe error slot ----
static CRITICAL_SECTION g_err_cs;
static INIT_ONCE g_err_once = INIT_ONCE_STATIC_INIT;
static char g_last_error[512] = {0};

static BOOL CALLBACK init_err_cs(PINIT_ONCE, PVOID, PVOID*) {
    InitializeCriticalSection(&g_err_cs);
    return TRUE;
}

static void set_error(const char* msg) {
    InitOnceExecuteOnce(&g_err_once, init_err_cs, nullptr, nullptr);
    EnterCriticalSection(&g_err_cs);
    if (msg && *msg) {
        std::snprintf(g_last_error, sizeof(g_last_error), "%s", msg);
    } else {
        g_last_error[0] = '\0';
    }
    LeaveCriticalSection(&g_err_cs);
}

static void set_ff_error(const char* prefix, int errnum) {
    char buf[256] = {0};
    av_strerror(errnum, buf, sizeof(buf));
    char combined[512] = {0};
    std::snprintf(combined, sizeof(combined), "%s: %s", prefix ? prefix : "ffmpeg", buf);
    set_error(combined);
}

// ---- Dynamic WinRT / WGC / D3D11 / Process-Loopback ABI types ----
typedef void* PRE_HSTRING;
struct PRE_HSTRING_HEADER {
    union {
        void* Reserved1;
        char  Reserved2[24];
    } Reserved;
};

struct PRE_SizeInt32 {
    int32_t Width;
    int32_t Height;
};

struct PRE_TimeSpan {
    int64_t Duration;
};

typedef HRESULT(WINAPI* PFN_RoInitialize)(int initType);
typedef HRESULT(WINAPI* PFN_RoGetActivationFactory)(PRE_HSTRING classId, REFIID iid, void** factory);
typedef HRESULT(WINAPI* PFN_WindowsCreateStringReference)(const wchar_t* src, uint32_t len, PRE_HSTRING_HEADER* hdr, PRE_HSTRING* out);
typedef HRESULT(WINAPI* PFN_CreateDirect3D11DeviceFromDXGIDevice)(IDXGIDevice* dxgiDevice, IUnknown** graphicsDevice);
typedef HRESULT(WINAPI* PFN_CreateDXGIFactory1)(REFIID riid, void** ppFactory);
typedef HRESULT(WINAPI* PFN_D3D11CreateDevice)(
    IDXGIAdapter*, D3D_DRIVER_TYPE, HMODULE, UINT, const D3D_FEATURE_LEVEL*, UINT, UINT,
    ID3D11Device**, D3D_FEATURE_LEVEL*, ID3D11DeviceContext**);
typedef HRESULT(WINAPI* PFN_ActivateAudioInterfaceAsync)(
    LPCWSTR deviceInterfacePath, REFIID riid, PROPVARIANT* activationParams,
    IUnknown* completionHandler, IUnknown** activationOperation);
typedef HANDLE(WINAPI* PFN_CreateWaitableTimerExW)(
    LPSECURITY_ATTRIBUTES lpTimerAttributes, LPCWSTR lpTimerName, DWORD dwFlags, DWORD dwDesiredAccess);

// GUIDs for WGC & WinRT DXGI interop
static const IID kIID_IGraphicsCaptureItemInterop =
    {0x3628E81B, 0x3CAC, 0x4C60, {0xB7, 0xF4, 0x23, 0xCE, 0x0E, 0x0C, 0x33, 0x56}};
static const IID kIID_IGraphicsCaptureItem =
    {0x79C3F95B, 0x31F7, 0x4EC2, {0xA4, 0x64, 0x63, 0x2E, 0xF5, 0xD3, 0x07, 0x60}};
static const IID kIID_IDirect3D11CaptureFramePoolStatics =
    {0x7784056A, 0x67AA, 0x4D53, {0xAE, 0x54, 0x10, 0x88, 0xD5, 0xA8, 0xCA, 0x21}};
static const IID kIID_IDirect3D11CaptureFramePoolStatics2 =
    {0x589B103F, 0x6BBC, 0x5DF5, {0xA9, 0x91, 0x02, 0xE2, 0x8B, 0x3B, 0x66, 0xD5}};
static const IID kIID_IDirect3DDevice =
    {0xA37624AB, 0x8D5F, 0x4650, {0x9D, 0x3E, 0x9E, 0xAE, 0x3D, 0x9B, 0xC6, 0x70}};
static const IID kIID_IDirect3DDxgiInterfaceAccess =
    {0xA9B3D012, 0x3DF2, 0x4EE3, {0xB8, 0xD1, 0x86, 0x95, 0xF4, 0x57, 0xD3, 0xC1}};
static const IID kIID_IGraphicsCaptureSession2 =
    {0x2C39AE40, 0x7D2E, 0x5044, {0x80, 0x4E, 0x8B, 0x67, 0x99, 0xD4, 0xCF, 0x9E}};
static const IID kIID_IGraphicsCaptureSession3 =
    {0xF2CDD966, 0x22AE, 0x5EA1, {0x95, 0x96, 0x3A, 0x28, 0x93, 0x44, 0xC3, 0xBE}};
static const IID kIID_IGraphicsCaptureSession5 =
    {0x67C0EA62, 0x1F85, 0x5061, {0x92, 0x5A, 0x23, 0x9B, 0xE0, 0xAC, 0x09, 0xCB}};
static const IID kIID_ID3D11Texture2D =
    {0x6F15AAF2, 0xD208, 0x4E89, {0x9A, 0xB4, 0x48, 0x95, 0x35, 0xD3, 0x4F, 0x9C}};
static const IID kIID_IDXGIFactory1 =
    {0x770AAE78, 0xF26F, 0x4DBA, {0xA8, 0x29, 0x25, 0x3C, 0x83, 0xD1, 0xB3, 0x87}};
static const IID kIID_IDXGIAdapter1 =
    {0x29038F61, 0x3839, 0x4626, {0x91, 0xFD, 0x08, 0x68, 0x79, 0x01, 0x1A, 0x05}};
static const IID kIID_IDXGIOutput1 =
    {0x00CDFEA8, 0x939B, 0x4384, {0xBC, 0x76, 0xB9, 0x57, 0x79, 0xE3, 0xDD, 0x60}};
static const IID kIID_IAudioClientLocal =
    {0x1CB9AD4C, 0xDBFA, 0x4C32, {0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}};

// C-ABI vtable wrappers immune to C++ ABI differences
struct PRE_IUnknownVtbl {
    HRESULT(STDMETHODCALLTYPE* QueryInterface)(void* This, REFIID riid, void** ppvObject);
    ULONG(STDMETHODCALLTYPE* AddRef)(void* This);
    ULONG(STDMETHODCALLTYPE* Release)(void* This);
};

struct PRE_IInspectableVtbl {
    PRE_IUnknownVtbl base;
    HRESULT(STDMETHODCALLTYPE* GetIids)(void* This, ULONG* iidCount, IID** iids);
    HRESULT(STDMETHODCALLTYPE* GetRuntimeClassName)(void* This, PRE_HSTRING* className);
    HRESULT(STDMETHODCALLTYPE* GetTrustLevel)(void* This, int* trustLevel);
};

struct PRE_IGraphicsCaptureItemInterop {
    struct Vtbl {
        PRE_IUnknownVtbl base;
        HRESULT(STDMETHODCALLTYPE* CreateForWindow)(void* This, HWND window, REFIID riid, void** result);
        HRESULT(STDMETHODCALLTYPE* CreateForMonitor)(void* This, HMONITOR monitor, REFIID riid, void** result);
    }* lpVtbl;
};

struct PRE_IGraphicsCaptureItem {
    struct Vtbl {
        PRE_IInspectableVtbl base;
        HRESULT(STDMETHODCALLTYPE* get_DisplayName)(void* This, PRE_HSTRING* value);
        HRESULT(STDMETHODCALLTYPE* get_Size)(void* This, PRE_SizeInt32* value);
    }* lpVtbl;
};

struct PRE_IDirect3D11CaptureFramePoolStatics {
    struct Vtbl {
        PRE_IInspectableVtbl base;
        HRESULT(STDMETHODCALLTYPE* Create)(
            void* This, void* device, int32_t pixelFormat, int32_t numberOfBuffers,
            PRE_SizeInt32 size, void** result);
    }* lpVtbl;
};

struct PRE_IDirect3D11CaptureFramePool {
    struct Vtbl {
        PRE_IInspectableVtbl base;
        HRESULT(STDMETHODCALLTYPE* Recreate)(
            void* This, void* device, int32_t pixelFormat, int32_t numberOfBuffers, PRE_SizeInt32 size);
        HRESULT(STDMETHODCALLTYPE* TryGetNextFrame)(void* This, void** result);
        HRESULT(STDMETHODCALLTYPE* add_FrameArrived)(void* This, void* handler, int64_t* token);
        HRESULT(STDMETHODCALLTYPE* remove_FrameArrived)(void* This, int64_t token);
        HRESULT(STDMETHODCALLTYPE* CreateCaptureSession)(void* This, void* item, void** result);
    }* lpVtbl;
};

struct PRE_IGraphicsCaptureSession {
    struct Vtbl {
        PRE_IInspectableVtbl base;
        HRESULT(STDMETHODCALLTYPE* StartCapture)(void* This);
    }* lpVtbl;
};

struct PRE_IGraphicsCaptureSession2 {
    struct Vtbl {
        PRE_IInspectableVtbl base;
        HRESULT(STDMETHODCALLTYPE* get_IsCursorCaptureEnabled)(void* This, uint8_t* value);
        HRESULT(STDMETHODCALLTYPE* put_IsCursorCaptureEnabled)(void* This, uint8_t value);
    }* lpVtbl;
};

struct PRE_IGraphicsCaptureSession3 {
    struct Vtbl {
        PRE_IInspectableVtbl base;
        HRESULT(STDMETHODCALLTYPE* get_IsBorderRequired)(void* This, uint8_t* value);
        HRESULT(STDMETHODCALLTYPE* put_IsBorderRequired)(void* This, uint8_t value);
    }* lpVtbl;
};

struct PRE_IGraphicsCaptureSession5 {
    struct Vtbl {
        PRE_IInspectableVtbl base;
        HRESULT(STDMETHODCALLTYPE* get_MinUpdateInterval)(void* This, PRE_TimeSpan* value);
        HRESULT(STDMETHODCALLTYPE* put_MinUpdateInterval)(void* This, PRE_TimeSpan value);
    }* lpVtbl;
};

struct PRE_IDirect3D11CaptureFrame {
    struct Vtbl {
        PRE_IInspectableVtbl base;
        HRESULT(STDMETHODCALLTYPE* get_Surface)(void* This, void** value);
        HRESULT(STDMETHODCALLTYPE* get_SystemRelativeTime)(void* This, int64_t* value);
        HRESULT(STDMETHODCALLTYPE* get_ContentSize)(void* This, PRE_SizeInt32* value);
    }* lpVtbl;
};

struct PRE_IDirect3DDxgiInterfaceAccess {
    struct Vtbl {
        PRE_IUnknownVtbl base;
        HRESULT(STDMETHODCALLTYPE* GetInterface)(void* This, REFIID iid, void** p);
    }* lpVtbl;
};

struct PRE_IClosable {
    struct Vtbl {
        PRE_IInspectableVtbl base;
        HRESULT(STDMETHODCALLTYPE* Close)(void* This);
    }* lpVtbl;
};

struct PRE_ProcessLoopbackParams {
    DWORD TargetProcessId;
    INT32 ProcessLoopbackMode;
};

struct PRE_AudioClientActivationParams {
    INT32 ActivationType;
    PRE_ProcessLoopbackParams ProcessLoopbackParams;
};

class LoopbackActivateHandler final : public IUnknown {
public:
    LoopbackActivateHandler() : ref_(1), done_(CreateEventW(nullptr, TRUE, FALSE, nullptr)), hr_(E_FAIL), client_(nullptr) {}
    ~LoopbackActivateHandler() {
        if (client_) client_->Release();
        if (done_) CloseHandle(done_);
    }

    HRESULT STDMETHODCALLTYPE QueryInterface(REFIID riid, void** ppv) override {
        static const IID kIID_Handler = {0x41D949AB, 0x9862, 0x444A, {0x80, 0xF6, 0xC2, 0x61, 0x33, 0x4D, 0xA5, 0xEB}};
        if (!ppv) return E_POINTER;
        if (IsEqualIID(riid, IID_IUnknown) || IsEqualIID(riid, kIID_Handler)) {
            *ppv = static_cast<IUnknown*>(this);
            AddRef();
            return S_OK;
        }
        *ppv = nullptr;
        return E_NOINTERFACE;
    }

    ULONG STDMETHODCALLTYPE AddRef() override { return static_cast<ULONG>(InterlockedIncrement(&ref_)); }
    ULONG STDMETHODCALLTYPE Release() override {
        LONG v = InterlockedDecrement(&ref_);
        if (v == 0) delete this;
        return static_cast<ULONG>(v);
    }

    // Virtual slot 3 matches IActivateAudioInterfaceCompletionHandler::ActivateCompleted
    virtual HRESULT STDMETHODCALLTYPE ActivateCompleted(void* activateOperation) {
        if (activateOperation) {
            struct OpVtbl {
                PRE_IUnknownVtbl base;
                HRESULT(STDMETHODCALLTYPE* GetActivateResult)(void* This, HRESULT* activateResult, IUnknown** activatedInterface);
            };
            struct OpObj { OpVtbl* lpVtbl; };
            auto* op = static_cast<OpObj*>(activateOperation);
            HRESULT res = E_FAIL;
            IUnknown* unk = nullptr;
            HRESULT hr = op->lpVtbl->GetActivateResult(op, &res, &unk);
            if (SUCCEEDED(hr) && SUCCEEDED(res) && unk) {
                unk->QueryInterface(kIID_IAudioClientLocal, reinterpret_cast<void**>(&client_));
                unk->Release();
                hr_ = client_ ? S_OK : E_NOINTERFACE;
            } else {
                hr_ = FAILED(res) ? res : hr;
            }
        }
        SetEvent(done_);
        return S_OK;
    }

    IAudioClient* wait_result(DWORD timeout_ms) {
        if (done_) WaitForSingleObject(done_, timeout_ms);
        if (FAILED(hr_) || !client_) return nullptr;
        client_->AddRef();
        return client_;
    }

private:
    LONG ref_;
    HANDLE done_;
    HRESULT hr_;
    IAudioClient* client_;
};

template <typename T>
static void safe_release(T*& p) {
    if (p) {
        reinterpret_cast<IUnknown*>(p)->Release();
        p = nullptr;
    }
}

static void safe_winrt_release(void*& p) {
    if (p) {
        struct UnkObj { PRE_IUnknownVtbl* lpVtbl; };
        static_cast<UnkObj*>(p)->lpVtbl->Release(p);
        p = nullptr;
    }
}

static int32_t even_floor(int32_t v) {
    if (v < 2) return 2;
    return v & ~1;
}

static std::wstring utf8_to_wide(const char* s) {
    if (!s || !*s) return L"";
    int n = MultiByteToWideChar(CP_UTF8, 0, s, -1, nullptr, 0);
    if (n <= 0) return L"";
    std::wstring out(static_cast<size_t>(n), L'\0');
    MultiByteToWideChar(CP_UTF8, 0, s, -1, &out[0], n);
    if (!out.empty() && out.back() == L'\0') out.pop_back();
    return out;
}

static bool probe_mp4_faststart(const wchar_t* wpath) {
    HANDLE h = CreateFileW(wpath, GENERIC_READ, FILE_SHARE_READ | FILE_SHARE_WRITE, nullptr, OPEN_EXISTING, FILE_ATTRIBUTE_NORMAL, nullptr);
    if (h == INVALID_HANDLE_VALUE) return false;
    LARGE_INTEGER offset = {};
    uint8_t hdr[16] = {};
    bool fast = false;
    for (int i = 0; i < 32; ++i) {
        LARGE_INTEGER dummy;
        if (!SetFilePointerEx(h, offset, &dummy, FILE_BEGIN)) break;
        DWORD br = 0;
        if (!ReadFile(h, hdr, 8, &br, nullptr) || br < 8) break;
        uint64_t sz = (uint64_t(hdr[0]) << 24) | (uint64_t(hdr[1]) << 16) | (uint64_t(hdr[2]) << 8) | uint64_t(hdr[3]);
        if (std::memcmp(hdr + 4, "moov", 4) == 0) {
            fast = true;
            break;
        }
        if (std::memcmp(hdr + 4, "mdat", 4) == 0) {
            fast = false;
            break;
        }
        if (sz == 1) {
            if (!ReadFile(h, hdr + 8, 8, &br, nullptr) || br < 8) break;
            sz = (uint64_t(hdr[8]) << 56) | (uint64_t(hdr[9]) << 48) | (uint64_t(hdr[10]) << 40) | (uint64_t(hdr[11]) << 32) |
                 (uint64_t(hdr[12]) << 24) | (uint64_t(hdr[13]) << 16) | (uint64_t(hdr[14]) << 8) | uint64_t(hdr[15]);
        }
        if (sz < 8) break;
        offset.QuadPart += static_cast<LONGLONG>(sz);
    }
    CloseHandle(h);
    return fast;
}

// ---- Adapter classification & dynamic capability probing ----
static bool is_software_or_virtual_adapter_desc(const DXGI_ADAPTER_DESC1& desc) {
    if ((desc.Flags & (DXGI_ADAPTER_FLAG_SOFTWARE | DXGI_ADAPTER_FLAG_REMOTE)) != 0) {
        return true;
    }
    switch (desc.VendorId) {
    case 0x1414:
    case 0x15AD:
    case 0x80EE:
    case 0x1AF4:
    case 0x1B36:
    case 0x1234:
    case 0x1AB8:
    case 0x5853:
        return true;
    default:
        break;
    }
    std::string lower;
    lower.reserve(128);
    for (size_t i = 0; i < 128 && desc.Description[i] != L'\0'; ++i) {
        wchar_t ch = desc.Description[i];
        if (ch >= L'A' && ch <= L'Z') {
            lower.push_back(static_cast<char>(ch - L'A' + L'a'));
        } else if (ch >= 0 && ch < 128) {
            lower.push_back(static_cast<char>(ch));
        }
    }
    static const char* const kVirtualKeywords[] = {
        "basic render",
        "microsoft basic",
        "warp",
        "vmware",
        "svga",
        "virtualbox",
        "vbox",
        "qxl",
        "virtio",
        "hyper-v",
        "parallels",
        "citrix",
        "remote display",
        "llvmpipe",
        "swiftshader",
    };
    for (const char* kw : kVirtualKeywords) {
        if (lower.find(kw) != std::string::npos) {
            return true;
        }
    }
    return false;
}

static bool probe_primary_adapter_is_virtual() {
    HMODULE dxgi = LoadLibraryA("dxgi.dll");
    if (!dxgi) return true;
    auto pCreateFactory1 = reinterpret_cast<PFN_CreateDXGIFactory1>(
        reinterpret_cast<void*>(GetProcAddress(dxgi, "CreateDXGIFactory1")));
    bool virt = true;
    if (pCreateFactory1) {
        IDXGIFactory1* factory = nullptr;
        if (SUCCEEDED(pCreateFactory1(kIID_IDXGIFactory1, reinterpret_cast<void**>(&factory))) && factory) {
            IDXGIAdapter1* adp = nullptr;
            if (SUCCEEDED(factory->EnumAdapters1(0, &adp)) && adp) {
                DXGI_ADAPTER_DESC1 desc = {};
                if (SUCCEEDED(adp->GetDesc1(&desc))) {
                    virt = is_software_or_virtual_adapter_desc(desc);
                }
                adp->Release();
            }
            factory->Release();
        }
    }
    FreeLibrary(dxgi);
    return virt;
}

static bool can_init_wgc_runtime() {
    HMODULE combase = LoadLibraryA("combase.dll");
    HMODULE d3d11 = LoadLibraryA("d3d11.dll");
    if (!combase || !d3d11) {
        if (combase) FreeLibrary(combase);
        if (d3d11) FreeLibrary(d3d11);
        return false;
    }
    auto pRoGet = reinterpret_cast<PFN_RoGetActivationFactory>(reinterpret_cast<void*>(GetProcAddress(combase, "RoGetActivationFactory")));
    auto pWinStr = reinterpret_cast<PFN_WindowsCreateStringReference>(reinterpret_cast<void*>(GetProcAddress(combase, "WindowsCreateStringReference")));
    auto pCreateD3D = reinterpret_cast<PFN_CreateDirect3D11DeviceFromDXGIDevice>(reinterpret_cast<void*>(GetProcAddress(d3d11, "CreateDirect3D11DeviceFromDXGIDevice")));
    bool ok = pRoGet && pWinStr && pCreateD3D;
    FreeLibrary(combase);
    FreeLibrary(d3d11);
    return ok;
}

static bool can_process_loopback() {
    HMODULE mmdev = LoadLibraryA("mmdevapi.dll");
    if (!mmdev) return false;
    bool ok = GetProcAddress(mmdev, "ActivateAudioInterfaceAsync") != nullptr;
    FreeLibrary(mmdev);
    return ok;
}

static const AVCodec* find_h264_encoder(bool prefer_hw, bool* out_hw) {
    if (out_hw) *out_hw = false;
    if (prefer_hw) {
        if (const AVCodec* mf = avcodec_find_encoder_by_name("h264_mf")) {
            if (out_hw) *out_hw = true;
            return mf;
        }
    }
    return avcodec_find_encoder_by_name("libx264");
}

// ---- Frame Capture Backend (DXGI -> WGC -> GDI fallback) ----
enum class GrabResult { NoFrame, Unchanged, NewFrame };
typedef void (*PixelFrameCallback)(const uint8_t* bgra, int stride, void* user);

class ScreenCapturer {
public:
    virtual ~ScreenCapturer() = default;
    virtual uint32_t method() const = 0;
    virtual int width() const = 0;
    virtual int height() const = 0;
    virtual bool needs_fallback() const { return false; }
    virtual GrabResult grab_bgra_direct(bool draw_cursor, PixelFrameCallback on_pixels, void* user) = 0;
};

class GDICapturer final : public ScreenCapturer {
public:
    GDICapturer(int left, int top, int width, int height, HWND target_hwnd, uint32_t mode)
        : left_(left), top_(top), width_(even_floor(width)), height_(even_floor(height)), hwnd_(target_hwnd), mode_(mode) {
        screen_dc_ = GetDC(nullptr);
        mem_dc_ = CreateCompatibleDC(screen_dc_);
        BITMAPINFO bmi = {};
        bmi.bmiHeader.biSize = sizeof(BITMAPINFOHEADER);
        bmi.bmiHeader.biWidth = width_;
        bmi.bmiHeader.biHeight = -height_; // top-down
        bmi.bmiHeader.biPlanes = 1;
        bmi.bmiHeader.biBitCount = 32;
        bmi.bmiHeader.biCompression = BI_RGB;
        dib_ = CreateDIBSection(screen_dc_, &bmi, DIB_RGB_COLORS, &bits_, nullptr, 0);
        if (mem_dc_ && dib_) {
            old_bmp_ = static_cast<HBITMAP>(SelectObject(mem_dc_, dib_));
        }
    }

    ~GDICapturer() override {
        if (mem_dc_ && old_bmp_) SelectObject(mem_dc_, old_bmp_);
        if (dib_) DeleteObject(dib_);
        if (mem_dc_) DeleteDC(mem_dc_);
        if (screen_dc_) ReleaseDC(nullptr, screen_dc_);
    }

    bool valid() const { return screen_dc_ && mem_dc_ && dib_ && bits_ && width_ >= 2 && height_ >= 2; }
    uint32_t method() const override { return PRE_METHOD_GDI; }
    int width() const override { return width_; }
    int height() const override { return height_; }

    GrabResult grab_bgra_direct(bool draw_cursor, PixelFrameCallback on_pixels, void* user) override {
        if (!valid() || !on_pixels) return GrabResult::NoFrame;
        int sx = left_;
        int sy = top_;
        if (mode_ == PRE_SOURCE_WINDOW && hwnd_ && IsWindow(hwnd_)) {
            RECT wr = {};
            if (GetWindowRect(hwnd_, &wr)) {
                sx = wr.left;
                sy = wr.top;
            }
        }
        // Omit CAPTUREBLT so Windows keeps hardware cursor compositing unblocked while recording.
        BitBlt(mem_dc_, 0, 0, width_, height_, screen_dc_, sx, sy, SRCCOPY);
        if (draw_cursor) {
            CURSORINFO ci = {};
            ci.cbSize = sizeof(ci);
            if (GetCursorInfo(&ci) && (ci.flags & CURSOR_SHOWING) && ci.hCursor) {
                if (ci.hCursor != last_hcursor_) {
                    ICONINFO ii = {};
                    int hx = 0, hy = 0;
                    if (GetIconInfo(ci.hCursor, &ii)) {
                        hx = static_cast<int>(ii.xHotspot);
                        hy = static_cast<int>(ii.yHotspot);
                        if (ii.hbmMask) DeleteObject(ii.hbmMask);
                        if (ii.hbmColor) DeleteObject(ii.hbmColor);
                    }
                    last_hcursor_ = ci.hCursor;
                    last_hx_ = hx;
                    last_hy_ = hy;
                }
                int cx = ci.ptScreenPos.x - sx - last_hx_;
                int cy = ci.ptScreenPos.y - sy - last_hy_;
                DrawIconEx(mem_dc_, cx, cy, ci.hCursor, 0, 0, 0, nullptr, DI_NORMAL);
            }
        }
        GdiFlush();
        on_pixels(static_cast<const uint8_t*>(bits_), width_ * 4, user);
        return GrabResult::NewFrame;
    }

private:
    int left_;
    int top_;
    int width_;
    int height_;
    HWND hwnd_;
    uint32_t mode_;
    HDC screen_dc_ = nullptr;
    HDC mem_dc_ = nullptr;
    HBITMAP dib_ = nullptr;
    HBITMAP old_bmp_ = nullptr;
    void* bits_ = nullptr;
    HCURSOR last_hcursor_ = nullptr;
    int last_hx_ = 0;
    int last_hy_ = 0;
};

class DXGICapturer final : public ScreenCapturer {
public:
    static std::unique_ptr<DXGICapturer> create(const pre_record_config_t& cfg, int cap_w, int cap_h, HMONITOR mon) {
        if (cfg.source_mode == PRE_SOURCE_WINDOW) {
            return nullptr;
        }
        if (!mon) {
            POINT pt = {cfg.left + even_floor(cap_w) / 2, cfg.top + even_floor(cap_h) / 2};
            mon = MonitorFromPoint(pt, MONITOR_DEFAULTTONEAREST);
        }
        if (!mon) {
            return nullptr;
        }
        if (cfg.source_mode == PRE_SOURCE_REGION) {
            MONITORINFO mi = {};
            mi.cbSize = sizeof(mi);
            int rw = even_floor(cap_w);
            int rh = even_floor(cap_h);
            if (!GetMonitorInfoW(mon, &mi) ||
                cfg.left < mi.rcMonitor.left ||
                cfg.top < mi.rcMonitor.top ||
                (cfg.left + rw) > mi.rcMonitor.right ||
                (cfg.top + rh) > mi.rcMonitor.bottom) {
                return nullptr;
            }
        }

        HMODULE dxgi = LoadLibraryA("dxgi.dll");
        HMODULE d3d11 = LoadLibraryA("d3d11.dll");
        if (!dxgi || !d3d11) {
            if (dxgi) FreeLibrary(dxgi);
            if (d3d11) FreeLibrary(d3d11);
            return nullptr;
        }
        auto pCreateFactory1 = reinterpret_cast<PFN_CreateDXGIFactory1>(
            reinterpret_cast<void*>(GetProcAddress(dxgi, "CreateDXGIFactory1")));
        auto pD3DCreate = reinterpret_cast<PFN_D3D11CreateDevice>(
            reinterpret_cast<void*>(GetProcAddress(d3d11, "D3D11CreateDevice")));
        if (!pCreateFactory1 || !pD3DCreate) {
            FreeLibrary(d3d11);
            FreeLibrary(dxgi);
            return nullptr;
        }

        IDXGIAdapter1* chosen_adp = nullptr;
        IDXGIOutput1* chosen_out1 = nullptr;
        DXGI_OUTPUT_DESC chosen_odesc = {};
        IDXGIFactory1* factory = nullptr;
        if (SUCCEEDED(pCreateFactory1(kIID_IDXGIFactory1, reinterpret_cast<void**>(&factory))) && factory) {
            for (UINT ai = 0;; ++ai) {
                IDXGIAdapter1* adp = nullptr;
                if (factory->EnumAdapters1(ai, &adp) == DXGI_ERROR_NOT_FOUND || !adp) break;
                DXGI_ADAPTER_DESC1 adesc = {};
                bool skip = FAILED(adp->GetDesc1(&adesc)) || is_software_or_virtual_adapter_desc(adesc);
                if (!skip) {
                    for (UINT oi = 0;; ++oi) {
                        IDXGIOutput* out = nullptr;
                        if (adp->EnumOutputs(oi, &out) == DXGI_ERROR_NOT_FOUND || !out) break;
                        DXGI_OUTPUT_DESC odesc = {};
                        if (SUCCEEDED(out->GetDesc(&odesc)) && odesc.Monitor == mon) {
                            IDXGIOutput1* out1 = nullptr;
                            if (SUCCEEDED(out->QueryInterface(kIID_IDXGIOutput1, reinterpret_cast<void**>(&out1))) && out1) {
                                chosen_adp = adp;
                                chosen_adp->AddRef();
                                chosen_out1 = out1;
                                chosen_odesc = odesc;
                            }
                        }
                        out->Release();
                        if (chosen_out1) break;
                    }
                }
                adp->Release();
                if (chosen_out1) break;
            }
            factory->Release();
        }
        if (!chosen_adp || !chosen_out1) {
            safe_release(chosen_out1);
            safe_release(chosen_adp);
            FreeLibrary(d3d11);
            FreeLibrary(dxgi);
            return nullptr;
        }

        int mon_w = even_floor(static_cast<int>(chosen_odesc.DesktopCoordinates.right - chosen_odesc.DesktopCoordinates.left));
        int mon_h = even_floor(static_cast<int>(chosen_odesc.DesktopCoordinates.bottom - chosen_odesc.DesktopCoordinates.top));
        int crop_x = 0;
        int crop_y = 0;
        int out_w = mon_w;
        int out_h = mon_h;
        if (cfg.source_mode == PRE_SOURCE_REGION) {
            crop_x = std::max(0, static_cast<int>(cfg.left - chosen_odesc.DesktopCoordinates.left));
            crop_y = std::max(0, static_cast<int>(cfg.top - chosen_odesc.DesktopCoordinates.top));
            out_w = even_floor(std::min(cap_w, mon_w - crop_x));
            out_h = even_floor(std::min(cap_h, mon_h - crop_y));
        }
        if (out_w < 2 || out_h < 2) {
            safe_release(chosen_out1);
            safe_release(chosen_adp);
            FreeLibrary(d3d11);
            FreeLibrary(dxgi);
            return nullptr;
        }

        ID3D11Device* dev = nullptr;
        ID3D11DeviceContext* ctx = nullptr;
        D3D_FEATURE_LEVEL levels[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0};
        D3D_FEATURE_LEVEL chosen = D3D_FEATURE_LEVEL_11_0;
        HRESULT hr = pD3DCreate(
            chosen_adp, D3D_DRIVER_TYPE_UNKNOWN, nullptr, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
            levels, 2, D3D11_SDK_VERSION, &dev, &chosen, &ctx);
        safe_release(chosen_adp);
        if (FAILED(hr) || !dev || !ctx) {
            safe_release(chosen_out1);
            safe_release(ctx);
            safe_release(dev);
            FreeLibrary(d3d11);
            FreeLibrary(dxgi);
            return nullptr;
        }

        IDXGIOutputDuplication* dupl = nullptr;
        hr = chosen_out1->DuplicateOutput(dev, &dupl);
        safe_release(chosen_out1);
        if (FAILED(hr) || !dupl) {
            safe_release(ctx);
            safe_release(dev);
            FreeLibrary(d3d11);
            FreeLibrary(dxgi);
            return nullptr;
        }

        D3D11_TEXTURE2D_DESC st_desc = {};
        st_desc.Width = static_cast<UINT>(out_w);
        st_desc.Height = static_cast<UINT>(out_h);
        st_desc.MipLevels = 1;
        st_desc.ArraySize = 1;
        st_desc.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
        st_desc.SampleDesc.Count = 1;
        st_desc.Usage = D3D11_USAGE_STAGING;
        st_desc.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
        ID3D11Texture2D* staging = nullptr;
        if (FAILED(dev->CreateTexture2D(&st_desc, nullptr, &staging)) || !staging) {
            safe_release(dupl);
            safe_release(ctx);
            safe_release(dev);
            FreeLibrary(d3d11);
            FreeLibrary(dxgi);
            return nullptr;
        }

        return std::unique_ptr<DXGICapturer>(new DXGICapturer(
            dxgi, d3d11, dev, ctx, dupl, staging, crop_x, crop_y, out_w, out_h));
    }

    ~DXGICapturer() override {
        safe_release(dupl_);
        safe_release(staging_);
        safe_release(d3d_ctx_);
        safe_release(d3d_dev_);
        if (d3d11_) FreeLibrary(d3d11_);
        if (dxgi_) FreeLibrary(dxgi_);
    }

    uint32_t method() const override { return PRE_METHOD_DXGI; }
    int width() const override { return out_w_; }
    int height() const override { return out_h_; }
    bool needs_fallback() const override { return access_lost_; }

    GrabResult grab_bgra_direct(bool draw_cursor, PixelFrameCallback on_pixels, void* user) override {
        if (!dupl_ || !staging_ || !d3d_ctx_ || !on_pixels) return GrabResult::NoFrame;

        DXGI_OUTDUPL_FRAME_INFO fi = {};
        IDXGIResource* res = nullptr;
        HRESULT hr = dupl_->AcquireNextFrame(0, &fi, &res);
        if (hr == DXGI_ERROR_ACCESS_LOST || hr == DXGI_ERROR_INVALID_CALL) {
            safe_release(res);
            access_lost_ = true;
            return has_desktop_ ? GrabResult::Unchanged : GrabResult::NoFrame;
        }
        if (hr == S_OK) {
            if (fi.LastPresentTime.QuadPart != 0 && res) {
                ID3D11Texture2D* tex = nullptr;
                if (SUCCEEDED(res->QueryInterface(kIID_ID3D11Texture2D, reinterpret_cast<void**>(&tex))) && tex) {
                    D3D11_TEXTURE2D_DESC td = {};
                    tex->GetDesc(&td);
                    int copy_w = std::min(out_w_, std::max(0, static_cast<int>(td.Width) - crop_x_));
                    int copy_h = std::min(out_h_, std::max(0, static_cast<int>(td.Height) - crop_y_));
                    if (copy_w > 0 && copy_h > 0) {
                        D3D11_BOX box = {
                            static_cast<UINT>(crop_x_),
                            static_cast<UINT>(crop_y_),
                            0,
                            static_cast<UINT>(crop_x_ + copy_w),
                            static_cast<UINT>(crop_y_ + copy_h),
                            1,
                        };
                        d3d_ctx_->CopySubresourceRegion(staging_, 0, 0, 0, 0, tex, 0, &box);
                        D3D11_MAPPED_SUBRESOURCE mapped = {};
                        if (SUCCEEDED(d3d_ctx_->Map(staging_, 0, D3D11_MAP_READ, 0, &mapped))) {
                            const uint8_t* src = static_cast<const uint8_t*>(mapped.pData);
                            const size_t dst_stride = static_cast<size_t>(out_w_) * 4;
                            const size_t copy_bytes = static_cast<size_t>(copy_w) * 4;
                            for (int y = 0; y < copy_h; ++y) {
                                std::memcpy(
                                    desktop_bgra_.data() + static_cast<size_t>(y) * dst_stride,
                                    src + static_cast<size_t>(y) * mapped.RowPitch,
                                    copy_bytes);
                            }
                            d3d_ctx_->Unmap(staging_, 0);
                            has_desktop_ = true;
                            dirty_ = true;
                        }
                    }
                    tex->Release();
                }
            }
            if (fi.LastMouseUpdateTime.QuadPart != 0) {
                ptr_pos_ = fi.PointerPosition.Position;
                ptr_visible_ = (fi.PointerPosition.Visible != FALSE);
                if (fi.PointerShapeBufferSize > 0) {
                    ptr_shape_.resize(fi.PointerShapeBufferSize);
                    UINT req_sz = 0;
                    if (FAILED(dupl_->GetFramePointerShape(
                            fi.PointerShapeBufferSize, ptr_shape_.data(), &req_sz, &ptr_shape_info_))) {
                        ptr_shape_.clear();
                    }
                }
                if (draw_cursor) {
                    dirty_ = true;
                }
            }
            safe_release(res);
            dupl_->ReleaseFrame();
        } else if (hr != DXGI_ERROR_WAIT_TIMEOUT) {
            safe_release(res);
            access_lost_ = true;
            return has_desktop_ ? GrabResult::Unchanged : GrabResult::NoFrame;
        }

        if (!has_desktop_) {
            return GrabResult::NoFrame;
        }
        if (!dirty_) {
            return GrabResult::Unchanged;
        }
        dirty_ = false;

        if (draw_cursor && ptr_visible_ && !ptr_shape_.empty()) {
            compose_cursor();
            on_pixels(compose_bgra_.data(), out_w_ * 4, user);
        } else {
            on_pixels(desktop_bgra_.data(), out_w_ * 4, user);
        }
        return GrabResult::NewFrame;
    }

private:
    DXGICapturer(
        HMODULE dxgi,
        HMODULE d3d11,
        ID3D11Device* dev,
        ID3D11DeviceContext* ctx,
        IDXGIOutputDuplication* dupl,
        ID3D11Texture2D* staging,
        int crop_x,
        int crop_y,
        int out_w,
        int out_h)
        : dxgi_(dxgi),
          d3d11_(d3d11),
          d3d_dev_(dev),
          d3d_ctx_(ctx),
          dupl_(dupl),
          staging_(staging),
          crop_x_(crop_x),
          crop_y_(crop_y),
          out_w_(out_w),
          out_h_(out_h),
          desktop_bgra_(static_cast<size_t>(out_w) * static_cast<size_t>(out_h) * 4, 0) {}

    void compose_cursor() {
        compose_bgra_ = desktop_bgra_;
        const int pw = static_cast<int>(ptr_shape_info_.Width);
        const int raw_ph = static_cast<int>(ptr_shape_info_.Height);
        const int pitch = static_cast<int>(ptr_shape_info_.Pitch);
        const int base_x = static_cast<int>(ptr_pos_.x) - crop_x_;
        const int base_y = static_cast<int>(ptr_pos_.y) - crop_y_;
        const size_t dst_stride = static_cast<size_t>(out_w_) * 4;

        if (ptr_shape_info_.Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MONOCHROME) {
            int h = raw_ph / 2;
            for (int py = 0; py < h; ++py) {
                int dy = base_y + py;
                if (dy < 0 || dy >= out_h_) continue;
                for (int px = 0; px < pw; ++px) {
                    int dx = base_x + px;
                    if (dx < 0 || dx >= out_w_) continue;
                    size_t and_idx = static_cast<size_t>(py) * static_cast<size_t>(pitch) + static_cast<size_t>(px >> 3);
                    size_t xor_idx = static_cast<size_t>(py + h) * static_cast<size_t>(pitch) + static_cast<size_t>(px >> 3);
                    if (and_idx >= ptr_shape_.size() || xor_idx >= ptr_shape_.size()) continue;
                    uint8_t mask = static_cast<uint8_t>(0x80 >> (px & 7));
                    bool and_bit = (ptr_shape_[and_idx] & mask) != 0;
                    bool xor_bit = (ptr_shape_[xor_idx] & mask) != 0;
                    uint8_t* dst = compose_bgra_.data() + static_cast<size_t>(dy) * dst_stride + static_cast<size_t>(dx) * 4;
                    if (!and_bit && !xor_bit) {
                        dst[0] = 0;
                        dst[1] = 0;
                        dst[2] = 0;
                        dst[3] = 255;
                    } else if (!and_bit && xor_bit) {
                        dst[0] = 255;
                        dst[1] = 255;
                        dst[2] = 255;
                        dst[3] = 255;
                    } else if (and_bit && xor_bit) {
                        dst[0] ^= 0xFF;
                        dst[1] ^= 0xFF;
                        dst[2] ^= 0xFF;
                        dst[3] = 255;
                    }
                }
            }
        } else if (ptr_shape_info_.Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_COLOR) {
            for (int py = 0; py < raw_ph; ++py) {
                int dy = base_y + py;
                if (dy < 0 || dy >= out_h_) continue;
                for (int px = 0; px < pw; ++px) {
                    int dx = base_x + px;
                    if (dx < 0 || dx >= out_w_) continue;
                    size_t sidx = static_cast<size_t>(py) * static_cast<size_t>(pitch) + static_cast<size_t>(px) * 4;
                    if (sidx + 3 >= ptr_shape_.size()) continue;
                    uint8_t sb = ptr_shape_[sidx + 0];
                    uint8_t sg = ptr_shape_[sidx + 1];
                    uint8_t sr = ptr_shape_[sidx + 2];
                    uint8_t sa = ptr_shape_[sidx + 3];
                    if (sa == 0) continue;
                    uint8_t* dst = compose_bgra_.data() + static_cast<size_t>(dy) * dst_stride + static_cast<size_t>(dx) * 4;
                    if (sa == 255) {
                        dst[0] = sb;
                        dst[1] = sg;
                        dst[2] = sr;
                        dst[3] = 255;
                    } else {
                        uint32_t inv = 255U - sa;
                        dst[0] = static_cast<uint8_t>(std::min<uint32_t>(255U, sb + (static_cast<uint32_t>(dst[0]) * inv + 127U) / 255U));
                        dst[1] = static_cast<uint8_t>(std::min<uint32_t>(255U, sg + (static_cast<uint32_t>(dst[1]) * inv + 127U) / 255U));
                        dst[2] = static_cast<uint8_t>(std::min<uint32_t>(255U, sr + (static_cast<uint32_t>(dst[2]) * inv + 127U) / 255U));
                        dst[3] = 255;
                    }
                }
            }
        } else if (ptr_shape_info_.Type == DXGI_OUTDUPL_POINTER_SHAPE_TYPE_MASKED_COLOR) {
            for (int py = 0; py < raw_ph; ++py) {
                int dy = base_y + py;
                if (dy < 0 || dy >= out_h_) continue;
                for (int px = 0; px < pw; ++px) {
                    int dx = base_x + px;
                    if (dx < 0 || dx >= out_w_) continue;
                    size_t sidx = static_cast<size_t>(py) * static_cast<size_t>(pitch) + static_cast<size_t>(px) * 4;
                    if (sidx + 3 >= ptr_shape_.size()) continue;
                    uint8_t sb = ptr_shape_[sidx + 0];
                    uint8_t sg = ptr_shape_[sidx + 1];
                    uint8_t sr = ptr_shape_[sidx + 2];
                    uint8_t sa = ptr_shape_[sidx + 3];
                    uint8_t* dst = compose_bgra_.data() + static_cast<size_t>(dy) * dst_stride + static_cast<size_t>(dx) * 4;
                    if (sa == 0) {
                        dst[0] = sb;
                        dst[1] = sg;
                        dst[2] = sr;
                        dst[3] = 255;
                    } else if (sa == 0xFF) {
                        dst[0] ^= sb;
                        dst[1] ^= sg;
                        dst[2] ^= sr;
                        dst[3] = 255;
                    }
                }
            }
        }
    }

    HMODULE dxgi_ = nullptr;
    HMODULE d3d11_ = nullptr;
    ID3D11Device* d3d_dev_ = nullptr;
    ID3D11DeviceContext* d3d_ctx_ = nullptr;
    IDXGIOutputDuplication* dupl_ = nullptr;
    ID3D11Texture2D* staging_ = nullptr;
    int crop_x_ = 0;
    int crop_y_ = 0;
    int out_w_ = 0;
    int out_h_ = 0;
    bool has_desktop_ = false;
    bool dirty_ = false;
    bool access_lost_ = false;
    std::vector<uint8_t> desktop_bgra_;
    std::vector<uint8_t> compose_bgra_;
    POINT ptr_pos_ = {};
    bool ptr_visible_ = false;
    DXGI_OUTDUPL_POINTER_SHAPE_INFO ptr_shape_info_ = {};
    std::vector<uint8_t> ptr_shape_;
};

class WGCCapturer final : public ScreenCapturer {
public:
    static std::unique_ptr<WGCCapturer> create(const pre_record_config_t& cfg, int cap_w, int cap_h, HMONITOR mon) {
        HMODULE combase = LoadLibraryA("combase.dll");
        HMODULE d3d11 = LoadLibraryA("d3d11.dll");
        if (!combase || !d3d11) {
            if (combase) FreeLibrary(combase);
            if (d3d11) FreeLibrary(d3d11);
            return nullptr;
        }
        auto pRoInit = reinterpret_cast<PFN_RoInitialize>(reinterpret_cast<void*>(GetProcAddress(combase, "RoInitialize")));
        auto pRoGet = reinterpret_cast<PFN_RoGetActivationFactory>(reinterpret_cast<void*>(GetProcAddress(combase, "RoGetActivationFactory")));
        auto pWinStr = reinterpret_cast<PFN_WindowsCreateStringReference>(reinterpret_cast<void*>(GetProcAddress(combase, "WindowsCreateStringReference")));
        auto pCreateD3D = reinterpret_cast<PFN_CreateDirect3D11DeviceFromDXGIDevice>(reinterpret_cast<void*>(GetProcAddress(d3d11, "CreateDirect3D11DeviceFromDXGIDevice")));
        auto pD3DCreate = reinterpret_cast<PFN_D3D11CreateDevice>(reinterpret_cast<void*>(GetProcAddress(d3d11, "D3D11CreateDevice")));
        if (!pRoInit || !pRoGet || !pWinStr || !pCreateD3D || !pD3DCreate) {
            FreeLibrary(combase);
            FreeLibrary(d3d11);
            return nullptr;
        }
        pRoInit(1); // RO_INIT_MULTITHREADED

        auto cap = std::unique_ptr<WGCCapturer>(new WGCCapturer(combase, d3d11, cfg, cap_w, cap_h, mon));
        if (!cap->init(pRoGet, pWinStr, pCreateD3D, pD3DCreate)) {
            return nullptr;
        }
        return cap;
    }

    ~WGCCapturer() override {
        close_winrt(session_);
        safe_winrt_release(session_);
        close_winrt(frame_pool_);
        safe_winrt_release(frame_pool_);
        safe_winrt_release(item_);
        safe_winrt_release(winrt_dev_);
        safe_release(staging_[0]);
        safe_release(staging_[1]);
        safe_release(d3d_ctx_);
        safe_release(d3d_dev_);
        if (d3d11_) FreeLibrary(d3d11_);
        if (combase_) FreeLibrary(combase_);
    }

    uint32_t method() const override { return PRE_METHOD_WGC; }
    int width() const override { return out_w_; }
    int height() const override { return out_h_; }

    GrabResult grab_bgra_direct(bool /*draw_cursor*/, PixelFrameCallback on_pixels, void* user) override {
        if (!frame_pool_ || !d3d_dev_ || !d3d_ctx_ || !on_pixels) return GrabResult::NoFrame;
        auto* pool = static_cast<PRE_IDirect3D11CaptureFramePool*>(frame_pool_);

        void* frame = nullptr;
        // Drain to latest arrived frame for crisp low latency and return skipped WinRT frames promptly.
        for (int tries = 0; tries < 6; ++tries) {
            void* next_frame = nullptr;
            if (FAILED(pool->lpVtbl->TryGetNextFrame(pool, &next_frame)) || !next_frame) break;
            close_winrt(frame);
            safe_winrt_release(frame);
            frame = next_frame;
        }

        auto try_map_slot = [&](int slot, UINT map_flags) -> HRESULT {
            if (slot < 0 || slot > 1 || !staging_[slot]) return E_FAIL;
            D3D11_MAPPED_SUBRESOURCE mapped = {};
            HRESULT hr = d3d_ctx_->Map(staging_[slot], 0, D3D11_MAP_READ, map_flags, &mapped);
            if (SUCCEEDED(hr)) {
                const size_t row_bytes = static_cast<size_t>(out_w_) * 4;
                copy_buf_.resize(row_bytes * static_cast<size_t>(out_h_));
                const uint8_t* src = static_cast<const uint8_t*>(mapped.pData);
                for (int y = 0; y < out_h_; ++y) {
                    std::memcpy(
                        copy_buf_.data() + static_cast<size_t>(y) * row_bytes,
                        src + static_cast<size_t>(y) * mapped.RowPitch,
                        row_bytes);
                }
                d3d_ctx_->Unmap(staging_[slot], 0);
                on_pixels(copy_buf_.data(), out_w_ * 4, user);
            }
            return hr;
        };

        if (frame) {
            int copy_slot = (pending_slot_ == 0) ? 1 : 0;
            bool copied = false;
            void* surface = nullptr;
            auto* fobj = static_cast<PRE_IDirect3D11CaptureFrame*>(frame);
            if (SUCCEEDED(fobj->lpVtbl->get_Surface(fobj, &surface)) && surface) {
                PRE_IDirect3DDxgiInterfaceAccess* access = nullptr;
                auto* unk = static_cast<IUnknown*>(surface);
                if (SUCCEEDED(unk->QueryInterface(kIID_IDirect3DDxgiInterfaceAccess, reinterpret_cast<void**>(&access))) && access) {
                    ID3D11Texture2D* src_tex = nullptr;
                    if (SUCCEEDED(access->lpVtbl->GetInterface(access, kIID_ID3D11Texture2D, reinterpret_cast<void**>(&src_tex))) && src_tex) {
                        copied = copy_texture_to_staging(src_tex, copy_slot);
                        src_tex->Release();
                    }
                    access->lpVtbl->base.Release(access);
                }
                close_winrt(surface);
                safe_winrt_release(surface);
            }
            close_winrt(frame);
            safe_winrt_release(frame);

            if (copied) {
                if (!has_delivered_) {
                    // Wait once on frame 0 so the initial encoded frame starts with real pixels.
                    if (SUCCEEDED(try_map_slot(copy_slot, 0))) {
                        has_delivered_ = true;
                        pending_slot_ = -1;
                        return GrabResult::NewFrame;
                    }
                    pending_slot_ = copy_slot;
                    return GrabResult::NoFrame;
                }
                if (pending_slot_ != -1) {
                    HRESULT mhr = try_map_slot(pending_slot_, D3D11_MAP_FLAG_DO_NOT_WAIT);
                    pending_slot_ = copy_slot;
                    if (SUCCEEDED(mhr)) {
                        return GrabResult::NewFrame;
                    }
                    return GrabResult::Unchanged;
                }
                HRESULT mhr = try_map_slot(copy_slot, D3D11_MAP_FLAG_DO_NOT_WAIT);
                if (SUCCEEDED(mhr)) {
                    pending_slot_ = -1;
                    return GrabResult::NewFrame;
                }
                pending_slot_ = copy_slot;
                return GrabResult::Unchanged;
            }
        }

        if (pending_slot_ != -1) {
            HRESULT mhr = try_map_slot(pending_slot_, D3D11_MAP_FLAG_DO_NOT_WAIT);
            if (SUCCEEDED(mhr)) {
                has_delivered_ = true;
                pending_slot_ = -1;
                return GrabResult::NewFrame;
            }
            return has_delivered_ ? GrabResult::Unchanged : GrabResult::NoFrame;
        }
        return has_delivered_ ? GrabResult::Unchanged : GrabResult::NoFrame;
    }

private:
    WGCCapturer(HMODULE combase, HMODULE d3d11, const pre_record_config_t& cfg, int out_w, int out_h, HMONITOR mon)
        : combase_(combase), d3d11_(d3d11), cfg_(cfg), out_w_(even_floor(out_w)), out_h_(even_floor(out_h)), mon_(mon) {}

    static void close_winrt(void* obj) {
        if (!obj) return;
        static const IID kIID_IClosable = {0x30D5A829, 0x7FA4, 0x4026, {0x83, 0xBB, 0xD7, 0x5B, 0xAE, 0x4E, 0xA9, 0x9E}};
        PRE_IClosable* cl = nullptr;
        if (SUCCEEDED(static_cast<IUnknown*>(obj)->QueryInterface(kIID_IClosable, reinterpret_cast<void**>(&cl))) && cl) {
            cl->lpVtbl->Close(cl);
            cl->lpVtbl->base.base.Release(cl);
        }
    }

    bool copy_texture_to_staging(ID3D11Texture2D* src_tex, int slot) {
        if (slot < 0 || slot > 1) return false;
        D3D11_TEXTURE2D_DESC sdesc = {};
        src_tex->GetDesc(&sdesc);
        if (!staging_[slot]) {
            D3D11_TEXTURE2D_DESC d = {};
            d.Width = static_cast<UINT>(out_w_);
            d.Height = static_cast<UINT>(out_h_);
            d.MipLevels = 1;
            d.ArraySize = 1;
            d.Format = DXGI_FORMAT_B8G8R8A8_UNORM;
            d.SampleDesc.Count = 1;
            d.Usage = D3D11_USAGE_STAGING;
            d.CPUAccessFlags = D3D11_CPU_ACCESS_READ;
            if (FAILED(d3d_dev_->CreateTexture2D(&d, nullptr, &staging_[slot]))) return false;
        }
        int sx = std::max(0, crop_x_);
        int sy = std::max(0, crop_y_);
        int copy_w = std::min(out_w_, std::max(0, static_cast<int>(sdesc.Width) - sx));
        int copy_h = std::min(out_h_, std::max(0, static_cast<int>(sdesc.Height) - sy));
        if (copy_w <= 0 || copy_h <= 0) return false;

        D3D11_BOX box = {};
        box.left = static_cast<UINT>(sx);
        box.top = static_cast<UINT>(sy);
        box.right = static_cast<UINT>(sx + copy_w);
        box.bottom = static_cast<UINT>(sy + copy_h);
        box.front = 0;
        box.back = 1;
        d3d_ctx_->CopySubresourceRegion(staging_[slot], 0, 0, 0, 0, src_tex, 0, &box);
        d3d_ctx_->Flush();
        return true;
    }

    bool init(
        PFN_RoGetActivationFactory pRoGet,
        PFN_WindowsCreateStringReference pWinStr,
        PFN_CreateDirect3D11DeviceFromDXGIDevice pCreateD3D,
        PFN_D3D11CreateDevice pD3DCreate) {
        D3D_FEATURE_LEVEL levels[] = {D3D_FEATURE_LEVEL_11_1, D3D_FEATURE_LEVEL_11_0};
        D3D_FEATURE_LEVEL chosen = D3D_FEATURE_LEVEL_11_0;
        HRESULT hr = pD3DCreate(
            nullptr, D3D_DRIVER_TYPE_HARDWARE, nullptr, D3D11_CREATE_DEVICE_BGRA_SUPPORT,
            levels, 2, D3D11_SDK_VERSION, &d3d_dev_, &chosen, &d3d_ctx_);
        if (FAILED(hr) || !d3d_dev_) return false;

        IDXGIDevice* dxgi_dev = nullptr;
        if (FAILED(d3d_dev_->QueryInterface(IID_PPV_ARGS(&dxgi_dev))) || !dxgi_dev) return false;
        IDXGIAdapter* base_adp = nullptr;
        if (SUCCEEDED(dxgi_dev->GetAdapter(&base_adp)) && base_adp) {
            IDXGIAdapter1* adp1 = nullptr;
            if (SUCCEEDED(base_adp->QueryInterface(kIID_IDXGIAdapter1, reinterpret_cast<void**>(&adp1))) && adp1) {
                DXGI_ADAPTER_DESC1 adesc = {};
                bool is_virt = SUCCEEDED(adp1->GetDesc1(&adesc)) && is_software_or_virtual_adapter_desc(adesc);
                adp1->Release();
                if (is_virt) {
                    base_adp->Release();
                    dxgi_dev->Release();
                    return false;
                }
            }
            base_adp->Release();
        }
        IUnknown* winrt_unk = nullptr;
        hr = pCreateD3D(dxgi_dev, &winrt_unk);
        dxgi_dev->Release();
        if (FAILED(hr) || !winrt_unk) return false;
        hr = winrt_unk->QueryInterface(kIID_IDirect3DDevice, &winrt_dev_);
        winrt_unk->Release();
        if (FAILED(hr) || !winrt_dev_) return false;

        const wchar_t* cls_item = L"Windows.Graphics.Capture.GraphicsCaptureItem";
        PRE_HSTRING_HEADER hdr1 = {};
        PRE_HSTRING hs1 = nullptr;
        if (FAILED(pWinStr(cls_item, static_cast<UINT32>(wcslen(cls_item)), &hdr1, &hs1))) return false;
        PRE_IGraphicsCaptureItemInterop* interop = nullptr;
        if (FAILED(pRoGet(hs1, kIID_IGraphicsCaptureItemInterop, reinterpret_cast<void**>(&interop))) || !interop) return false;

        if (cfg_.source_mode == PRE_SOURCE_WINDOW && cfg_.hwnd != 0) {
            hr = interop->lpVtbl->CreateForWindow(interop, reinterpret_cast<HWND>(cfg_.hwnd), kIID_IGraphicsCaptureItem, &item_);
        } else {
            if (!mon_) {
                POINT pt = {cfg_.left + out_w_ / 2, cfg_.top + out_h_ / 2};
                mon_ = MonitorFromPoint(pt, MONITOR_DEFAULTTONEAREST);
            }
            hr = interop->lpVtbl->CreateForMonitor(interop, mon_, kIID_IGraphicsCaptureItem, &item_);
            MONITORINFO mi = {};
            mi.cbSize = sizeof(mi);
            if (GetMonitorInfoW(mon_, &mi) && cfg_.source_mode == PRE_SOURCE_REGION) {
                if (cfg_.left < mi.rcMonitor.left ||
                    cfg_.top < mi.rcMonitor.top ||
                    (cfg_.left + out_w_) > mi.rcMonitor.right ||
                    (cfg_.top + out_h_) > mi.rcMonitor.bottom) {
                    interop->lpVtbl->base.Release(interop);
                    return false;
                }
                crop_x_ = std::max(0L, static_cast<long>(cfg_.left) - mi.rcMonitor.left);
                crop_y_ = std::max(0L, static_cast<long>(cfg_.top) - mi.rcMonitor.top);
            }
        }
        interop->lpVtbl->base.Release(interop);
        if (FAILED(hr) || !item_) return false;

        auto* gci = static_cast<PRE_IGraphicsCaptureItem*>(item_);
        PRE_SizeInt32 item_size = {out_w_, out_h_};
        gci->lpVtbl->get_Size(gci, &item_size);
        if (item_size.Width < 2 || item_size.Height < 2) return false;
        if (cfg_.source_mode != PRE_SOURCE_REGION) {
            out_w_ = even_floor(item_size.Width);
            out_h_ = even_floor(item_size.Height);
        }

        const wchar_t* cls_pool = L"Windows.Graphics.Capture.Direct3D11CaptureFramePool";
        PRE_HSTRING_HEADER hdr2 = {};
        PRE_HSTRING hs2 = nullptr;
        if (FAILED(pWinStr(cls_pool, static_cast<UINT32>(wcslen(cls_pool)), &hdr2, &hs2))) return false;
        PRE_IDirect3D11CaptureFramePoolStatics* statics2 = nullptr;
        if (SUCCEEDED(pRoGet(hs2, kIID_IDirect3D11CaptureFramePoolStatics2, reinterpret_cast<void**>(&statics2))) && statics2) {
            hr = statics2->lpVtbl->Create(statics2, winrt_dev_, 87 /*B8G8R8A8*/, 2, item_size, &frame_pool_);
            statics2->lpVtbl->base.base.Release(statics2);
        } else {
            PRE_IDirect3D11CaptureFramePoolStatics* statics1 = nullptr;
            if (SUCCEEDED(pRoGet(hs2, kIID_IDirect3D11CaptureFramePoolStatics, reinterpret_cast<void**>(&statics1))) && statics1) {
                hr = statics1->lpVtbl->Create(statics1, winrt_dev_, 87, 2, item_size, &frame_pool_);
                statics1->lpVtbl->base.base.Release(statics1);
            }
        }
        if (FAILED(hr) || !frame_pool_) return false;

        auto* pool = static_cast<PRE_IDirect3D11CaptureFramePool*>(frame_pool_);
        if (FAILED(pool->lpVtbl->CreateCaptureSession(pool, item_, &session_)) || !session_) return false;

        PRE_IGraphicsCaptureSession2* s2 = nullptr;
        if (SUCCEEDED(static_cast<IUnknown*>(session_)->QueryInterface(kIID_IGraphicsCaptureSession2, reinterpret_cast<void**>(&s2))) && s2) {
            s2->lpVtbl->put_IsCursorCaptureEnabled(s2, cfg_.include_cursor ? 1 : 0);
            s2->lpVtbl->base.base.Release(s2);
        }
        PRE_IGraphicsCaptureSession3* s3 = nullptr;
        if (SUCCEEDED(static_cast<IUnknown*>(session_)->QueryInterface(kIID_IGraphicsCaptureSession3, reinterpret_cast<void**>(&s3))) && s3) {
            s3->lpVtbl->put_IsBorderRequired(s3, 0);
            s3->lpVtbl->base.base.Release(s3);
        }
        PRE_IGraphicsCaptureSession5* s5 = nullptr;
        if (SUCCEEDED(static_cast<IUnknown*>(session_)->QueryInterface(kIID_IGraphicsCaptureSession5, reinterpret_cast<void**>(&s5))) && s5) {
            int target_fps = cfg_.fps > 0 ? cfg_.fps : 30;
            PRE_TimeSpan ts = {std::max<int64_t>(10000LL, (10000000LL / target_fps) * 80 / 100)};
            s5->lpVtbl->put_MinUpdateInterval(s5, ts);
            s5->lpVtbl->base.base.Release(s5);
        }
        auto* sess1 = static_cast<PRE_IGraphicsCaptureSession*>(session_);
        if (FAILED(sess1->lpVtbl->StartCapture(sess1))) return false;
        return true;
    }

    HMODULE combase_ = nullptr;
    HMODULE d3d11_ = nullptr;
    pre_record_config_t cfg_;
    int out_w_;
    int out_h_;
    int crop_x_ = 0;
    int crop_y_ = 0;
    HMONITOR mon_ = nullptr;
    ID3D11Device* d3d_dev_ = nullptr;
    ID3D11DeviceContext* d3d_ctx_ = nullptr;
    ID3D11Texture2D* staging_[2] = {nullptr, nullptr};
    std::vector<uint8_t> copy_buf_;
    void* winrt_dev_ = nullptr;
    void* item_ = nullptr;
    void* frame_pool_ = nullptr;
    void* session_ = nullptr;
    int pending_slot_ = -1;
    bool has_delivered_ = false;
};

// ---- WASAPI Audio Capture Helper (System/Process Loopback + Optional Mic) ----
class AudioCapturer {
public:
    ~AudioCapturer() { stop(); }

    bool init(bool loopback, bool process_only, uint32_t pid, bool mic) {
        if (!loopback && !mic) return false;
        CoInitializeEx(nullptr, COINIT_MULTITHREADED);

        if (loopback) {
            if (process_only && pid != 0) {
                loop_client_ = open_process_loopback(pid);
            }
            if (!loop_client_) {
                loop_client_ = open_endpoint(eRender, AUDCLNT_STREAMFLAGS_LOOPBACK);
            }
            if (loop_client_) {
                setup_capture(loop_client_, &loop_cap_, &loop_wfx_, true);
            }
        }
        if (mic) {
            mic_client_ = open_endpoint(eCapture, 0);
            if (mic_client_) {
                setup_capture(mic_client_, &mic_cap_, &mic_wfx_, false);
            }
        }
        if (!loop_cap_ && !mic_cap_) return false;
        if (loop_client_) loop_client_->Start();
        if (mic_client_) mic_client_->Start();
        return true;
    }

    // Drain available audio packets from loopback/mic and write interleaved stereo 48kHz float32 into out.
    void drain_mixed_stereo_48k(std::vector<float>& out) {
        out.clear();
        std::vector<float> loop_pcm;
        std::vector<float> mic_pcm;
        if (loop_cap_ && loop_wfx_) drain_stream(loop_cap_, loop_wfx_, loop_pcm);
        if (mic_cap_ && mic_wfx_) drain_stream(mic_cap_, mic_wfx_, mic_pcm);

        size_t n = std::max(loop_pcm.size(), mic_pcm.size());
        if (n == 0) return;
        out.resize(n, 0.0f);
        for (size_t i = 0; i < n; ++i) {
            float v = 0.0f;
            if (i < loop_pcm.size()) v += loop_pcm[i];
            if (i < mic_pcm.size()) v += mic_pcm[i];
            out[i] = std::max(-0.98f, std::min(0.98f, v));
        }
    }

    void stop() {
        if (loop_client_) loop_client_->Stop();
        if (mic_client_) mic_client_->Stop();
        safe_release(loop_cap_);
        safe_release(mic_cap_);
        safe_release(loop_client_);
        safe_release(mic_client_);
        if (loop_wfx_) { CoTaskMemFree(loop_wfx_); loop_wfx_ = nullptr; }
        if (mic_wfx_) { CoTaskMemFree(mic_wfx_); mic_wfx_ = nullptr; }
    }

private:
    static IAudioClient* open_process_loopback(uint32_t pid) {
        HMODULE mmdev = LoadLibraryA("mmdevapi.dll");
        if (!mmdev) return nullptr;
        auto pAct = reinterpret_cast<PFN_ActivateAudioInterfaceAsync>(
            reinterpret_cast<void*>(GetProcAddress(mmdev, "ActivateAudioInterfaceAsync")));
        if (!pAct) {
            FreeLibrary(mmdev);
            return nullptr;
        }
        PRE_AudioClientActivationParams params = {};
        params.ActivationType = 1; // AUDIOCLIENT_ACTIVATION_TYPE_PROCESS_LOOPBACK
        params.ProcessLoopbackParams.TargetProcessId = pid;
        params.ProcessLoopbackParams.ProcessLoopbackMode = 0; // PROCESS_LOOPBACK_MODE_INCLUDE_TARGET_PROCESS_TREE

        PROPVARIANT pv;
        PropVariantInit(&pv);
        pv.vt = VT_BLOB;
        pv.blob.cbSize = sizeof(params);
        pv.blob.pBlobData = reinterpret_cast<BYTE*>(&params);

        auto* handler = new LoopbackActivateHandler();
        IUnknown* op = nullptr;
        static const IID kIID_AC = {0x1CB9AD4C, 0xDBFA, 0x4C32, {0xB1, 0x78, 0xC2, 0xF5, 0x68, 0xA7, 0x03, 0xB2}};
        HRESULT hr = pAct(L"VAD\\Process_Loopback", kIID_AC, &pv, handler, &op);
        IAudioClient* client = nullptr;
        if (SUCCEEDED(hr)) {
            client = handler->wait_result(1500);
        }
        safe_release(op);
        handler->Release();
        FreeLibrary(mmdev);
        return client;
    }

    static IAudioClient* open_endpoint(EDataFlow flow, DWORD flags) {
        static const CLSID kCLSID_MMDevEnum = {0xBCDE0395, 0xE52F, 0x467C, {0x8E, 0x3D, 0xC4, 0x57, 0x92, 0x91, 0x69, 0x2E}};
        static const IID kIID_MMDevEnum = {0xA95664D2, 0x9614, 0x4F35, {0xA7, 0x46, 0xDE, 0x8D, 0xB6, 0x36, 0x17, 0xE6}};
        IMMDeviceEnumerator* en = nullptr;
        if (FAILED(CoCreateInstance(kCLSID_MMDevEnum, nullptr, CLSCTX_ALL, kIID_MMDevEnum, reinterpret_cast<void**>(&en))) || !en) {
            return nullptr;
        }
        IMMDevice* dev = nullptr;
        HRESULT hr = en->GetDefaultAudioEndpoint(flow, eConsole, &dev);
        en->Release();
        if (FAILED(hr) || !dev) return nullptr;
        IAudioClient* ac = nullptr;
        hr = dev->Activate(kIID_IAudioClientLocal, CLSCTX_ALL, nullptr, reinterpret_cast<void**>(&ac));
        dev->Release();
        (void)flags;
        return SUCCEEDED(hr) ? ac : nullptr;
    }

    static void setup_capture(IAudioClient* ac, IAudioCaptureClient** out_cap, WAVEFORMATEX** out_wfx, bool loopback) {
        WAVEFORMATEX* wfx = nullptr;
        if (FAILED(ac->GetMixFormat(&wfx)) || !wfx) {
            // Process loopback clients often do not support GetMixFormat; ask for 48kHz stereo float32 directly
            wfx = static_cast<WAVEFORMATEX*>(CoTaskMemAlloc(sizeof(WAVEFORMATEX)));
            wfx->wFormatTag = WAVE_FORMAT_IEEE_FLOAT;
            wfx->nChannels = 2;
            wfx->nSamplesPerSec = 48000;
            wfx->wBitsPerSample = 32;
            wfx->nBlockAlign = 8;
            wfx->nAvgBytesPerSec = 48000 * 8;
            wfx->cbSize = 0;
        }
        // Normalize requested format to 48kHz stereo float32 with OS auto-convert
        WAVEFORMATEX req = {};
        req.wFormatTag = WAVE_FORMAT_IEEE_FLOAT;
        req.nChannels = 2;
        req.nSamplesPerSec = 48000;
        req.wBitsPerSample = 32;
        req.nBlockAlign = 8;
        req.nAvgBytesPerSec = 48000 * 8;
        DWORD flags = AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM | AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY;
        if (loopback) flags |= AUDCLNT_STREAMFLAGS_LOOPBACK;

        HRESULT hr = ac->Initialize(AUDCLNT_SHAREMODE_SHARED, flags, 2000000, 0, &req, nullptr);
        if (FAILED(hr)) {
            hr = ac->Initialize(AUDCLNT_SHAREMODE_SHARED, loopback ? AUDCLNT_STREAMFLAGS_LOOPBACK : 0, 2000000, 0, wfx, nullptr);
        } else {
            *wfx = req;
        }
        if (FAILED(hr)) {
            CoTaskMemFree(wfx);
            return;
        }
        static const IID kIID_ACC = {0xC8ADBD64, 0xE71E, 0x48A0, {0xA4, 0xDE, 0x18, 0x5C, 0x39, 0x5C, 0xD3, 0x17}};
        IAudioCaptureClient* cap = nullptr;
        if (FAILED(ac->GetService(kIID_ACC, reinterpret_cast<void**>(&cap))) || !cap) {
            CoTaskMemFree(wfx);
            return;
        }
        *out_cap = cap;
        *out_wfx = wfx;
    }

    static void drain_stream(IAudioCaptureClient* cap, const WAVEFORMATEX* wfx, std::vector<float>& dst) {
        UINT32 pkt = 0;
        while (SUCCEEDED(cap->GetNextPacketSize(&pkt)) && pkt > 0) {
            BYTE* data = nullptr;
            UINT32 frames = 0;
            DWORD flags = 0;
            if (FAILED(cap->GetBuffer(&data, &frames, &flags, nullptr, nullptr))) break;
            size_t base = dst.size();
            dst.resize(base + size_t(frames) * 2, 0.0f);
            if (!(flags & 0x2 /*AUDCLNT_BUFFERFLAGS_SILENT*/) && data && wfx->nChannels >= 1) {
                const int ch = wfx->nChannels;
                if (wfx->wBitsPerSample == 32) {
                    const float* f = reinterpret_cast<const float*>(data);
                    for (UINT32 i = 0; i < frames; ++i) {
                        float l = f[i * ch];
                        float r = ch >= 2 ? f[i * ch + 1] : l;
                        dst[base + i * 2] = l;
                        dst[base + i * 2 + 1] = r;
                    }
                } else if (wfx->wBitsPerSample == 16) {
                    const int16_t* s = reinterpret_cast<const int16_t*>(data);
                    for (UINT32 i = 0; i < frames; ++i) {
                        float l = float(s[i * ch]) / 32768.0f;
                        float r = ch >= 2 ? float(s[i * ch + 1]) / 32768.0f : l;
                        dst[base + i * 2] = l;
                        dst[base + i * 2 + 1] = r;
                    }
                }
            }
            cap->ReleaseBuffer(frames);
        }
    }

    IAudioClient* loop_client_ = nullptr;
    IAudioClient* mic_client_ = nullptr;
    IAudioCaptureClient* loop_cap_ = nullptr;
    IAudioCaptureClient* mic_cap_ = nullptr;
    WAVEFORMATEX* loop_wfx_ = nullptr;
    WAVEFORMATEX* mic_wfx_ = nullptr;
};

// ---- Recording Session ----
struct pre_session_s {
    pre_record_config_t cfg = {};
    std::string output_path;
    std::wstring wide_output_path;

    CRITICAL_SECTION cs;
    HANDLE thread = nullptr;
    volatile LONG stop_flag = 0;
    volatile LONG paused_flag = 0;
    volatile LONG active_flag = 0;

    uint32_t capture_method = PRE_METHOD_GDI;
    int32_t width = 0;
    int32_t height = 0;
    int64_t frames_encoded = 0;
    int64_t dropped_frames = 0;
    int64_t elapsed_ms = 0;
    bool using_hardware = false;
    bool created_ok = false;

    pre_session_s() { InitializeCriticalSection(&cs); }
    ~pre_session_s() { DeleteCriticalSection(&cs); }
};

static int flush_encoder(AVFormatContext* fmt, AVCodecContext* enc, AVStream* st, CRITICAL_SECTION* mux_cs) {
    if (!fmt || !enc || !st) return 0;
    int ret = avcodec_send_frame(enc, nullptr);
    if (ret < 0 && ret != AVERROR_EOF) return ret;
    AVPacket* pkt = av_packet_alloc();
    while (true) {
        ret = avcodec_receive_packet(enc, pkt);
        if (ret == AVERROR(EAGAIN) || ret == AVERROR_EOF) break;
        if (ret < 0) {
            av_packet_free(&pkt);
            return ret;
        }
        av_packet_rescale_ts(pkt, enc->time_base, st->time_base);
        pkt->stream_index = st->index;
        if (mux_cs) EnterCriticalSection(mux_cs);
        int wret = av_interleaved_write_frame(fmt, pkt);
        if (mux_cs) LeaveCriticalSection(mux_cs);
        av_packet_unref(pkt);
        if (wret < 0) {
            av_packet_free(&pkt);
            return wret;
        }
    }
    av_packet_free(&pkt);
    return 0;
}

static int send_encode_frame(
    AVFormatContext* fmt, AVCodecContext* enc, AVStream* st, AVFrame* frame, AVPacket* work_pkt = nullptr) {
    int ret = avcodec_send_frame(enc, frame);
    if (ret < 0) return ret;
    AVPacket* owned_pkt = work_pkt ? nullptr : av_packet_alloc();
    AVPacket* pkt = work_pkt ? work_pkt : owned_pkt;
    if (!pkt) return AVERROR(ENOMEM);
    while (true) {
        ret = avcodec_receive_packet(enc, pkt);
        if (ret == AVERROR(EAGAIN) || ret == AVERROR_EOF) break;
        if (ret < 0) {
            av_packet_unref(pkt);
            if (owned_pkt) av_packet_free(&owned_pkt);
            return ret;
        }
        av_packet_rescale_ts(pkt, enc->time_base, st->time_base);
        pkt->stream_index = st->index;
        int wret = av_interleaved_write_frame(fmt, pkt);
        av_packet_unref(pkt);
        if (wret < 0) {
            if (owned_pkt) av_packet_free(&owned_pkt);
            return wret;
        }
    }
    if (owned_pkt) av_packet_free(&owned_pkt);
    return 0;
}

static int64_t compute_auto_video_kbps(int w, int h, int fps) {
    int64_t kbps = (static_cast<int64_t>(std::max(2, w)) *
                    static_cast<int64_t>(std::max(2, h)) *
                    static_cast<int64_t>(std::max(1, fps))) /
                   4500LL;
    return std::clamp(kbps, int64_t(6000), int64_t(24000));
}

static void configure_h264_encoder(
    AVCodecContext* ctx,
    const AVCodec* codec,
    AVFormatContext* fmt,
    int w,
    int h,
    int fps,
    int64_t video_kbps,
    int crf,
    bool live_zerolatency,
    bool lossless_raw = false) {
    const bool is_mf = (std::strcmp(codec->name, "h264_mf") == 0);
    const bool is_x264 = (std::strcmp(codec->name, "libx264") == 0);

    SYSTEM_INFO si = {};
    GetSystemInfo(&si);
    int logical_cpus = std::max(1, static_cast<int>(si.dwNumberOfProcessors));
    int live_threads = std::clamp(logical_cpus / 3, 1, 4);

    ctx->width = w;
    ctx->height = h;
    ctx->time_base = AVRational{1, fps};
    ctx->framerate = AVRational{fps, 1};
    ctx->gop_size = fps * 2;
    ctx->max_b_frames = (is_mf || live_zerolatency) ? 0 : 2;
    ctx->level = 41;

    if (!is_mf && lossless_raw) {
        // Full 4:4:4 chroma at high quality so UI text and colored edges retain
        // single-pixel precision before GIF palette quantization.
        ctx->pix_fmt = AV_PIX_FMT_YUV444P;
        ctx->profile = AV_PROFILE_H264_HIGH_444_PREDICTIVE;
        ctx->bit_rate = 0;
        av_opt_set(ctx->priv_data, "crf", live_zerolatency ? "12" : "10", 0);
        if (is_x264) {
            if (live_zerolatency) {
                ctx->thread_count = live_threads;
                av_opt_set(ctx->priv_data, "preset", "ultrafast", 0);
                av_opt_set(ctx->priv_data, "x264-params", "rc-lookahead=0:sync-lookahead=0:sliced-threads=0", 0);
            } else {
                av_opt_set(ctx->priv_data, "preset", "veryfast", 0);
                av_opt_set(ctx->priv_data, "tune", "zerolatency", 0);
            }
            av_opt_set(ctx->priv_data, "profile", "high444", 0);
        }
    } else if (is_mf) {
        ctx->pix_fmt = AV_PIX_FMT_NV12;
        ctx->profile = AV_PROFILE_H264_HIGH;
        // Require real GPU hardware MFT; if unavailable, avcodec_open2 fails and falls back to libx264
        // rather than silently using Microsoft's low-quality software H264 Encoder MFT.
        av_opt_set(ctx->priv_data, "hw_encoding", "1", 0);
        if (live_zerolatency) {
            av_opt_set(ctx->priv_data, "scenario", "live_streaming", 0);
        }
        int64_t target_kbps = (video_kbps > 0) ? video_kbps : compute_auto_video_kbps(w, h, fps);
        ctx->bit_rate = target_kbps * 1000LL;
        if (video_kbps > 0) {
            ctx->rc_max_rate = target_kbps * 1150LL;
            ctx->rc_buffer_size = target_kbps * 2000LL;
            av_opt_set(ctx->priv_data, "rate_control", "pc_vbr", 0);
        } else {
            ctx->rc_max_rate = target_kbps * 1500LL;
            ctx->rc_buffer_size = target_kbps * 2000LL;
            av_opt_set(ctx->priv_data, "rate_control", "u_vbr", 0);
            av_opt_set(ctx->priv_data, "quality", "85", 0);
        }
    } else {
        ctx->pix_fmt = AV_PIX_FMT_YUV420P;
        ctx->profile = AV_PROFILE_H264_HIGH;
        int eff_crf = (live_zerolatency && video_kbps <= 0) ? 20 : (crf > 0 ? crf : 18);
        char crf_buf[16];
        std::snprintf(crf_buf, sizeof(crf_buf), "%d", eff_crf);
        if (video_kbps > 0 && !live_zerolatency) {
            // CRF-capped VBV preserves near-lossless CRF quality on desktop UI while enforcing
            // the target ceiling for WeChat file-size limits.
            ctx->bit_rate = 0;
            ctx->rc_max_rate = video_kbps * 1000LL;
            ctx->rc_buffer_size = std::max(video_kbps * 1000LL, (video_kbps * 3LL / 2LL) * 1000LL);
            av_opt_set(ctx->priv_data, "crf", crf_buf, 0);
        } else if (video_kbps > 0) {
            ctx->bit_rate = video_kbps * 1000LL;
            ctx->rc_max_rate = video_kbps * 1100LL;
            ctx->rc_buffer_size = video_kbps * 2000LL;
        } else {
            ctx->bit_rate = 0;
            av_opt_set(ctx->priv_data, "crf", crf_buf, 0);
        }
        if (is_x264) {
            if (live_zerolatency) {
                ctx->thread_count = live_threads;
                av_opt_set(ctx->priv_data, "preset", "ultrafast", 0);
                av_opt_set(ctx->priv_data, "x264-params", "rc-lookahead=0:sync-lookahead=0:sliced-threads=0", 0);
            } else {
                av_opt_set(ctx->priv_data, "preset", "medium", 0);
            }
            av_opt_set(ctx->priv_data, "profile", "high", 0);
        }
    }
    if (fmt && (fmt->oformat->flags & AVFMT_GLOBALHEADER)) {
        ctx->flags |= AV_CODEC_FLAG_GLOBAL_HEADER;
    }
}

struct EncodePipeline {
    CRITICAL_SECTION cs = {};
    CONDITION_VARIABLE cv = {};

    int w = 0;
    int h = 0;
    int fps = 30;

    std::vector<uint8_t> staging_bgra;
    std::vector<uint8_t> encode_bgra;
    int staging_stride = 0;
    bool has_pending = false;
    bool pending_unchanged = false;
    bool encoding_busy = false;
    bool stop = false;
    int64_t next_vpts = 0;
    int64_t next_apts = 0;

    pre_session_s* sess = nullptr;
    AudioCapturer* audio = nullptr;
    bool has_audio = false;
    AVFormatContext* fmt = nullptr;
    AVCodecContext* venc = nullptr;
    AVStream* vst = nullptr;
    AVCodecContext* aenc = nullptr;
    AVStream* ast = nullptr;
    AVAudioFifo* afifo = nullptr;
    SwsContext* sws = nullptr;
    AVFrame* yuv_frame = nullptr;
    AVPacket* work_pkt = nullptr;
};

static DWORD WINAPI encode_thread_proc(LPVOID param) {
    auto* p = static_cast<EncodePipeline*>(param);
    CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    SetThreadPriority(GetCurrentThread(), THREAD_PRIORITY_BELOW_NORMAL);

    std::vector<float> audio_interleaved;
    std::vector<float> ch_l, ch_r;

    auto drain_audio = [&]() {
        if (!p->has_audio || !p->audio || !p->afifo || !p->aenc) return;
        p->audio->drain_mixed_stereo_48k(audio_interleaved);
        if (InterlockedCompareExchange(&p->sess->paused_flag, 0, 0) != 0) {
            return;
        }
        if (!audio_interleaved.empty()) {
            int nsamp = static_cast<int>(audio_interleaved.size() / 2);
            ch_l.resize(static_cast<size_t>(nsamp));
            ch_r.resize(static_cast<size_t>(nsamp));
            for (int i = 0; i < nsamp; ++i) {
                ch_l[i] = audio_interleaved[i * 2];
                ch_r[i] = audio_interleaved[i * 2 + 1];
            }
            void* ptrs[2] = {ch_l.data(), ch_r.data()};
            av_audio_fifo_write(p->afifo, ptrs, nsamp);
        }
        const int frame_sz = p->aenc->frame_size > 0 ? p->aenc->frame_size : 1024;
        while (av_audio_fifo_size(p->afifo) >= frame_sz) {
            AVFrame* af = av_frame_alloc();
            if (!af) break;
            af->nb_samples = frame_sz;
            av_channel_layout_copy(&af->ch_layout, &p->aenc->ch_layout);
            af->format = p->aenc->sample_fmt;
            af->sample_rate = p->aenc->sample_rate;
            if (av_frame_get_buffer(af, 0) >= 0) {
                av_audio_fifo_read(p->afifo, reinterpret_cast<void**>(af->data), frame_sz);
                af->pts = p->next_apts;
                p->next_apts += frame_sz;
                send_encode_frame(p->fmt, p->aenc, p->ast, af, p->work_pkt);
            }
            av_frame_free(&af);
        }
    };

    while (true) {
        EnterCriticalSection(&p->cs);
        while (!p->has_pending && !p->stop) {
            SleepConditionVariableCS(&p->cv, &p->cs, p->has_audio ? 15 : 50);
            if (p->has_audio && !p->has_pending && !p->stop) {
                break;
            }
        }
        const bool stopping = p->stop;
        const bool got_frame = p->has_pending;
        const bool unchanged = p->pending_unchanged;
        const int stride = p->staging_stride;
        if (got_frame) {
            if (!unchanged) {
                p->encode_bgra.swap(p->staging_bgra);
            }
            p->has_pending = false;
            p->encoding_busy = true;
        }
        LeaveCriticalSection(&p->cs);

        drain_audio();

        if (!got_frame) {
            if (stopping) break;
            continue;
        }

        if (!unchanged && stride > 0 &&
            p->encode_bgra.size() >= static_cast<size_t>(stride) * static_cast<size_t>(p->h)) {
            av_frame_make_writable(p->yuv_frame);
            const uint8_t* src_slices[1] = {p->encode_bgra.data()};
            const int src_strides[1] = {stride};
            sws_scale(p->sws, src_slices, src_strides, 0, p->h, p->yuv_frame->data, p->yuv_frame->linesize);
        }
        av_frame_make_writable(p->yuv_frame);
        p->yuv_frame->pts = p->next_vpts++;
        send_encode_frame(p->fmt, p->venc, p->vst, p->yuv_frame, p->work_pkt);

        EnterCriticalSection(&p->sess->cs);
        p->sess->frames_encoded = p->next_vpts;
        p->sess->elapsed_ms = (p->next_vpts * 1000LL) / p->fps;
        LeaveCriticalSection(&p->sess->cs);

        EnterCriticalSection(&p->cs);
        p->encoding_busy = false;
        LeaveCriticalSection(&p->cs);
    }

    drain_audio();
    flush_encoder(p->fmt, p->venc, p->vst, nullptr);
    if (p->aenc && p->ast) flush_encoder(p->fmt, p->aenc, p->ast, nullptr);
    av_write_trailer(p->fmt);

    CoUninitialize();
    return 0;
}

static DWORD WINAPI session_thread_proc(LPVOID param) {
    auto* sess = static_cast<pre_session_s*>(param);
    CoInitializeEx(nullptr, COINIT_MULTITHREADED);
    SetThreadPriority(GetCurrentThread(), THREAD_PRIORITY_BELOW_NORMAL);

    int fps = sess->cfg.fps > 0 ? sess->cfg.fps : 30;
    int req_w = sess->cfg.width;
    int req_h = sess->cfg.height;
    HMONITOR target_mon = nullptr;
    if (sess->cfg.source_mode == PRE_SOURCE_MONITOR) {
        POINT pt = {sess->cfg.left + std::max(1, req_w / 2), sess->cfg.top + std::max(1, req_h / 2)};
        target_mon = MonitorFromPoint(pt, MONITOR_DEFAULTTONEAREST);
        MONITORINFO mi = {};
        mi.cbSize = sizeof(mi);
        if (GetMonitorInfoW(target_mon, &mi)) {
            sess->cfg.left = mi.rcMonitor.left;
            sess->cfg.top = mi.rcMonitor.top;
            if (req_w <= 0) req_w = mi.rcMonitor.right - mi.rcMonitor.left;
            if (req_h <= 0) req_h = mi.rcMonitor.bottom - mi.rcMonitor.top;
        }
    } else if (sess->cfg.source_mode == PRE_SOURCE_WINDOW && sess->cfg.hwnd != 0) {
        RECT wr = {};
        if (GetWindowRect(reinterpret_cast<HWND>(sess->cfg.hwnd), &wr)) {
            if (req_w <= 0) req_w = wr.right - wr.left;
            if (req_h <= 0) req_h = wr.bottom - wr.top;
            sess->cfg.left = wr.left;
            sess->cfg.top = wr.top;
        }
    }
    if (req_w < 16) req_w = 640;
    if (req_h < 16) req_h = 480;

    const bool is_virtual_gpu = probe_primary_adapter_is_virtual();
    auto create_capturer = [&](bool allow_dxgi, bool allow_wgc, int gdi_w, int gdi_h) -> std::unique_ptr<ScreenCapturer> {
        if (!is_virtual_gpu) {
            if (allow_dxgi && sess->cfg.source_mode != PRE_SOURCE_WINDOW) {
                if (auto dxgi = DXGICapturer::create(sess->cfg, gdi_w, gdi_h, target_mon)) {
                    return dxgi;
                }
            }
            if (allow_wgc) {
                if (auto wgc = WGCCapturer::create(sess->cfg, gdi_w, gdi_h, target_mon)) {
                    return wgc;
                }
            }
        }
        auto gdi = std::make_unique<GDICapturer>(
            sess->cfg.left, sess->cfg.top, gdi_w, gdi_h,
            reinterpret_cast<HWND>(sess->cfg.hwnd), sess->cfg.source_mode);
        if (gdi->valid()) return gdi;
        return nullptr;
    };

    std::unique_ptr<ScreenCapturer> capturer = create_capturer(true, true, req_w, req_h);
    if (!capturer) {
        set_error("Failed to initialize DXGI/WGC/GDI screen capturer");
        InterlockedExchange(&sess->active_flag, 0);
        CoUninitialize();
        return 1;
    }

    const int w = even_floor(capturer->width());
    const int h = even_floor(capturer->height());
    EnterCriticalSection(&sess->cs);
    sess->capture_method = capturer->method();
    sess->width = w;
    sess->height = h;
    LeaveCriticalSection(&sess->cs);

    AudioCapturer audio;
    bool has_audio = audio.init(
        sess->cfg.record_system_audio != 0,
        sess->cfg.game_process_audio_only != 0,
        sess->cfg.target_pid,
        sess->cfg.record_mic_audio != 0);

    AVFormatContext* fmt = nullptr;
    if (avformat_alloc_output_context2(&fmt, nullptr, "mp4", sess->output_path.c_str()) < 0 || !fmt) {
        set_error("Failed to allocate MP4 output context");
        audio.stop();
        InterlockedExchange(&sess->active_flag, 0);
        CoUninitialize();
        return 2;
    }

    const bool lossless_raw = (sess->cfg.reserved_flags & PRE_FLAG_LOSSLESS_RAW) != 0;
    bool using_hw = false;
    const AVCodec* vcodec = find_h264_encoder(
        !lossless_raw && !is_virtual_gpu && (sess->cfg.prefer_hardware_enc != 0), &using_hw);
    if (!vcodec) {
        avformat_free_context(fmt);
        audio.stop();
        set_error("No H.264 encoder available");
        InterlockedExchange(&sess->active_flag, 0);
        CoUninitialize();
        return 3;
    }

    auto init_video_enc = [&](const AVCodec* codec, AVCodecContext** out_ctx, AVStream** out_st) -> int {
        AVCodecContext* ctx = avcodec_alloc_context3(codec);
        if (!ctx) return AVERROR(ENOMEM);
        configure_h264_encoder(
            ctx, codec, fmt, w, h, fps,
            static_cast<int64_t>(sess->cfg.video_kbps), 18, true, lossless_raw);
        int err = avcodec_open2(ctx, codec, nullptr);
        if (err < 0) {
            avcodec_free_context(&ctx);
            return err;
        }
        AVStream* st = avformat_new_stream(fmt, nullptr);
        if (!st) {
            avcodec_free_context(&ctx);
            return AVERROR(ENOMEM);
        }
        err = avcodec_parameters_from_context(st->codecpar, ctx);
        st->time_base = ctx->time_base;
        if (err < 0) {
            avcodec_free_context(&ctx);
            return err;
        }
        *out_ctx = ctx;
        *out_st = st;
        return 0;
    };

    AVCodecContext* venc = nullptr;
    AVStream* vst = nullptr;
    if (init_video_enc(vcodec, &venc, &vst) < 0) {
        if (using_hw) {
            using_hw = false;
            vcodec = avcodec_find_encoder_by_name("libx264");
            if (vcodec) init_video_enc(vcodec, &venc, &vst);
        }
        if (!venc || !vst) {
            avformat_free_context(fmt);
            audio.stop();
            set_error("Failed to open H.264 encoder");
            InterlockedExchange(&sess->active_flag, 0);
            CoUninitialize();
            return 4;
        }
    }

    EnterCriticalSection(&sess->cs);
    sess->using_hardware = using_hw;
    LeaveCriticalSection(&sess->cs);

    AVCodecContext* aenc = nullptr;
    AVStream* ast = nullptr;
    AVAudioFifo* afifo = nullptr;
    if (has_audio) {
        const AVCodec* acodec = avcodec_find_encoder(AV_CODEC_ID_AAC);
        if (acodec) {
            aenc = avcodec_alloc_context3(acodec);
            if (aenc) {
                AVChannelLayout layout = AV_CHANNEL_LAYOUT_STEREO;
                av_channel_layout_copy(&aenc->ch_layout, &layout);
                aenc->sample_rate = 48000;
                aenc->sample_fmt = AV_SAMPLE_FMT_FLTP;
                aenc->bit_rate = static_cast<int64_t>(sess->cfg.audio_kbps > 0 ? sess->cfg.audio_kbps : 128) * 1000LL;
                aenc->time_base = AVRational{1, 48000};
                if (fmt->oformat->flags & AVFMT_GLOBALHEADER) {
                    aenc->flags |= AV_CODEC_FLAG_GLOBAL_HEADER;
                }
                if (avcodec_open2(aenc, acodec, nullptr) == 0) {
                    ast = avformat_new_stream(fmt, nullptr);
                    if (ast && avcodec_parameters_from_context(ast->codecpar, aenc) >= 0) {
                        ast->time_base = aenc->time_base;
                        afifo = av_audio_fifo_alloc(AV_SAMPLE_FMT_FLTP, 2, 48000);
                    } else {
                        avcodec_free_context(&aenc);
                        ast = nullptr;
                    }
                } else {
                    avcodec_free_context(&aenc);
                    ast = nullptr;
                }
            }
        }
    }

    if (!(fmt->oformat->flags & AVFMT_NOFILE)) {
        if (avio_open(&fmt->pb, sess->output_path.c_str(), AVIO_FLAG_WRITE) < 0) {
            if (afifo) av_audio_fifo_free(afifo);
            avcodec_free_context(&aenc);
            avcodec_free_context(&venc);
            avformat_free_context(fmt);
            audio.stop();
            set_error("Failed to open output MP4 for writing");
            InterlockedExchange(&sess->active_flag, 0);
            CoUninitialize();
            return 5;
        }
    }

    AVDictionary* mux_opts = nullptr;
    av_dict_set(&mux_opts, "movflags", "+faststart", 0);
    if (avformat_write_header(fmt, &mux_opts) < 0) {
        av_dict_free(&mux_opts);
        avio_closep(&fmt->pb);
        if (afifo) av_audio_fifo_free(afifo);
        avcodec_free_context(&aenc);
        avcodec_free_context(&venc);
        avformat_free_context(fmt);
        audio.stop();
        set_error("Failed to write MP4 header");
        InterlockedExchange(&sess->active_flag, 0);
        CoUninitialize();
        return 6;
    }
    av_dict_free(&mux_opts);

    SwsContext* sws = sws_getContext(
        w, h, AV_PIX_FMT_BGRA,
        w, h, venc->pix_fmt,
        SWS_FAST_BILINEAR,
        nullptr, nullptr, nullptr);
    AVFrame* yuv_frame = av_frame_alloc();
    yuv_frame->format = venc->pix_fmt;
    yuv_frame->width = w;
    yuv_frame->height = h;
    av_frame_get_buffer(yuv_frame, 32);
    if (yuv_frame->data[0]) {
        for (int y = 0; y < h; ++y) {
            std::memset(yuv_frame->data[0] + y * yuv_frame->linesize[0], 16, static_cast<size_t>(w));
        }
    }
    const int chroma_h = (venc->pix_fmt == AV_PIX_FMT_YUV444P) ? h : (h + 1) / 2;
    const int chroma_w = (venc->pix_fmt == AV_PIX_FMT_YUV444P) ? w : (venc->pix_fmt == AV_PIX_FMT_NV12 ? w : (w + 1) / 2);
    if (yuv_frame->data[1]) {
        for (int y = 0; y < chroma_h; ++y) {
            std::memset(yuv_frame->data[1] + y * yuv_frame->linesize[1], 128, static_cast<size_t>(chroma_w));
        }
    }
    if (yuv_frame->data[2]) {
        for (int y = 0; y < chroma_h; ++y) {
            std::memset(yuv_frame->data[2] + y * yuv_frame->linesize[2], 128, static_cast<size_t>(chroma_w));
        }
    }

    AVPacket* work_pkt = av_packet_alloc();

    EncodePipeline pipe;
    InitializeCriticalSection(&pipe.cs);
    InitializeConditionVariable(&pipe.cv);
    pipe.w = w;
    pipe.h = h;
    pipe.fps = fps;
    pipe.sess = sess;
    pipe.audio = &audio;
    pipe.has_audio = has_audio;
    pipe.fmt = fmt;
    pipe.venc = venc;
    pipe.vst = vst;
    pipe.aenc = aenc;
    pipe.ast = ast;
    pipe.afifo = afifo;
    pipe.sws = sws;
    pipe.yuv_frame = yuv_frame;
    pipe.work_pkt = work_pkt;

    struct GrabCaptureTarget {
        std::vector<uint8_t>* dst;
        int w;
        int h;
        int stride;
        bool got;
    };
    auto on_capture_pixels = [](const uint8_t* bgra, int stride, void* user) {
        auto* t = static_cast<GrabCaptureTarget*>(user);
        if (!t || !t->dst || !bgra || stride <= 0) return;
        const size_t tight_stride = static_cast<size_t>(t->w) * 4;
        t->dst->resize(tight_stride * static_cast<size_t>(t->h));
        if (static_cast<size_t>(stride) == tight_stride) {
            std::memcpy(t->dst->data(), bgra, tight_stride * static_cast<size_t>(t->h));
        } else {
            const size_t copy_bytes = std::min(tight_stride, static_cast<size_t>(stride));
            for (int y = 0; y < t->h; ++y) {
                std::memcpy(
                    t->dst->data() + static_cast<size_t>(y) * tight_stride,
                    bgra + static_cast<size_t>(y) * static_cast<size_t>(stride),
                    copy_bytes);
            }
        }
        t->stride = static_cast<int>(tight_stride);
        t->got = true;
    };

    // Wait briefly (up to ~200ms) for initial DXGI/WGC frame arrival so frame 0 starts cleanly on real pixels.
    bool got_initial_frame = false;
    for (int wait_i = 0; wait_i < 20 && InterlockedCompareExchange(&sess->stop_flag, 0, 0) == 0; ++wait_i) {
        GrabCaptureTarget init_target = {&pipe.staging_bgra, w, h, 0, false};
        if (capturer->grab_bgra_direct(sess->cfg.include_cursor != 0, on_capture_pixels, &init_target) == GrabResult::NewFrame &&
            init_target.got) {
            pipe.staging_stride = init_target.stride;
            pipe.pending_unchanged = false;
            pipe.has_pending = true;
            got_initial_frame = true;
            break;
        }
        Sleep(10);
    }

    HANDLE encode_thread = CreateThread(nullptr, 0, encode_thread_proc, &pipe, 0, nullptr);
    if (!encode_thread) {
        DeleteCriticalSection(&pipe.cs);
        av_packet_free(&work_pkt);
        av_frame_free(&yuv_frame);
        sws_freeContext(sws);
        if (afifo) av_audio_fifo_free(afifo);
        avcodec_free_context(&aenc);
        avcodec_free_context(&venc);
        if (!(fmt->oformat->flags & AVFMT_NOFILE)) avio_closep(&fmt->pb);
        avformat_free_context(fmt);
        audio.stop();
        set_error("Failed to create encoder thread");
        InterlockedExchange(&sess->active_flag, 0);
        CoUninitialize();
        return 7;
    }

    HANDLE wait_timer = nullptr;
    if (HMODULE k32 = GetModuleHandleA("kernel32.dll")) {
        auto pCreateTimerEx = reinterpret_cast<PFN_CreateWaitableTimerExW>(
            reinterpret_cast<void*>(GetProcAddress(k32, "CreateWaitableTimerExW")));
        if (pCreateTimerEx) {
            wait_timer = pCreateTimerEx(nullptr, nullptr, CREATE_WAITABLE_TIMER_HIGH_RESOLUTION, TIMER_ALL_ACCESS);
        }
    }

    LARGE_INTEGER freq = {}, prev_qpc = {};
    QueryPerformanceFrequency(&freq);
    QueryPerformanceCounter(&prev_qpc);

    const double frame_interval_ms = 1000.0 / static_cast<double>(fps);
    double accum_ms = got_initial_frame ? 0.0 : frame_interval_ms;

    while (InterlockedCompareExchange(&sess->stop_flag, 0, 0) == 0) {
        LARGE_INTEGER now_qpc = {};
        QueryPerformanceCounter(&now_qpc);
        double dt_ms = (static_cast<double>(now_qpc.QuadPart - prev_qpc.QuadPart) * 1000.0) / static_cast<double>(freq.QuadPart);
        prev_qpc = now_qpc;

        if (InterlockedCompareExchange(&sess->paused_flag, 0, 0) != 0) {
            Sleep(25);
            continue;
        }

        accum_ms += dt_ms;
        if (accum_ms < frame_interval_ms) {
            double wait_ms = std::min(frame_interval_ms - accum_ms, 20.0);
            if (wait_ms >= 0.5) {
                if (wait_timer) {
                    LARGE_INTEGER due = {};
                    due.QuadPart = -static_cast<LONGLONG>(wait_ms * 10000.0);
                    if (SetWaitableTimer(wait_timer, &due, 0, nullptr, nullptr, FALSE)) {
                        WaitForSingleObject(wait_timer, 50);
                    } else {
                        Sleep(1);
                    }
                } else {
                    Sleep(1);
                }
                continue;
            }
            // Remain <0.5ms to next frame: capture immediately instead of busy-spinning.
        }

        EnterCriticalSection(&pipe.cs);
        bool encoder_busy = pipe.has_pending || pipe.encoding_busy;
        LeaveCriticalSection(&pipe.cs);

        if (encoder_busy) {
            EnterCriticalSection(&sess->cs);
            sess->dropped_frames += 1;
            LeaveCriticalSection(&sess->cs);
            accum_ms = std::max(0.0, std::min(accum_ms - frame_interval_ms, frame_interval_ms));
            Sleep(1);
            continue;
        }

        GrabCaptureTarget capture_target = {&pipe.staging_bgra, w, h, 0, false};
        GrabResult gr = capturer->grab_bgra_direct(
            sess->cfg.include_cursor != 0, on_capture_pixels, &capture_target);

        if (capturer->needs_fallback()) {
            capturer.reset();
            capturer = create_capturer(false, true, w, h);
            if (!capturer) break;
            EnterCriticalSection(&sess->cs);
            sess->capture_method = capturer->method();
            LeaveCriticalSection(&sess->cs);
            capture_target = {&pipe.staging_bgra, w, h, 0, false};
            gr = capturer->grab_bgra_direct(
                sess->cfg.include_cursor != 0, on_capture_pixels, &capture_target);
        }

        if (gr == GrabResult::NewFrame && capture_target.got) {
            EnterCriticalSection(&pipe.cs);
            pipe.staging_stride = capture_target.stride;
            pipe.pending_unchanged = false;
            pipe.has_pending = true;
            LeaveCriticalSection(&pipe.cs);
            WakeConditionVariable(&pipe.cv);
        } else if (gr == GrabResult::Unchanged) {
            EnterCriticalSection(&pipe.cs);
            pipe.pending_unchanged = true;
            pipe.has_pending = true;
            LeaveCriticalSection(&pipe.cs);
            WakeConditionVariable(&pipe.cv);
        }

        accum_ms -= frame_interval_ms;
        if (accum_ms > frame_interval_ms * 3.0) {
            int64_t skip = static_cast<int64_t>(accum_ms / frame_interval_ms);
            EnterCriticalSection(&sess->cs);
            sess->dropped_frames += skip;
            LeaveCriticalSection(&sess->cs);
            accum_ms = std::fmod(accum_ms, frame_interval_ms);
        }
        if (accum_ms < 0.0) {
            accum_ms = 0.0;
        }
    }

    if (wait_timer) CloseHandle(wait_timer);

    EnterCriticalSection(&pipe.cs);
    pipe.stop = true;
    LeaveCriticalSection(&pipe.cs);
    WakeConditionVariable(&pipe.cv);
    WaitForSingleObject(encode_thread, 15000);
    CloseHandle(encode_thread);
    DeleteCriticalSection(&pipe.cs);

    av_packet_free(&work_pkt);
    av_frame_free(&yuv_frame);
    sws_freeContext(sws);
    if (afifo) av_audio_fifo_free(afifo);
    avcodec_free_context(&aenc);
    avcodec_free_context(&venc);
    if (!(fmt->oformat->flags & AVFMT_NOFILE)) avio_closep(&fmt->pb);
    avformat_free_context(fmt);
    audio.stop();

    InterlockedExchange(&sess->active_flag, 0);
    CoUninitialize();
    return 0;
}

// ---- Exported C API ----
extern "C" {

PRE_API uint32_t pre_api_version(void) {
    return PRE_API_VERSION;
}

PRE_API uint32_t pre_capabilities(void) {
    uint32_t caps = PRE_CAP_DXGI | PRE_CAP_GDI | PRE_CAP_WASAPI | PRE_CAP_GIF_PALETTE;
    if (can_init_wgc_runtime()) caps |= PRE_CAP_WGC;
    if (can_process_loopback()) caps |= PRE_CAP_PROCESS_LOOPBACK;
    if (avcodec_find_encoder_by_name("libx264") != nullptr) caps |= PRE_CAP_LIBX264;
    if (avcodec_find_encoder_by_name("h264_mf") != nullptr) caps |= PRE_CAP_HW_MF;
    return caps;
}

PRE_API const char* pre_last_error(void) {
    InitOnceExecuteOnce(&g_err_once, init_err_cs, nullptr, nullptr);
    return g_last_error;
}

PRE_API int32_t pre_session_create(const pre_record_config_t* cfg, void** out_handle) {
    if (!cfg || !out_handle || cfg->size < sizeof(pre_record_config_t) || !cfg->output_path_utf8) {
        set_error("Invalid pre_record_config_t");
        return -1;
    }
    auto* sess = new pre_session_s();
    sess->cfg = *cfg;
    sess->output_path = cfg->output_path_utf8;
    sess->wide_output_path = utf8_to_wide(cfg->output_path_utf8);
    sess->created_ok = true;
    *out_handle = sess;
    return 0;
}

PRE_API int32_t pre_session_start(void* handle) {
    if (!handle) return -1;
    auto* sess = static_cast<pre_session_s*>(handle);
    if (sess->thread) return 0;
    InterlockedExchange(&sess->stop_flag, 0);
    InterlockedExchange(&sess->active_flag, 1);
    sess->thread = CreateThread(nullptr, 0, session_thread_proc, sess, 0, nullptr);
    if (!sess->thread) {
        InterlockedExchange(&sess->active_flag, 0);
        set_error("CreateThread failed for recorder session");
        return -2;
    }
    return 0;
}

PRE_API int32_t pre_session_pause(void* handle, int32_t paused) {
    if (!handle) return -1;
    auto* sess = static_cast<pre_session_s*>(handle);
    InterlockedExchange(&sess->paused_flag, paused ? 1 : 0);
    return 0;
}

PRE_API int32_t pre_session_stop(void* handle) {
    if (!handle) return -1;
    auto* sess = static_cast<pre_session_s*>(handle);
    InterlockedExchange(&sess->stop_flag, 1);
    if (sess->thread) {
        WaitForSingleObject(sess->thread, 15000);
        CloseHandle(sess->thread);
        sess->thread = nullptr;
    }
    return 0;
}

PRE_API int32_t pre_session_stats(void* handle, pre_stats_t* out_stats) {
    if (!handle || !out_stats || out_stats->size < sizeof(pre_stats_t)) return -1;
    auto* sess = static_cast<pre_session_s*>(handle);
    EnterCriticalSection(&sess->cs);
    out_stats->capture_method = sess->capture_method;
    out_stats->elapsed_ms = sess->elapsed_ms;
    out_stats->frames_encoded = sess->frames_encoded;
    out_stats->dropped_frames = sess->dropped_frames;
    out_stats->using_hardware = sess->using_hardware ? 1 : 0;
    LeaveCriticalSection(&sess->cs);
    out_stats->paused = InterlockedCompareExchange(&sess->paused_flag, 0, 0);
    out_stats->active = InterlockedCompareExchange(&sess->active_flag, 0, 0);

    WIN32_FILE_ATTRIBUTE_DATA fad = {};
    if (GetFileAttributesExW(sess->wide_output_path.c_str(), GetFileExInfoStandard, &fad)) {
        LARGE_INTEGER sz;
        sz.LowPart = fad.nFileSizeLow;
        sz.HighPart = static_cast<LONG>(fad.nFileSizeHigh);
        out_stats->bytes_written = sz.QuadPart;
    } else {
        out_stats->bytes_written = 0;
    }
    return 0;
}

PRE_API void pre_session_destroy(void* handle) {
    if (!handle) return;
    auto* sess = static_cast<pre_session_s*>(handle);
    pre_session_stop(handle);
    delete sess;
}

PRE_API int32_t pre_probe_media(const char* path_utf8, pre_media_info_t* out_info) {
    if (!path_utf8 || !out_info || out_info->size < sizeof(pre_media_info_t)) {
        set_error("Invalid pre_probe_media args");
        return -1;
    }
    std::wstring wp = utf8_to_wide(path_utf8);
    WIN32_FILE_ATTRIBUTE_DATA fad = {};
    if (!GetFileAttributesExW(wp.c_str(), GetFileExInfoStandard, &fad)) {
        set_error("File not found");
        return -2;
    }
    LARGE_INTEGER fsz;
    fsz.LowPart = fad.nFileSizeLow;
    fsz.HighPart = static_cast<LONG>(fad.nFileSizeHigh);

    AVFormatContext* fmt = nullptr;
    int err = avformat_open_input(&fmt, path_utf8, nullptr, nullptr);
    if (err < 0 || !fmt) {
        set_ff_error("avformat_open_input", err);
        return -3;
    }
    if ((err = avformat_find_stream_info(fmt, nullptr)) < 0) {
        set_ff_error("avformat_find_stream_info", err);
        avformat_close_input(&fmt);
        return -4;
    }

    out_info->size_bytes = fsz.QuadPart;
    out_info->duration_sec = (fmt->duration != AV_NOPTS_VALUE) ? static_cast<double>(fmt->duration) / AV_TIME_BASE : 0.0;
    out_info->fast_start = probe_mp4_faststart(wp.c_str()) ? 1 : 0;

    for (unsigned i = 0; i < fmt->nb_streams; ++i) {
        AVStream* st = fmt->streams[i];
        if (st->codecpar->codec_type == AVMEDIA_TYPE_VIDEO && out_info->width == 0) {
            out_info->width = st->codecpar->width;
            out_info->height = st->codecpar->height;
            AVRational fr = av_guess_frame_rate(fmt, st, nullptr);
            if (fr.num > 0 && fr.den > 0) out_info->fps = av_q2d(fr);
            const char* cname = avcodec_get_name(st->codecpar->codec_id);
            std::snprintf(out_info->video_codec, sizeof(out_info->video_codec), "%s", cname ? cname : "");
            const char* pfname = av_get_pix_fmt_name(static_cast<AVPixelFormat>(st->codecpar->format));
            std::snprintf(out_info->pix_fmt, sizeof(out_info->pix_fmt), "%s", pfname ? pfname : "");
        } else if (st->codecpar->codec_type == AVMEDIA_TYPE_AUDIO && out_info->has_audio == 0) {
            out_info->has_audio = 1;
            const char* aname = avcodec_get_name(st->codecpar->codec_id);
            std::snprintf(out_info->audio_codec, sizeof(out_info->audio_codec), "%s", aname ? aname : "");
        }
    }
    avformat_close_input(&fmt);
    return 0;
}

PRE_API int32_t pre_transcode_mp4(const char* in_path_utf8, const char* out_path_utf8, const pre_mp4_opts_t* opts) {
    if (!in_path_utf8 || !out_path_utf8 || !opts || opts->size < sizeof(pre_mp4_opts_t)) {
        set_error("Invalid pre_transcode_mp4 arguments");
        return -1;
    }

    AVFormatContext* ifmt = nullptr;
    int err = avformat_open_input(&ifmt, in_path_utf8, nullptr, nullptr);
    if (err < 0 || !ifmt) {
        set_ff_error("open input", err);
        return -2;
    }
    if ((err = avformat_find_stream_info(ifmt, nullptr)) < 0) {
        set_ff_error("find streams", err);
        avformat_close_input(&ifmt);
        return -3;
    }

    int vidx = av_find_best_stream(ifmt, AVMEDIA_TYPE_VIDEO, -1, -1, nullptr, 0);
    if (vidx < 0) {
        avformat_close_input(&ifmt);
        set_error("No video stream in input");
        return -4;
    }
    int aidx = av_find_best_stream(ifmt, AVMEDIA_TYPE_AUDIO, -1, -1, nullptr, 0);

    const AVCodec* vdec_codec = avcodec_find_decoder(ifmt->streams[vidx]->codecpar->codec_id);
    if (!vdec_codec) {
        avformat_close_input(&ifmt);
        set_error("Unsupported video decoder");
        return -5;
    }
    AVCodecContext* vdec = avcodec_alloc_context3(vdec_codec);
    avcodec_parameters_to_context(vdec, ifmt->streams[vidx]->codecpar);
    if ((err = avcodec_open2(vdec, vdec_codec, nullptr)) < 0) {
        set_ff_error("open vdec", err);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -6;
    }

    AVCodecContext* adec = nullptr;
    if (aidx >= 0 && opts->audio_kbps > 0) {
        const AVCodec* adec_codec = avcodec_find_decoder(ifmt->streams[aidx]->codecpar->codec_id);
        if (adec_codec) {
            adec = avcodec_alloc_context3(adec_codec);
            avcodec_parameters_to_context(adec, ifmt->streams[aidx]->codecpar);
            if (avcodec_open2(adec, adec_codec, nullptr) < 0) {
                avcodec_free_context(&adec);
                aidx = -1;
            }
        } else {
            aidx = -1;
        }
    }

    AVFormatContext* ofmt = nullptr;
    if ((err = avformat_alloc_output_context2(&ofmt, nullptr, "mp4", out_path_utf8)) < 0 || !ofmt) {
        set_ff_error("alloc mp4 output", err);
        avcodec_free_context(&adec);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -7;
    }

    bool dummy_hw = false;
    const AVCodec* venc_codec = find_h264_encoder(opts->prefer_hardware_enc != 0, &dummy_hw);
    if (!venc_codec) venc_codec = avcodec_find_encoder_by_name("libx264");
    if (!venc_codec) {
        avformat_free_context(ofmt);
        avcodec_free_context(&adec);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        set_error("Missing H.264 encoder");
        return -8;
    }

    int out_w = even_floor(opts->width > 0 ? opts->width : vdec->width);
    int out_h = even_floor(opts->height > 0 ? opts->height : vdec->height);
    int out_fps = opts->fps > 0 ? opts->fps : 30;
    const int target_crf = opts->crf > 0 ? opts->crf : 18;

    auto open_transcode_enc = [&](const AVCodec* codec, AVCodecContext** out_ctx) -> int {
        AVCodecContext* ctx = avcodec_alloc_context3(codec);
        if (!ctx) return AVERROR(ENOMEM);
        configure_h264_encoder(
            ctx, codec, ofmt, out_w, out_h, out_fps,
            static_cast<int64_t>(opts->video_kbps), target_crf, false);
        int open_err = avcodec_open2(ctx, codec, nullptr);
        if (open_err < 0) {
            avcodec_free_context(&ctx);
            return open_err;
        }
        *out_ctx = ctx;
        return 0;
    };

    AVCodecContext* venc = nullptr;
    if ((err = open_transcode_enc(venc_codec, &venc)) < 0) {
        if (dummy_hw) {
            venc_codec = avcodec_find_encoder_by_name("libx264");
            if (venc_codec) err = open_transcode_enc(venc_codec, &venc);
        }
        if (err < 0 || !venc) {
            set_ff_error("open h264", err);
            avformat_free_context(ofmt);
            avcodec_free_context(&adec);
            avcodec_free_context(&vdec);
            avformat_close_input(&ifmt);
            return -9;
        }
    }
    AVStream* ovst = avformat_new_stream(ofmt, nullptr);
    if (!ovst) {
        avcodec_free_context(&venc);
        avformat_free_context(ofmt);
        avcodec_free_context(&adec);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -9;
    }
    avcodec_parameters_from_context(ovst->codecpar, venc);
    ovst->time_base = venc->time_base;

    AVStream* oast = nullptr;
    AVCodecContext* aenc = nullptr;
    SwrContext* swr = nullptr;
    AVAudioFifo* afifo = nullptr;
    if (adec) {
        const AVCodec* acodec = avcodec_find_encoder(AV_CODEC_ID_AAC);
        if (acodec) {
            aenc = avcodec_alloc_context3(acodec);
            AVChannelLayout stereo = AV_CHANNEL_LAYOUT_STEREO;
            av_channel_layout_copy(&aenc->ch_layout, &stereo);
            aenc->sample_rate = 48000;
            aenc->sample_fmt = AV_SAMPLE_FMT_FLTP;
            aenc->bit_rate = static_cast<int64_t>(opts->audio_kbps > 0 ? opts->audio_kbps : 96) * 1000LL;
            aenc->time_base = AVRational{1, 48000};
            if (ofmt->oformat->flags & AVFMT_GLOBALHEADER) aenc->flags |= AV_CODEC_FLAG_GLOBAL_HEADER;
            if (avcodec_open2(aenc, acodec, nullptr) >= 0) {
                oast = avformat_new_stream(ofmt, nullptr);
                if (oast && avcodec_parameters_from_context(oast->codecpar, aenc) >= 0) {
                    oast->time_base = aenc->time_base;
                    swr_alloc_set_opts2(&swr, &aenc->ch_layout, aenc->sample_fmt, aenc->sample_rate,
                                        &adec->ch_layout, adec->sample_fmt, adec->sample_rate, 0, nullptr);
                    if (swr && swr_init(swr) >= 0) {
                        afifo = av_audio_fifo_alloc(aenc->sample_fmt, 2, 48000);
                    }
                } else {
                    avcodec_free_context(&aenc);
                    oast = nullptr;
                }
            } else {
                avcodec_free_context(&aenc);
                oast = nullptr;
            }
        }
    }

    if (!(ofmt->oformat->flags & AVFMT_NOFILE)) {
        if ((err = avio_open(&ofmt->pb, out_path_utf8, AVIO_FLAG_WRITE)) < 0) {
            set_ff_error("avio_open", err);
            if (afifo) av_audio_fifo_free(afifo);
            if (swr) swr_free(&swr);
            avcodec_free_context(&aenc);
            avcodec_free_context(&venc);
            avformat_free_context(ofmt);
            avcodec_free_context(&adec);
            avcodec_free_context(&vdec);
            avformat_close_input(&ifmt);
            return -10;
        }
    }

    AVDictionary* opts_dict = nullptr;
    av_dict_set(&opts_dict, "movflags", "+faststart", 0);
    err = avformat_write_header(ofmt, &opts_dict);
    av_dict_free(&opts_dict);
    if (err < 0) {
        set_ff_error("write_header", err);
        avio_closep(&ofmt->pb);
        if (afifo) av_audio_fifo_free(afifo);
        if (swr) swr_free(&swr);
        avcodec_free_context(&aenc);
        avcodec_free_context(&venc);
        avformat_free_context(ofmt);
        avcodec_free_context(&adec);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -11;
    }

    SwsContext* sws = sws_getContext(
        vdec->width, vdec->height, vdec->pix_fmt,
        out_w, out_h, venc->pix_fmt,
        SWS_LANCZOS | SWS_ACCURATE_RND | SWS_FULL_CHR_H_INT,
        nullptr, nullptr, nullptr);
    AVPacket* ipkt = av_packet_alloc();
    AVFrame* dfrm = av_frame_alloc();
    AVFrame* ofrm = av_frame_alloc();
    ofrm->format = venc->pix_fmt;
    ofrm->width = out_w;
    ofrm->height = out_h;
    av_frame_get_buffer(ofrm, 32);

    int64_t vpts = 0;
    int64_t apts = 0;
    const AVRational in_tb = ifmt->streams[vidx]->time_base;

    auto process_video_frame = [&](AVFrame* src) {
        int64_t target_pts = (src->pts != AV_NOPTS_VALUE)
                                 ? av_rescale_q(src->pts, in_tb, venc->time_base)
                                 : vpts;
        if (target_pts < vpts) return; // CFR drop duplicate
        av_frame_make_writable(ofrm);
        sws_scale(sws, src->data, src->linesize, 0, vdec->height, ofrm->data, ofrm->linesize);
        do {
            av_frame_make_writable(ofrm);
            ofrm->pts = vpts++;
            send_encode_frame(ofmt, venc, ovst, ofrm);
        } while (vpts <= target_pts);
    };

    auto process_audio_frame = [&](AVFrame* src) {
        if (!aenc || !swr || !afifo) return;
        int out_n = swr_get_out_samples(swr, src->nb_samples);
        uint8_t** converted = nullptr;
        av_samples_alloc_array_and_samples(&converted, nullptr, 2, out_n, aenc->sample_fmt, 0);
        int got = swr_convert(swr, converted, out_n, const_cast<const uint8_t**>(src->data), src->nb_samples);
        if (got > 0) {
            av_audio_fifo_write(afifo, reinterpret_cast<void**>(converted), got);
        }
        if (converted) {
            av_freep(&converted[0]);
            av_freep(&converted);
        }
        int fs = aenc->frame_size > 0 ? aenc->frame_size : 1024;
        while (av_audio_fifo_size(afifo) >= fs) {
            AVFrame* af = av_frame_alloc();
            af->nb_samples = fs;
            av_channel_layout_copy(&af->ch_layout, &aenc->ch_layout);
            af->format = aenc->sample_fmt;
            af->sample_rate = aenc->sample_rate;
            av_frame_get_buffer(af, 0);
            av_audio_fifo_read(afifo, reinterpret_cast<void**>(af->data), fs);
            af->pts = apts;
            apts += fs;
            send_encode_frame(ofmt, aenc, oast, af);
            av_frame_free(&af);
        }
    };

    while (av_read_frame(ifmt, ipkt) >= 0) {
        if (ipkt->stream_index == vidx) {
            if (avcodec_send_packet(vdec, ipkt) >= 0) {
                while (avcodec_receive_frame(vdec, dfrm) >= 0) {
                    process_video_frame(dfrm);
                }
            }
        } else if (ipkt->stream_index == aidx && adec) {
            if (avcodec_send_packet(adec, ipkt) >= 0) {
                while (avcodec_receive_frame(adec, dfrm) >= 0) {
                    process_audio_frame(dfrm);
                }
            }
        }
        av_packet_unref(ipkt);
    }

    avcodec_send_packet(vdec, nullptr);
    while (avcodec_receive_frame(vdec, dfrm) >= 0) process_video_frame(dfrm);
    if (adec) {
        avcodec_send_packet(adec, nullptr);
        while (avcodec_receive_frame(adec, dfrm) >= 0) process_audio_frame(dfrm);
    }

    flush_encoder(ofmt, venc, ovst, nullptr);
    if (aenc && oast) flush_encoder(ofmt, aenc, oast, nullptr);
    av_write_trailer(ofmt);

    av_frame_free(&ofrm);
    av_frame_free(&dfrm);
    av_packet_free(&ipkt);
    sws_freeContext(sws);
    if (afifo) av_audio_fifo_free(afifo);
    if (swr) swr_free(&swr);
    avcodec_free_context(&aenc);
    avcodec_free_context(&venc);
    if (!(ofmt->oformat->flags & AVFMT_NOFILE)) avio_closep(&ofmt->pb);
    avformat_free_context(ofmt);
    avcodec_free_context(&adec);
    avcodec_free_context(&vdec);
    avformat_close_input(&ifmt);
    return 0;
}

PRE_API int32_t pre_transcode_gif(const char* in_path_utf8, const char* out_path_utf8, const pre_gif_opts_t* opts) {
    if (!in_path_utf8 || !out_path_utf8 || !opts || opts->size < sizeof(pre_gif_opts_t)) {
        set_error("Invalid pre_transcode_gif arguments");
        return -1;
    }

    AVFormatContext* ifmt = nullptr;
    int err = avformat_open_input(&ifmt, in_path_utf8, nullptr, nullptr);
    if (err < 0 || !ifmt) {
        set_ff_error("open gif input", err);
        return -2;
    }
    if ((err = avformat_find_stream_info(ifmt, nullptr)) < 0) {
        set_ff_error("find streams", err);
        avformat_close_input(&ifmt);
        return -3;
    }
    int vidx = av_find_best_stream(ifmt, AVMEDIA_TYPE_VIDEO, -1, -1, nullptr, 0);
    if (vidx < 0) {
        avformat_close_input(&ifmt);
        set_error("No video stream for GIF");
        return -4;
    }

    const AVCodec* vdec_codec = avcodec_find_decoder(ifmt->streams[vidx]->codecpar->codec_id);
    AVCodecContext* vdec = avcodec_alloc_context3(vdec_codec);
    avcodec_parameters_to_context(vdec, ifmt->streams[vidx]->codecpar);
    if ((err = avcodec_open2(vdec, vdec_codec, nullptr)) < 0) {
        set_ff_error("open decoder for GIF", err);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -5;
    }

    int max_side = opts->max_side > 0 ? opts->max_side : 360;
    int fps = opts->fps > 0 ? opts->fps : 12;
    int max_colors = opts->max_colors >= 16 ? opts->max_colors : 128;

    double sw = static_cast<double>(vdec->width);
    double sh = static_cast<double>(vdec->height);
    if (sw > max_side || sh > max_side) {
        double scale = static_cast<double>(max_side) / std::max(sw, sh);
        sw *= scale;
        sh *= scale;
    }
    int out_w = even_floor(static_cast<int>(std::floor(sw + 0.5)));
    int out_h = even_floor(static_cast<int>(std::floor(sh + 0.5)));

    AVFilterGraph* graph = avfilter_graph_alloc();
    AVFilterContext* src_ctx = nullptr;
    AVFilterContext* sink_ctx = nullptr;
    const AVRational tb = ifmt->streams[vidx]->time_base;

    char args[256];
    std::snprintf(args, sizeof(args),
                  "video_size=%dx%d:pix_fmt=%d:time_base=%d/%d:pixel_aspect=1/1",
                  vdec->width, vdec->height, vdec->pix_fmt, tb.num > 0 ? tb.num : 1, tb.den > 0 ? tb.den : 30);
    if ((err = avfilter_graph_create_filter(&src_ctx, avfilter_get_by_name("buffer"), "in", args, nullptr, graph)) < 0 ||
        (err = avfilter_graph_create_filter(&sink_ctx, avfilter_get_by_name("buffersink"), "out", nullptr, nullptr, graph)) < 0) {
        set_ff_error("create GIF filter endpoints", err);
        avfilter_graph_free(&graph);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -6;
    }

    enum AVPixelFormat pix_fmts[] = {AV_PIX_FMT_PAL8, AV_PIX_FMT_NONE};
    av_opt_set_int_list(sink_ctx, "pix_fmts", pix_fmts, AV_PIX_FMT_NONE, AV_OPT_SEARCH_CHILDREN);

    char spec[512];
    std::snprintf(spec, sizeof(spec),
                  "fps=%d,scale=%d:%d:flags=lanczos+accurate_rnd+full_chroma_int,split[s0][s1];[s0]palettegen=max_colors=%d:stats_mode=full[p];[s1][p]paletteuse=dither=sierra2_4a:diff_mode=rectangle",
                  fps, out_w, out_h, max_colors);

    AVFilterInOut* outputs = avfilter_inout_alloc();
    AVFilterInOut* inputs = avfilter_inout_alloc();
    outputs->name = av_strdup("in");
    outputs->filter_ctx = src_ctx;
    outputs->pad_idx = 0;
    outputs->next = nullptr;
    inputs->name = av_strdup("out");
    inputs->filter_ctx = sink_ctx;
    inputs->pad_idx = 0;
    inputs->next = nullptr;

    err = avfilter_graph_parse_ptr(graph, spec, &inputs, &outputs, nullptr);
    avfilter_inout_free(&inputs);
    avfilter_inout_free(&outputs);
    if (err >= 0) err = avfilter_graph_config(graph, nullptr);
    if (err < 0) {
        set_ff_error("configure GIF palette filtergraph", err);
        avfilter_graph_free(&graph);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -7;
    }

    AVFormatContext* ofmt = nullptr;
    if ((err = avformat_alloc_output_context2(&ofmt, nullptr, "gif", out_path_utf8)) < 0 || !ofmt) {
        set_ff_error("alloc GIF output", err);
        avfilter_graph_free(&graph);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -8;
    }
    const AVCodec* genc_codec = avcodec_find_encoder(AV_CODEC_ID_GIF);
    AVStream* ost = genc_codec ? avformat_new_stream(ofmt, nullptr) : nullptr;
    AVCodecContext* genc = genc_codec ? avcodec_alloc_context3(genc_codec) : nullptr;
    if (!genc_codec || !ost || !genc) {
        set_error("Missing GIF encoder or output stream");
        avcodec_free_context(&genc);
        avformat_free_context(ofmt);
        avfilter_graph_free(&graph);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -9;
    }
    genc->width = out_w;
    genc->height = out_h;
    genc->pix_fmt = AV_PIX_FMT_PAL8;
    genc->time_base = AVRational{1, 100};
    if ((err = avcodec_open2(genc, genc_codec, nullptr)) < 0 ||
        (err = avcodec_parameters_from_context(ost->codecpar, genc)) < 0) {
        set_ff_error("open GIF encoder", err);
        avcodec_free_context(&genc);
        avformat_free_context(ofmt);
        avfilter_graph_free(&graph);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -10;
    }
    ost->time_base = genc->time_base;

    if (!(ofmt->oformat->flags & AVFMT_NOFILE)) {
        if ((err = avio_open(&ofmt->pb, out_path_utf8, AVIO_FLAG_WRITE)) < 0) {
            set_ff_error("open GIF file", err);
            avcodec_free_context(&genc);
            avformat_free_context(ofmt);
            avfilter_graph_free(&graph);
            avcodec_free_context(&vdec);
            avformat_close_input(&ifmt);
            return -11;
        }
    }
    AVDictionary* gif_mux_opts = nullptr;
    av_dict_set(&gif_mux_opts, "loop", "0", 0);
    err = avformat_write_header(ofmt, &gif_mux_opts);
    av_dict_free(&gif_mux_opts);
    if (err < 0) {
        set_ff_error("write GIF header", err);
        if (!(ofmt->oformat->flags & AVFMT_NOFILE)) avio_closep(&ofmt->pb);
        avcodec_free_context(&genc);
        avformat_free_context(ofmt);
        avfilter_graph_free(&graph);
        avcodec_free_context(&vdec);
        avformat_close_input(&ifmt);
        return -12;
    }

    AVPacket* ipkt = av_packet_alloc();
    AVFrame* dfrm = av_frame_alloc();
    AVFrame* ffrm = av_frame_alloc();
    const AVRational sink_tb = av_buffersink_get_time_base(sink_ctx);

    // 100% lossless temporal deduplication: skip consecutive byte-identical PAL8 frames so
    // the GIF muxer extends the preceding frame delay over static regions at zero bit cost.
    bool has_emitted = false;
    int64_t last_emitted_pts = 0;
    int64_t last_skipped_pts = 0;
    bool has_skipped_tail = false;
    std::vector<uint8_t> prev_indices(static_cast<size_t>(out_w) * static_cast<size_t>(out_h), 0);
    uint8_t prev_palette[1024] = {};
    AVFrame* tail_frame = nullptr;

    auto frames_identical = [&](const AVFrame* f) -> bool {
        if (!has_emitted || !f || !f->data[0]) return false;
        if (f->data[1] && std::memcmp(f->data[1], prev_palette, sizeof(prev_palette)) != 0) {
            return false;
        }
        const size_t row_bytes = static_cast<size_t>(out_w);
        for (int y = 0; y < out_h; ++y) {
            if (std::memcmp(f->data[0] + y * f->linesize[0],
                            prev_indices.data() + static_cast<size_t>(y) * row_bytes,
                            row_bytes) != 0) {
                return false;
            }
        }
        return true;
    };

    auto record_emitted = [&](const AVFrame* f) {
        const size_t row_bytes = static_cast<size_t>(out_w);
        for (int y = 0; y < out_h; ++y) {
            std::memcpy(prev_indices.data() + static_cast<size_t>(y) * row_bytes,
                        f->data[0] + y * f->linesize[0],
                        row_bytes);
        }
        if (f->data[1]) {
            std::memcpy(prev_palette, f->data[1], sizeof(prev_palette));
        }
        av_frame_free(&tail_frame);
        tail_frame = av_frame_clone(f);
    };

    auto drain_sink = [&]() {
        while (av_buffersink_get_frame(sink_ctx, ffrm) >= 0) {
            int64_t pts = (ffrm->pts != AV_NOPTS_VALUE)
                              ? av_rescale_q(ffrm->pts, sink_tb, genc->time_base)
                              : (has_emitted ? last_skipped_pts + 1 : 0);
            if (has_emitted && frames_identical(ffrm) && (pts - last_emitted_pts) < 60000) {
                if (pts > last_skipped_pts) {
                    last_skipped_pts = pts;
                }
                has_skipped_tail = true;
                av_frame_unref(ffrm);
                continue;
            }
            if (has_emitted && pts <= last_emitted_pts) {
                pts = last_emitted_pts + 1;
            }
            record_emitted(ffrm);
            ffrm->pts = pts;
            send_encode_frame(ofmt, genc, ost, ffrm);
            has_emitted = true;
            last_emitted_pts = pts;
            last_skipped_pts = pts;
            has_skipped_tail = false;
            av_frame_unref(ffrm);
        }
    };

    while (av_read_frame(ifmt, ipkt) >= 0) {
        if (ipkt->stream_index == vidx) {
            if (avcodec_send_packet(vdec, ipkt) >= 0) {
                while (avcodec_receive_frame(vdec, dfrm) >= 0) {
                    av_buffersrc_add_frame_flags(src_ctx, dfrm, AV_BUFFERSRC_FLAG_KEEP_REF);
                    drain_sink();
                }
            }
        }
        av_packet_unref(ipkt);
    }
    avcodec_send_packet(vdec, nullptr);
    while (avcodec_receive_frame(vdec, dfrm) >= 0) {
        av_buffersrc_add_frame_flags(src_ctx, dfrm, AV_BUFFERSRC_FLAG_KEEP_REF);
        drain_sink();
    }
    av_buffersrc_add_frame_flags(src_ctx, nullptr, 0);
    drain_sink();

    if (has_skipped_tail && tail_frame && last_skipped_pts > last_emitted_pts) {
        av_frame_make_writable(tail_frame);
        tail_frame->pts = last_skipped_pts;
        send_encode_frame(ofmt, genc, ost, tail_frame);
    }

    flush_encoder(ofmt, genc, ost, nullptr);
    av_write_trailer(ofmt);

    av_frame_free(&tail_frame);
    av_frame_free(&ffrm);
    av_frame_free(&dfrm);
    av_packet_free(&ipkt);
    avcodec_free_context(&genc);
    if (!(ofmt->oformat->flags & AVFMT_NOFILE)) avio_closep(&ofmt->pb);
    avformat_free_context(ofmt);
    avfilter_graph_free(&graph);
    avcodec_free_context(&vdec);
    avformat_close_input(&ifmt);
    return 0;
}

PRE_API int32_t pre_encode_test_clip(const char* out_path_utf8, int32_t width, int32_t height, int32_t fps, int32_t frame_count) {
    if (!out_path_utf8 || width < 16 || height < 16 || fps <= 0 || frame_count <= 0) {
        set_error("Invalid pre_encode_test_clip args");
        return -1;
    }
    width = even_floor(width);
    height = even_floor(height);

    AVFormatContext* fmt = nullptr;
    int err = avformat_alloc_output_context2(&fmt, nullptr, "mp4", out_path_utf8);
    if (err < 0 || !fmt) {
        set_ff_error("alloc test mp4", err);
        return -2;
    }
    const AVCodec* vcodec = avcodec_find_encoder_by_name("libx264");
    const AVCodec* acodec = avcodec_find_encoder(AV_CODEC_ID_AAC);
    if (!vcodec || !acodec) {
        avformat_free_context(fmt);
        set_error("Missing libx264 or aac for smoke test");
        return -3;
    }

    AVStream* vst = avformat_new_stream(fmt, nullptr);
    AVCodecContext* venc = avcodec_alloc_context3(vcodec);
    venc->width = width;
    venc->height = height;
    venc->time_base = AVRational{1, fps};
    venc->framerate = AVRational{fps, 1};
    venc->pix_fmt = AV_PIX_FMT_YUV420P;
    av_opt_set(venc->priv_data, "preset", "ultrafast", 0);
    if (fmt->oformat->flags & AVFMT_GLOBALHEADER) venc->flags |= AV_CODEC_FLAG_GLOBAL_HEADER;
    if ((err = avcodec_open2(venc, vcodec, nullptr)) < 0) {
        set_ff_error("open libx264", err);
        avcodec_free_context(&venc);
        avformat_free_context(fmt);
        return -4;
    }
    avcodec_parameters_from_context(vst->codecpar, venc);
    vst->time_base = venc->time_base;

    AVStream* ast = avformat_new_stream(fmt, nullptr);
    AVCodecContext* aenc = avcodec_alloc_context3(acodec);
    AVChannelLayout stereo = AV_CHANNEL_LAYOUT_STEREO;
    av_channel_layout_copy(&aenc->ch_layout, &stereo);
    aenc->sample_rate = 48000;
    aenc->sample_fmt = AV_SAMPLE_FMT_FLTP;
    aenc->bit_rate = 128000;
    aenc->time_base = AVRational{1, 48000};
    if (fmt->oformat->flags & AVFMT_GLOBALHEADER) aenc->flags |= AV_CODEC_FLAG_GLOBAL_HEADER;
    if ((err = avcodec_open2(aenc, acodec, nullptr)) < 0) {
        set_ff_error("open aac", err);
        avcodec_free_context(&aenc);
        avcodec_free_context(&venc);
        avformat_free_context(fmt);
        return -5;
    }
    avcodec_parameters_from_context(ast->codecpar, aenc);
    ast->time_base = aenc->time_base;

    if ((err = avio_open(&fmt->pb, out_path_utf8, AVIO_FLAG_WRITE)) < 0) {
        set_ff_error("avio_open", err);
        avcodec_free_context(&aenc);
        avcodec_free_context(&venc);
        avformat_free_context(fmt);
        return -6;
    }
    AVDictionary* opts = nullptr;
    av_dict_set(&opts, "movflags", "+faststart", 0);
    avformat_write_header(fmt, &opts);
    av_dict_free(&opts);

    AVFrame* vf = av_frame_alloc();
    vf->format = AV_PIX_FMT_YUV420P;
    vf->width = width;
    vf->height = height;
    av_frame_get_buffer(vf, 32);

    for (int f = 0; f < frame_count; ++f) {
        av_frame_make_writable(vf);
        for (int y = 0; y < height; ++y) {
            for (int x = 0; x < width; ++x) {
                vf->data[0][y * vf->linesize[0] + x] = static_cast<uint8_t>((x + y + f * 6) % 230 + 16);
            }
        }
        for (int y = 0; y < height / 2; ++y) {
            std::memset(vf->data[1] + y * vf->linesize[1], 96 + (f * 3) % 80, static_cast<size_t>(width / 2));
            std::memset(vf->data[2] + y * vf->linesize[2], 140 - (f * 2) % 70, static_cast<size_t>(width / 2));
        }
        vf->pts = f;
        send_encode_frame(fmt, venc, vst, vf);
    }

    int total_samples = (frame_count * 48000) / fps;
    int fs = aenc->frame_size > 0 ? aenc->frame_size : 1024;
    AVFrame* af = av_frame_alloc();
    af->nb_samples = fs;
    av_channel_layout_copy(&af->ch_layout, &aenc->ch_layout);
    af->format = AV_SAMPLE_FMT_FLTP;
    af->sample_rate = 48000;
    av_frame_get_buffer(af, 0);

    for (int pos = 0; pos < total_samples; pos += fs) {
        av_frame_make_writable(af);
        float* l = reinterpret_cast<float*>(af->data[0]);
        float* r = reinterpret_cast<float*>(af->data[1]);
        for (int s = 0; s < fs; ++s) {
            double v = 0.25 * std::sin(2.0 * 3.141592653589793 * 440.0 * static_cast<double>(pos + s) / 48000.0);
            l[s] = static_cast<float>(v);
            r[s] = static_cast<float>(v);
        }
        af->pts = pos;
        send_encode_frame(fmt, aenc, ast, af);
    }

    flush_encoder(fmt, venc, vst, nullptr);
    flush_encoder(fmt, aenc, ast, nullptr);
    av_write_trailer(fmt);

    av_frame_free(&af);
    av_frame_free(&vf);
    avcodec_free_context(&aenc);
    avcodec_free_context(&venc);
    avio_closep(&fmt->pb);
    avformat_free_context(fmt);
    return 0;
}

} // extern "C"
